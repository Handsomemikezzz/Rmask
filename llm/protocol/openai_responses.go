package protocol

import "unicode"

func (r *Request) responsesRequest(root *node) {
	r.fields(root, "", "model include max_output_tokens max_tool_calls parallel_tool_calls reasoning service_tier store stream stream_options temperature text tool_choice top_logprobs top_p truncation prompt_cache_retention", func(k string, n *node, p string) bool {
		switch k {
		case "instructions":
			r.scalar(n, p, k, false)
		case "input":
			r.content(n, p, k, r.responsesItem)
		case "tools":
			r.array(n, p, func(tool *node, at string) {
				if r.discriminator(tool, at) != "function" {
					r.unknown(at)
					return
				}
				r.toolDefinition(tool, at, "parameters", "type name strict")
			})
		case "conversation", "prompt":
			r.unknown(p)
		case "background":
			if n.kind != 'f' {
				r.unknown(p)
			}
		case "previous_response_id":
			if n.kind == 'n' && n.text == "null" {
				return true
			}
			if n.kind != '"' {
				r.unknown(p)
				return true
			}
			r.Refs = append(r.Refs, UpstreamRef{ID: n.text})
		default:
			return r.openAIIdentity(k, n, p)
		}
		return true
	})
}

func (r *Request) responsesItem(n *node, p string) {
	switch typ := r.discriminator(n, p); typ {
	case "", "message":
		if typ == "" && (n.get("type") != nil || n.get("role").str() == "") {
			r.unknown(p)
			return
		}
		r.fields(n, p, "type id role status", func(k string, v *node, path string) bool {
			if k != "content" {
				return false
			}
			r.content(v, path, k, r.responsesPart)
			return true
		})
	case "function_call":
		r.fields(n, p, "type id call_id name status", func(k string, v *node, path string) bool {
			if k != "arguments" {
				return false
			}
			r.arguments(v, path)
			return true
		})
	case "function_call_output":
		r.fields(n, p, "type id call_id status", func(k string, v *node, path string) bool {
			if k != "output" {
				return false
			}
			r.content(v, path, k, r.responsesPart)
			return true
		})
	case "reasoning":
		// Without encrypted_content an upstream may load a stored reasoning
		// item by id. The upstream credential is shared by the tenant, so that
		// would be an unverified reference to another principal's history.
		// Every occurrence is checked, not only the first: upstream JSON parsers
		// keep the last duplicate, so {"encrypted_content":"x",
		// "encrypted_content":null} must not pass as self-contained.
		count, valid := 0, true
		for _, m := range n.obj {
			if m.key.bad || m.key.text != "encrypted_content" {
				continue
			}
			count++
			if v := m.value; v.kind != '"' || v.bad || v.text == "" {
				valid = false
			}
		}
		if count != 1 || !valid {
			r.unknown(child(p, "encrypted_content"))
			return
		}
		r.fields(n, p, "type id encrypted_content status", func(k string, v *node, at string) bool {
			if k != "summary" && k != "content" {
				return false
			}
			r.array(v, at, func(part *node, path string) {
				r.fields(part, path, "type", func(field string, value *node, _ string) bool {
					return field == "text" && value.kind == '"'
				})
			})
			return true
		})
	default:
		r.unknown(p)
	}
}

func (r *Request) responsesPart(n *node, p string) {
	switch r.discriminator(n, p) {
	case "input_text", "output_text":
		r.textPart(n, p, "annotations logprobs")
	case "input_image", "input_file":
		r.fields(n, p, "type image_url file_url file_data file_id detail", func(k string, v *node, path string) bool {
			if k != "filename" {
				return false
			}
			r.scalar(v, path, k, false)
			return true
		})
		raw := n.get("file_data").str()
		if raw == "" {
			raw = n.get("image_url").str()
		}
		r.Media = append(r.Media, MediaBlock{Path: p, MIME: mediaMIME(raw), FileID: n.get("file_id") != nil})
	default:
		r.unknown(p)
	}
}

func validResponseID(id string) bool {
	if id == "" || len(id) > 256 {
		return false
	}
	for _, c := range id {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			return false
		}
	}
	return true
}
