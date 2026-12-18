package protocol

import "strings"

// option checks the shape of fields that carry protocol controls. A container
// is admitted only when its members are understood. Free-form text inside
// supported containers is still passed to the normal logical-value scanner.
func (r *Request) option(key string, n *node, path string) bool {
	if n.text == "null" && n.kind == 'n' {
		return true
	}
	switch key {
	case "model", "name", "id", "call_id", "tool_call_id", "tool_use_id", "role", "status", "type", "service_tier",
		"reasoning_effort", "verbosity", "truncation", "prompt_cache_retention", "file_id", "file_data", "file_url",
		"image_url", "url", "detail", "data", "media_type", "format", "signature", "encrypted_content":
		return n.kind == '"'
	case "max_tokens", "max_output_tokens", "max_completion_tokens", "max_tool_calls", "top_k", "top_p", "top_logprobs",
		"temperature", "seed", "n", "frequency_penalty", "presence_penalty":
		return n.kind == 'n'
	case "stream", "store", "strict", "parallel_tool_calls", "is_error":
		return n.kind == 't' || n.kind == 'f'
	case "logprobs":
		return n.kind == 't' || n.kind == 'f'
	case "modalities", "include":
		return r.stringArray(n)
	case "stop", "stop_sequences":
		if n.kind != '"' && !r.stringArray(n) {
			return false
		}
		r.leaves(r.doc, n, path, key, false, true)
		return true
	case "cache_control":
		return r.controlObject(n, path, "type:s ttl:s")
	case "stream_options":
		return r.controlObject(n, path, "include_usage:b include_obfuscation:b")
	case "reasoning":
		return r.controlObject(n, path, "effort:s summary:s generate_summary:s")
	case "thinking":
		return n.kind == '"' || r.controlObject(n, path, "type:s budget_tokens:n")
	case "audio":
		return r.controlObject(n, path, "voice:s format:s")
	case "output_config":
		r.fields(n, path, "", func(k string, v *node, p string) bool {
			switch k {
			case "effort":
				return v.kind == '"'
			case "format":
				return r.outputFormat(v, p)
			}
			return false
		})
		return true
	case "response_format":
		return r.outputFormat(n, path)
	case "text":
		r.fields(n, path, "verbosity", func(k string, v *node, p string) bool {
			return k == "format" && r.outputFormat(v, p)
		})
		return true
	case "tool_choice":
		if n.kind == '"' {
			return true
		}
		r.fields(n, path, "type name", func(k string, v *node, p string) bool {
			switch k {
			case "disable_parallel_tool_use":
				return v.kind == 't' || v.kind == 'f'
			case "function":
				return r.controlObject(v, p, "name:s")
			default:
				return false
			}
		})
		return true
	case "logit_bias":
		if n.kind != '{' {
			return false
		}
		for _, m := range n.obj {
			if strings.Trim(m.key.text, "0123456789") != "" || m.value.kind != 'n' {
				return false
			}
		}
		return true
	case "prediction":
		r.fields(n, path, "type", func(k string, v *node, p string) bool {
			if k != "content" {
				return false
			}
			r.content(v, p, k, func(part *node, at string) { r.textPart(part, at, "") })
			return true
		})
		return true
	}
	return n.kind != '{' && n.kind != '['
}

func (r *Request) stringArray(n *node) bool {
	if n.kind != '[' {
		return false
	}
	for _, item := range n.arr {
		if item.kind != '"' {
			return false
		}
	}
	return true
}

func (r *Request) controlObject(n *node, path, spec string) bool {
	if n.kind != '{' {
		return false
	}
	r.fields(n, path, "", func(k string, v *node, _ string) bool {
		for field := range strings.FieldsSeq(spec) {
			name, kind, _ := strings.Cut(field, ":")
			if k != name {
				continue
			}
			switch kind {
			case "s":
				return v.kind == '"'
			case "n":
				return v.kind == 'n'
			case "b":
				return v.kind == 't' || v.kind == 'f'
			}
		}
		return false
	})
	return true
}

func (r *Request) outputFormat(n *node, path string) bool {
	if n.kind != '{' {
		return false
	}
	r.fields(n, path, "type name strict", func(k string, v *node, p string) bool {
		switch k {
		case "schema":
			r.schema(v, p)
		case "description":
			r.scalar(v, p, k, true)
		case "json_schema":
			r.outputFormat(v, p)
		default:
			return false
		}
		return true
	})
	return true
}
