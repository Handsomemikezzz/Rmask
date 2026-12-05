package protocol

import (
	"encoding/json"
	"slices"

	"rmask/gateway/internal/authz"
)

func orderedKeys[T any](m map[blockKey]T) []blockKey {
	keys := make([]blockKey, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b blockKey) int {
		if a.item != b.item {
			if a.item < b.item {
				return -1
			}
			return 1
		}
		if a.part < b.part {
			return -1
		}
		if a.part > b.part {
			return 1
		}
		return 0
	})
	return keys
}

func (s *responseState) authorizedTool(name string) bool {
	return s.decision(s.authorized(authz.PositionToolArgs, name))
}

func (s *responseState) chatBody(d *document) {
	choices := d.root.get("choices")
	if choices == nil {
		return
	}
	for _, choice := range choices.arr {
		message := choice.get("message")
		if !validObject(choice) || !validObject(message) {
			continue
		}
		s.restoreText(d, message.get("content"))
		if calls := message.get("tool_calls"); calls != nil {
			for _, call := range calls.arr {
				f := call.get("function")
				if validObject(call) && validObject(f) && call.get("type").str() == "function" {
					s.restoreArgs(d, f.get("arguments"), s.authorizedTool(f.get("name").str()))
				}
			}
		}
	}
}

func (s *responseState) chatEvent(ev SSEEvent, d *document) ([]SSEEvent, error) {
	if d.root.get("error") != nil {
		return nil, ErrStream
	}
	choices := d.root.get("choices")
	if choices == nil {
		return []SSEEvent{ev}, nil
	}
	if choices.kind != '[' {
		return nil, ErrStream
	}
	var before, after []SSEEvent
	var endings []any
	var finishNodes []*node
	hasDelta := false
	seen := make(map[int]bool)
	for _, choice := range choices.arr {
		i, ok := choice.get("index").index()
		if !ok || !validObject(choice) || seen[i] || s.closed[i] {
			return nil, ErrStream
		}
		seen[i] = true
		delta := choice.get("delta")
		if !validObject(delta) {
			return nil, ErrStream
		}
		hasDelta = hasDelta || len(delta.obj) != 0
		if content := delta.get("content"); content != nil && (content.text != "null" || content.kind == '"') {
			events, err := s.text(blockKey{i, -1}).write(d, content, chatDelta(d, i, -1))
			if err != nil {
				return nil, err
			}
			before = append(before, events...)
		}
		if calls := delta.get("tool_calls"); calls != nil {
			events, err := s.chatTools(d, calls, i)
			if err != nil {
				return nil, err
			}
			before = append(before, events...)
		}
		finish := choice.get("finish_reason")
		if finish.str() == "" {
			continue
		}
		finishNodes = append(finishNodes, finish)
		endings = append(endings, map[string]any{"index": i, "delta": map[string]any{}, "finish_reason": finish.text})
		s.closed[i] = true
		if t := s.texts[blockKey{i, -1}]; t != nil {
			after = append(after, t.flush(true)...)
		}
		for _, key := range orderedKeys(s.tools) {
			if key.item != i {
				continue
			}
			events, err := s.endTool(s.tools[key], nil, false)
			if err != nil {
				return nil, err
			}
			after = append(after, events...)
		}
	}
	if len(after) != 0 && hasDelta {
		// A choice may finish in the same frame as its final content.
		// Preserve that delta ahead of any delayed tool arguments or text.
		for _, field := range finishNodes {
			d.replace(field, []byte("null"))
		}
		before = append(before, eventOutput(ev, d))
		before = append(before, after...)
		base := chatEnvelope(d)
		base["choices"] = endings
		return append(before, synthetic("", base)), nil
	}
	before = append(before, after...)
	return append(before, eventOutput(ev, d)), nil
}

func (s *responseState) chatTools(d *document, calls *node, i int) ([]SSEEvent, error) {
	if calls.kind != '[' {
		return nil, ErrStream
	}
	var out []SSEEvent
	seen := make(map[int]bool)
	for _, call := range calls.arr {
		j, ok := call.get("index").index()
		fn := call.get("function")
		typ, typOK := control(call, "type")
		if !ok || !validObject(call) || fn != nil && !validObject(fn) || seen[j] || !typOK || typ != "" && typ != "function" {
			return nil, ErrStream
		}
		seen[j] = true
		name, nameOK := control(fn, "name")
		id, idOK := control(call, "id")
		if !nameOK || !idOK {
			return nil, ErrStream
		}
		t, err := s.bindTool(blockKey{i, j}, name, id, true)
		if err != nil {
			return nil, err
		}
		if arg := fn.get("arguments"); arg != nil {
			events, held, err := s.appendTool(t, arg, chatDelta(d, i, j))
			if err != nil {
				return nil, err
			}
			out = append(out, events...)
			if held {
				d.put(arg, "")
			}
		}
	}
	return out, nil
}

func chatEnvelope(d *document) map[string]any {
	base := make(map[string]any)
	for _, k := range []string{"id", "object", "created", "model", "system_fingerprint", "service_tier"} {
		if n := d.root.get(k); n != nil && n.span.End-n.span.Start <= 1024 {
			// Copy only these envelope fields, avoiding retention of the
			// entire upstream event while a block is pending.
			base[k] = json.RawMessage(append([]byte(nil), d.raw[n.span.Start:n.span.End]...))
		}
	}
	return base
}

func chatDelta(d *document, choice, tool int) func(string) SSEEvent {
	base := chatEnvelope(d)
	return func(text string) SSEEvent {
		delta := map[string]any{"content": text}
		if tool >= 0 {
			delta = map[string]any{"tool_calls": []any{map[string]any{"index": tool, "function": map[string]any{"arguments": text}}}}
		}
		base["choices"] = []any{map[string]any{"index": choice, "delta": delta, "finish_reason": nil}}
		return synthetic("", base)
	}
}
