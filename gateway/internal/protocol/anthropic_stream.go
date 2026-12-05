package protocol

import (
	"encoding/json"
	"strings"
)

func validObject(n *node) bool { return n != nil && n.kind == '{' && n.unique() }

func control(n *node, key string) (string, bool) {
	field := n.get(key)
	if field == nil {
		return "", true
	}
	return field.str(), field.kind == '"' && !field.bad
}

func (s *responseState) anthropicEvent(ev SSEEvent, d *document) ([]SSEEvent, error) {
	root := d.root
	typ := root.get("type").str()
	emit := func(events []SSEEvent) ([]SSEEvent, error) { return append(events, eventOutput(ev, d)), nil }
	switch typ {
	case "error":
		return nil, ErrStream
	case "message_stop":
		for i := range s.blocks {
			if !s.closed[i] {
				return nil, ErrStream
			}
		}
		s.ready = true
		ev.Terminal = true
		return emit(nil)
	case "content_block_start", "content_block_delta", "content_block_stop":
	default:
		return emit(nil)
	}
	i, ok := root.get("index").index()
	if !ok || s.closed[i] {
		return nil, ErrStream
	}
	key := blockKey{i, 0}
	kind, started := s.blocks[i]
	if typ == "content_block_start" {
		block := root.get("content_block")
		if !validObject(block) {
			return nil, ErrStream
		}
		announced := block.get("type").str()
		if started && (kind != "tool_use" || announced != kind || s.tools[key] == nil || !s.tools[key].provisional) {
			return nil, ErrStream
		}
		kind = announced
		s.blocks[i] = kind
		switch kind {
		case "text":
			events, err := s.text(key).write(d, block.get("text"), anthropicDelta(i, "text_delta", "text"))
			if err != nil {
				return nil, err
			}
			return emit(events)
		case "tool_use":
			name, nameOK := control(block, "name")
			id, idOK := control(block, "id")
			if !nameOK || !idOK {
				return nil, ErrStream
			}
			t, err := s.bindTool(key, name, id, true)
			if err != nil {
				return nil, err
			}
			t.provisional = false
			s.restoreObject(d, block.get("input"), t.allowed)
		}
		return emit(nil)
	}
	if !started {
		if typ != "content_block_delta" || root.get("delta").get("type").str() != "input_json_delta" {
			return nil, ErrStream
		}
		// Malformed upstream ordering must never enable tool restoration.
		s.blocks[i] = "tool_use"
		kind = "tool_use"
		if t, err := s.bindTool(key, "", "", false); err != nil {
			return nil, err
		} else {
			t.provisional = true
		}
	}
	if typ == "content_block_stop" {
		s.closed[i] = true
		switch kind {
		case "text":
			return emit(s.text(key).flush(true))
		case "tool_use":
			events, err := s.endTool(s.tools[key], nil, false)
			if err != nil {
				return nil, err
			}
			return emit(events)
		default:
			return emit(nil)
		}
	}
	delta := root.get("delta")
	if !validObject(delta) {
		return nil, ErrStream
	}
	switch delta.get("type").str() {
	case "text_delta":
		if kind != "text" {
			return nil, ErrStream
		}
		events, err := s.text(key).write(d, delta.get("text"), anthropicDelta(i, "text_delta", "text"))
		if err != nil {
			return nil, err
		}
		return emit(events)
	case "input_json_delta":
		if kind != "tool_use" {
			return nil, ErrStream
		}
		name, nameOK := control(delta, "name")
		id, idOK := control(delta, "id")
		if !nameOK || !idOK {
			return nil, ErrStream
		}
		t, err := s.bindTool(key, name, id, false)
		if err != nil {
			return nil, err
		}
		events, held, err := s.appendTool(t, delta.get("partial_json"), anthropicDelta(i, "input_json_delta", "partial_json"))
		if err != nil {
			return nil, err
		}
		return heldEvent(events, ev, held), nil
	case "thinking_delta", "signature_delta":
		if kind != "thinking" && kind != "redacted_thinking" {
			return nil, ErrStream
		}
	}
	return emit(nil)
}

func heldEvent(out []SSEEvent, ev SSEEvent, held bool) []SSEEvent {
	if !held {
		return append(out, ev)
	}
	other := SSEEvent{}
	for _, line := range ev.lines {
		field, _, _ := strings.Cut(line, ":")
		if field != "data" && field != "event" {
			other.lines = append(other.lines, line)
		}
	}
	if len(other.lines) != 0 {
		out = append(out, other)
	}
	return out
}

func anthropicDelta(index int, typ, field string) func(string) SSEEvent {
	return func(out string) SSEEvent {
		return synthetic("content_block_delta", map[string]any{"type": "content_block_delta", "index": index,
			"delta": map[string]any{"type": typ, field: out}})
	}
}

func (s *responseState) Body(body []byte) ([]byte, error) {
	d, err := parse(body, false)
	if err != nil || !validObject(d.root) {
		return nil, ErrJSON
	}
	switch s.adapter {
	case Anthropic:
		if d.root.get("type").str() == "error" || d.root.get("error") != nil {
			return nil, ErrJSON
		}
		if blocks := d.root.get("content"); blocks != nil {
			for _, block := range blocks.arr {
				if !validObject(block) {
					continue
				}
				switch block.get("type").str() {
				case "text":
					s.restoreText(d, block.get("text"))
				case "tool_use":
					name := block.get("name").str()
					s.restoreObject(d, block.get("input"), s.authorizedTool(name))
				}
			}
		}
	case Chat:
		if d.root.get("error") != nil {
			return nil, ErrJSON
		}
		s.chatBody(d)
	case Responses:
		if err := s.register(d.root.get("id").str()); err != nil {
			return nil, err
		}
		sanitizeResponseError(d, d.root)
		s.responsesBody(d)
	}
	out := d.encode()
	if !json.Valid(out) {
		return nil, ErrJSON
	}
	return out, nil
}
