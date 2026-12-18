package protocol

import (
	"encoding/json"
	"strings"
)

type responseText struct {
	raw, result strings.Builder
	overflow    bool
}

func (s *responseState) responsesBody(d *document) {
	output := d.root.get("output")
	if output == nil {
		return
	}
	for _, item := range output.arr {
		if !validObject(item) {
			continue
		}
		switch item.get("type").str() {
		case "message":
			if content := item.get("content"); content != nil {
				for _, part := range content.arr {
					if validObject(part) && part.get("type").str() == "output_text" {
						s.restoreText(d, part.get("text"))
					}
				}
			}
		case "function_call":
			s.restoreArgs(d, item.get("arguments"), s.authorizedTool(item.get("name").str()))
		}
	}
}

func (s *responseState) responsesEvent(ev SSEEvent, d *document) ([]SSEEvent, error) {
	root := d.root
	typ := root.get("type").str()
	if typ == "error" {
		return nil, ErrStream
	}
	if id := root.get("response_id"); id != nil && (id.str() == "" || id.str() != s.registered) {
		return nil, ErrOwner
	}
	emit := func(out []SSEEvent) ([]SSEEvent, error) { return append(out, eventOutput(ev, d)), nil }
	if response := root.get("response"); response != nil {
		if !validObject(response) {
			return nil, ErrStream
		}
		id := response.get("id").str()
		if typ == "response.created" {
			if err := s.register(id); err != nil {
				return nil, err
			}
		} else if id == "" || id != s.registered {
			return nil, ErrOwner
		}
	}
	switch typ {
	case "response.created":
		if root.get("response") == nil {
			return nil, ErrOwner
		}
		return emit(nil)
	case "response.completed", "response.failed", "response.incomplete":
		response := root.get("response")
		if response == nil {
			return nil, ErrOwner
		}
		out := s.flushTexts()
		if output := response.get("output"); output != nil {
			for _, item := range output.arr {
				if i, known := s.itemIDs[item.get("id").str()]; known {
					if err := s.responseItemCopy(d, item, i); err != nil {
						return nil, err
					}
				}
			}
		}
		for _, t := range s.tools {
			if !t.done && typ == "response.completed" {
				return nil, ErrStream
			}
		}
		sanitizeResponseError(d, response)
		s.ready = true
		ev.Terminal = true
		return emit(out)
	case "response.output_item.added", "response.output_item.done":
		i, ok := root.get("output_index").index()
		item := root.get("item")
		if !ok || !validObject(item) {
			return nil, ErrStream
		}
		if typ == "response.output_item.done" {
			var out []SSEEvent
			for _, key := range orderedKeys(s.texts) {
				if key.item == i {
					out = append(out, s.texts[key].flush(true)...)
				}
			}
			if err := s.responseItemCopy(d, item, i); err != nil {
				return nil, err
			}
			if existing := s.items[i]; existing != nil {
				existing.done = true
			}
			return emit(out)
		}
		kind := item.get("type").str()
		id := item.get("id").str()
		if err := s.bindItem(i, id, kind); err != nil {
			return nil, err
		}
		if kind == "function_call" {
			name, nameOK := control(item, "name")
			callID, idOK := control(item, "call_id")
			if !nameOK || !idOK {
				return nil, ErrStream
			}
			if _, err := s.bindTool(blockKey{i, 0}, name, callID, true); err != nil {
				return nil, err
			}
		}
		return emit(nil)
	case "response.content_part.added", "response.content_part.done", "response.output_text.delta", "response.output_text.done",
		"response.function_call_arguments.delta", "response.function_call_arguments.done":
		i, err := s.responseIndex(root)
		if err != nil {
			return nil, err
		}
		if typ == "response.function_call_arguments.delta" || typ == "response.function_call_arguments.done" {
			return s.responseToolEvent(ev, d, i, typ)
		}
		return s.responseTextEvent(ev, d, i, typ)
	}
	return emit(nil)
}

func sanitizeResponseError(d *document, response *node) {
	if e := response.get("error"); e != nil && (e.kind != 'n' || e.text != "null") {
		d.replace(e, []byte(`{"code":"upstream_error","message":"upstream request failed"}`))
	}
}

