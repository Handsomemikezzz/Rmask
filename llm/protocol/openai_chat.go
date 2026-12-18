package protocol

func (r *Request) chatRequest(root *node) {
	r.fields(root, "", "model audio frequency_penalty logit_bias logprobs max_completion_tokens max_tokens modalities n parallel_tool_calls presence_penalty reasoning_effort response_format seed service_tier stop store stream stream_options temperature tool_choice top_logprobs top_p verbosity prediction prompt_cache_retention", func(k string, n *node, p string) bool {
		switch k {
		case "messages":
			r.array(n, p, r.chatMessage)
		case "tools":
			r.array(n, p, func(tool *node, at string) {
				if r.discriminator(tool, at) != "function" {
					r.unknown(at)
					return
				}
				r.fields(tool, at, "type", func(key string, v *node, path string) bool {
					if key != "function" {
						return false
					}
					r.toolDefinition(v, path, "parameters", "name strict")
					return true
				})
			})
		default:
			return r.openAIIdentity(k, n, p)
		}
		return true
	})
}

func (r *Request) chatMessage(n *node, p string) {
	r.fields(n, p, "role name tool_call_id", func(k string, v *node, path string) bool {
		switch k {
		case "content":
			r.content(v, path, k, r.chatPart)
		case "refusal":
			r.scalar(v, path, k, true)
		case "tool_calls":
			r.array(v, path, func(call *node, at string) {
				if r.discriminator(call, at) != "function" {
					r.unknown(at)
					return
				}
				r.fields(call, at, "id type", func(key string, fn *node, fnPath string) bool {
					if key != "function" {
						return false
					}
					r.fields(fn, fnPath, "name", func(key string, arg *node, argPath string) bool {
						if key != "arguments" {
							return false
						}
						r.arguments(arg, argPath)
						return true
					})
					return true
				})
			})
		default:
			return false
		}
		return true
	})
}

func (r *Request) chatPart(n *node, p string) {
	typ := r.discriminator(n, p)
	switch typ {
	case "text":
		r.textPart(n, p, "text")
	case "image_url", "input_audio", "file":
		r.fields(n, p, "type", func(k string, v *node, at string) bool {
			if k != typ {
				return false
			}
			media := MediaBlock{Path: p}
			switch typ {
			case "image_url":
				r.fields(v, at, "url detail", nil)
				media.MIME = mediaMIME(v.get("url").str())
			case "input_audio":
				r.fields(v, at, "data format", nil)
				switch v.get("format").str() {
				case "wav":
					media.MIME = "audio/wav"
				case "mp3":
					media.MIME = "audio/mpeg"
				}
			case "file":
				r.fields(v, at, "file_data file_id", func(key string, item *node, path string) bool {
					if key != "filename" {
						return false
					}
					r.scalar(item, path, key, false)
					return true
				})
				media.MIME = mediaMIME(v.get("file_data").str())
				media.FileID = v.get("file_id") != nil
			}
			r.Media = append(r.Media, media)
			return true
		})
		if n.get(typ) == nil {
			r.unknown(p)
		}
	default:
		r.unknown(p)
	}
}

func (r *Request) textPart(n *node, p, pass string) {
	r.fields(n, p, "type "+pass, func(k string, v *node, at string) bool {
		switch k {
		case "text":
			r.scalar(v, at, k, false)
		case "annotations":
			r.leaves(r.doc, v, at, k, true, false)
		default:
			return false
		}
		return true
	})
}
