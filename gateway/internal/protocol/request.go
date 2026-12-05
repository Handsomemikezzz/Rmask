package protocol

import "strings"

func (a adapter) DecodeRequest(body []byte) (*Request, error) {
	d, err := parse(body, true)
	if err != nil {
		return nil, err
	}
	if d.root.kind != '{' {
		return nil, ErrJSON
	}
	r := &Request{doc: d}
	r.keys(d, d.root, "")
	if r.limitErr != nil {
		return nil, r.limitErr
	}
	if model := d.root.get("model"); model != nil {
		r.Model = model.str()
	}
	switch a.name {
	case Anthropic:
		r.anthropicRequest(d.root)
	case Chat:
		r.chatRequest(d.root)
	case Responses:
		r.responsesRequest(d.root)
	}
	if len(r.Refs) > 1 {
		r.unknown("/previous_response_id")
	}
	if r.limitErr != nil {
		return nil, r.limitErr
	}
	return r, nil
}

func (r *Request) unknown(path string) { r.Unknown = append(r.Unknown, path) }

func (r *Request) add(d *document, n *node, path, key string, scanOnly, objectKey bool) {
	typ := "string"
	switch n.kind {
	case 'n':
		if n.text == "null" {
			typ = "null"
		} else {
			typ = "number"
		}
	case 'f', 't':
		typ = "boolean"
	}
	if objectKey {
		typ = "key"
	}
	r.Nodes = append(r.Nodes, ValueNode{Value: n.text, KeyName: key, Path: path, RawSpan: n.span,
		JSONType: typ, Writable: n.kind == '"' && !objectKey, ScanOnly: scanOnly, doc: d, node: n})
}

func (r *Request) keys(d *document, n *node, path string) {
	if r.limitErr != nil {
		return
	}
	for _, m := range n.obj {
		if len(path)+2*len(m.key.text) > 16384 {
			r.limitErr = ErrJSONSize
			return
		}
		p := child(path, m.key.text)
		r.add(d, m.key, p, "", true, true)
		r.keys(d, m.value, p)
	}
	for i, item := range n.arr {
		r.keys(d, item, element(path, i))
	}
}

func (r *Request) leaves(d *document, n *node, path, key string, scanOnly, stringsOnly bool) {
	switch n.kind {
	case '{':
		for _, m := range n.obj {
			r.leaves(d, m.value, child(path, m.key.text), m.key.text, scanOnly, stringsOnly)
		}
	case '[':
		for i, item := range n.arr {
			r.leaves(d, item, element(path, i), key, scanOnly, stringsOnly)
		}
	default:
		if !stringsOnly || n.kind == '"' {
			r.add(d, n, path, key, scanOnly, false)
		}
	}
}

func (r *Request) scalar(n *node, path, key string, scanOnly bool) {
	if n.kind == '{' || n.kind == '[' {
		r.unknown(path)
		return
	}
	r.add(r.doc, n, path, key, scanOnly, false)
}

func (r *Request) arguments(n *node, path string) {
	if n.kind != '"' {
		r.unknown(path)
		return
	}
	d, err := parse([]byte(n.text), true)
	if err == ErrJSONSize {
		r.limitErr = err
		return
	}
	if err != nil {
		r.unknown(path)
		return
	}
	r.inner = append(r.inner, innerJSON{n, d})
	r.keys(d, d.root, path)
	if r.limitErr == nil {
		r.leaves(d, d.root, path, "arguments", false, false)
	}
}

func (r *Request) fields(n *node, path, passthrough string, visit func(string, *node, string) bool) {
	if n == nil || n.kind != '{' {
		r.unknown(path)
		return
	}
	for _, m := range n.obj {
		k := m.key.text
		p := child(path, k)
		if visit != nil && visit(k, m.value, p) {
			continue
		}
		if k == "" || !strings.Contains(" "+passthrough+" ", " "+k+" ") || strings.Contains(k, " ") ||
			!r.option(k, m.value, p) {
			r.unknown(p)
		}
	}
}

func (r *Request) array(n *node, path string, visit func(*node, string)) {
	if n.kind != '[' {
		r.unknown(path)
		return
	}
	for i, item := range n.arr {
		visit(item, element(path, i))
	}
}

func (r *Request) content(n *node, path, key string, visit func(*node, string)) {
	if n.kind == '[' {
		r.array(n, path, visit)
	} else {
		r.scalar(n, path, key, false)
	}
}

func (r *Request) discriminator(n *node, path string) string {
	var typ string
	count := 0
	for _, m := range n.obj {
		if m.key.text == "type" {
			typ = m.value.str()
			count++
		}
	}
	if count > 1 {
		r.unknown(child(path, "type"))
		return ""
	}
	return typ
}

func (r *Request) pseudonymHint(n *node, p string, target *string) {
	if n.kind == 'n' && n.text == "null" {
		return
	}
	if n.kind != '"' || n.text == "" || *target != "" {
		r.unknown(p)
		return
	}
	r.Session.Present = true
	*target = n.text
	r.hints = append(r.hints, n)
}

func (r *Request) openAIIdentity(k string, n *node, p string) bool {
	switch k {
	case "user":
		r.pseudonymHint(n, p, &r.Session.User)
	case "safety_identifier":
		r.pseudonymHint(n, p, &r.Session.SafetyIdentifier)
	case "prompt_cache_key":
		r.pseudonymHint(n, p, &r.Session.PromptCacheKey)
	case "metadata":
		if n.kind == 'n' && n.text == "null" {
			return true
		}
		if n.kind != '{' {
			r.unknown(p)
			return true
		}
		for _, m := range n.obj {
			key := m.key.text
			path := child(p, key)
			if !metadataKey(key) || m.value.kind != '"' {
				r.unknown(path)
			} else {
				r.scalar(m.value, path, key, true)
			}
		}
	default:
		return false
	}
	return true
}

func metadataKey(key string) bool {
	if key == "" {
		return false
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (r *Request) schema(n *node, path string) {
	for _, m := range n.obj {
		k, v := m.key.text, m.value
		p := child(path, k)
		switch k {
		case "description", "title", "examples", "default", "enum", "const":
			r.leaves(r.doc, v, p, k, true, true)
		case "properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies":
			for _, prop := range v.obj {
				r.schema(prop.value, child(p, prop.key.text))
			}
		case "items", "additionalItems", "contains", "additionalProperties", "unevaluatedItems", "unevaluatedProperties",
			"propertyNames", "not", "if", "then", "else", "allOf", "anyOf", "oneOf", "prefixItems", "contentSchema":
			r.schema(v, p)
			for i, item := range v.arr {
				r.schema(item, element(p, i))
			}
		}
	}
}

func (r *Request) toolDefinition(n *node, path, schema, pass string) {
	r.fields(n, path, pass, func(k string, v *node, p string) bool {
		switch k {
		case "description":
			r.scalar(v, p, k, true)
		case schema:
			r.schema(v, p)
		default:
			return false
		}
		return true
	})
}

func mediaMIME(raw string) string {
	if strings.HasPrefix(raw, "data:") {
		if i := strings.IndexAny(raw, ";,"); i > 5 {
			return raw[5:i]
		}
	}
	return ""
}