func (s *responseState) bindItem(i int, id, kind string) error {
	if id != "" && !validResponseID(id) {
		return ErrStream
	}
	if old, exists := s.itemIDs[id]; exists && old != i {
		if old >= 0 || i < 0 || s.items[i] != nil {
			return ErrStream
		}
		// Some implementations send only item_id on early deltas. Keep
		// their original masked decision when the output index arrives.
		s.items[i] = s.items[old]
		delete(s.items, old)
		for key, text := range s.texts {
			if key.item == old {
				delete(s.texts, key)
				s.texts[blockKey{i, key.part}] = text
			}
		}
		key := blockKey{old, 0}
		if tool := s.tools[key]; tool != nil {
			delete(s.tools, key)
			s.tools[blockKey{i, 0}] = tool
		}
		s.itemIDs[id] = i
	}
	item := s.items[i]
	if item == nil {
		item = &responseItem{}
		s.items[i] = item
	}
	if item.done || item.id != "" && id != "" && item.id != id || item.kind != "" && kind != "" && item.kind != kind {
		return ErrStream
	}
	if id != "" {
		if existing, ok := s.itemIDs[id]; ok && existing != i {
			return ErrStream
		}
		item.id, s.itemIDs[id] = id, i
	}
	if kind != "" {
		item.kind = kind
	}
	return nil
}

func (s *responseState) responseIndex(root *node) (int, error) {
	i, ok := root.get("output_index").index()
	if root.get("output_index") != nil && !ok {
		return 0, ErrStream
	}
	id, idOK := control(root, "item_id")
	if !idOK {
		return 0, ErrStream
	}
	if !ok {
		if id == "" {
			return 0, ErrStream
		}
		if j, bound := s.itemIDs[id]; bound {
			i = j
		} else {
			i = s.provisional
			s.provisional--
		}
	}
	if err := s.bindItem(i, id, ""); err != nil {
		return 0, err
	}
	return i, nil
}

func (s *responseState) responseToolEvent(ev SSEEvent, d *document, i int, typ string) ([]SSEEvent, error) {
	if err := s.bindItem(i, "", "function_call"); err != nil {
		return nil, err
	}
	name, nameOK := control(d.root, "name")
	id, idOK := control(d.root, "call_id")
	if !nameOK || !idOK {
		return nil, ErrStream
	}
	t, err := s.bindTool(blockKey{i, 0}, name, id, false)
	if err != nil {
		return nil, err
	}
	if typ == "response.function_call_arguments.delta" {
		events, held, err := s.appendTool(t, d.root.get("delta"), s.responsesDelta(d, ev))
		return heldEvent(events, ev, held), err
	}
	full := d.root.get("arguments")
	events, err := s.endTool(t, full, true)
	if err != nil {
		return nil, err
	}
	s.toolCopy(d, full, t)
	return append(events, eventOutput(ev, d)), nil
}

func (s *responseState) responseTextEvent(ev SSEEvent, d *document, i int, typ string) ([]SSEEvent, error) {
	if err := s.bindItem(i, "", "message"); err != nil {
		return nil, err
	}
	j, ok := d.root.get("content_index").index()
	if !ok {
		return nil, ErrStream
	}
	key := blockKey{i, j}
	part := d.root.get("part")
	if part != nil && (!validObject(part) || part.get("type").str() != "output_text") {
		return []SSEEvent{ev}, nil
	}
	if typ == "response.output_text.delta" || typ == "response.content_part.added" {
		var n *node
		if typ == "response.output_text.delta" {
			n = d.root.get("delta")
		} else {
			n = part.get("text")
		}
		t := s.text(key)
		if t.lexer != nil && t.copy == nil {
			t.copy = &responseText{}
		}
		emit := s.responsesDelta(d, ev)
		collect := func(suffix string) SSEEvent {
			s.collectText(t, "", suffix)
			return emit(suffix)
		}
		events, err := t.write(d, n, collect)
		if err != nil {
			return nil, err
		}
		if n.bad {
			s.dropTextCopy(t)
		} else {
			result := n.text
			if raw, changed := d.edits[n.span]; changed {
				_ = json.Unmarshal(raw, &result)
			}
			s.collectText(t, n.text, result)
		}
		return append(events, eventOutput(ev, d)), nil
	}
	n := d.root.get("text")
	if typ == "response.content_part.done" {
		n = part.get("text")
	}
	t := s.texts[key]
	var out []SSEEvent
	if t != nil {
		out = t.flush(true)
		s.textCopy(d, n, t)
	}
	return append(out, eventOutput(ev, d)), nil
}

