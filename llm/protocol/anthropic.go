package protocol

func (r *Request) anthropicRequest(root *node) {
	r.fields(root, "", "model max_tokens stop_sequences stream temperature top_k top_p thinking output_config service_tier tool_choice cache_control", func(k string, n *node, p string) bool {
		switch k {
		case "system":
			r.content(n, p, k, r.anthropicText)
		case "messages":
			r.array(n, p, func(message *node, path string) {
				r.fields(message, path, "role", func(key string, v *node, at string) bool {
					if key != "content" {
						return false
					}
					r.content(v, at, key, r.anthropicBlock)
					return true
				})
			})
		case "metadata":
			r.fields(n, p, "", func(key string, v *node, at string) bool {
				if key != "user_id" {
					return false
				}
				r.pseudonymHint(v, at, &r.Session.UserID)
				return true
			})
		case "tools":
			r.array(n, p, func(tool *node, at string) {
				r.toolDefinition(tool, at, "input_schema", "type name cache_control strict")
			})
		default:
			return false
		}
		return true
	})
}

func (r *Request) anthropicText(n *node, p string) {
	if r.discriminator(n, p) != "text" {
		r.unknown(p)
		return
	}
	r.fields(n, p, "type cache_control", func(k string, v *node, at string) bool {
		switch k {
		case "text":
			r.scalar(v, at, k, false)
		case "citations":
			r.leaves(r.doc, v, at, k, true, false)
		default:
			return false
		}
		return true
	})
}

func (r *Request) anthropicBlock(n *node, p string) {
	switch r.discriminator(n, p) {
	case "text":
		r.anthropicText(n, p)
	case "thinking", "redacted_thinking":
		// Signed or encrypted upstream content is opaque.
		r.fields(n, p, "type thinking signature data cache_control", nil)
	case "image", "document":
		r.fields(n, p, "type cache_control", func(k string, v *node, at string) bool {
			switch k {
			case "title", "context":
				r.scalar(v, at, k, false)
			case "source":
				typ := r.discriminator(v, at)
				switch typ {
				case "base64":
					r.fields(v, at, "type media_type data", nil)
				case "url":
					r.fields(v, at, "type url", nil)
				case "file":
					r.fields(v, at, "type file_id", nil)
				}
				if typ != "base64" && typ != "url" && typ != "file" {
					r.unknown(at)
				}
				r.Media = append(r.Media, MediaBlock{Path: p, MIME: v.get("media_type").str(), FileID: typ == "file"})
			case "citations":
				if !r.controlObject(v, at, "enabled:b") {
					r.unknown(at)
				}
			default:
				return false
			}
			return true
		})
		if n.get("source") == nil {
			r.unknown(p)
		}
	case "tool_use":
		r.fields(n, p, "type id name cache_control", func(k string, v *node, at string) bool {
			if k != "input" {
				return false
			}
			if v.kind != '{' {
				r.unknown(at)
				return true
			}
			r.leaves(r.doc, v, at, k, false, false)
			return true
		})
	case "tool_result":
		r.fields(n, p, "type tool_use_id cache_control is_error", func(k string, v *node, at string) bool {
			if k != "content" {
				return false
			}
			r.content(v, at, k, func(part *node, path string) {
				switch r.discriminator(part, path) {
				case "image", "document":
					r.anthropicBlock(part, path)
				default:
					r.anthropicText(part, path)
				}
			})
			return true
		})
	default:
		r.unknown(p)
	}
}