func (s *responseState) collectText(t *textBlock, raw, result string) {
	c := t.copy
	if c == nil || c.overflow {
		return
	}
	n := len(raw) + len(result)
	if n > s.rc.TotalBytes-s.buffered || n > s.rc.CopyBytes-c.raw.Len()-c.result.Len() {
		s.dropTextCopy(t)
		return
	}
	c.raw.WriteString(raw)
	c.result.WriteString(result)
	s.buffered += n
}

func (s *responseState) dropTextCopy(t *textBlock) {
	if c := t.copy; c != nil && !c.overflow {
		s.buffered -= c.raw.Len() + c.result.Len()
		c.raw.Reset()
		c.result.Reset()
		c.overflow = true
		s.fallback()
	}
}

func (s *responseState) textCopy(d *document, n *node, t *textBlock) {
	if n != nil && n.kind == '"' && !n.bad && t != nil && t.done && t.copy != nil &&
		!t.copy.overflow && n.text == t.copy.raw.String() {
		d.put(n, t.copy.result.String())
	}
}

func (s *responseState) toolCopy(d *document, n *node, t *toolBlock) {
	if n != nil && n.kind == '"' && !n.bad && t != nil && t.allowed && t.done && !t.overflow && !t.invalid && n.text == t.raw {
		d.put(n, t.result)
	}
}

func (s *responseState) responseItemCopy(d *document, item *node, i int) error {
	if !validObject(item) {
		return nil
	}
	id := item.get("id").str()
	if j, known := s.itemIDs[id]; known {
		if i != j {
			return ErrStream
		}
	} else if id == "" || s.items[i] == nil || s.items[i].id != id {
		return nil
	}
	existing := s.items[i]
	kind := item.get("type").str()
	if existing.kind != kind {
		return ErrStream
	}
	switch kind {
	case "function_call":
		t := s.tools[blockKey{i, 0}]
		if t != nil {
			name, nameOK := control(item, "name")
			callID, idOK := control(item, "call_id")
			if !nameOK || !idOK || name != "" && t.name != "" && name != t.name || callID != "" && t.id != "" && callID != t.id {
				return ErrStream
			}
			s.toolCopy(d, item.get("arguments"), t)
		}
	case "message":
		if content := item.get("content"); content != nil {
			for j, p := range content.arr {
				if validObject(p) && p.get("type").str() == "output_text" {
					s.textCopy(d, p.get("text"), s.texts[blockKey{i, j}])
				}
			}
		}
	}
	return nil
}

func (s *responseState) responsesDelta(d *document, ev SSEEvent) func(string) SSEEvent {
	base := make(map[string]any)
	baseItemID := d.root.get("item_id").str()
	for _, k := range []string{"item_id", "output_index", "content_index"} {
		if n := d.root.get(k); n != nil && n.span.End-n.span.Start <= 1024 {
			base[k] = json.RawMessage(append([]byte(nil), d.raw[n.span.Start:n.span.End]...))
		}
	}
	typ := d.root.get("type").str()
	if strings.HasPrefix(typ, "response.content_part.") {
		typ = "response.output_text.delta"
	}
	event := ""
	if ev.Event != "" {
		event = typ
	}
	return func(value string) SSEEvent {
		if s.sequence != nil {
			// Flushes are emitted immediately before the current frame.
			base["sequence_number"] = *s.sequence
		}
		if base["output_index"] == nil {
			if i, ok := s.itemIDs[baseItemID]; ok && i >= 0 {
				base["output_index"] = i
			}
		}
		base["type"], base["delta"] = typ, value
		return synthetic(event, base)
	}
}
