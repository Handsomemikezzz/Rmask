package protocol

import (
	"encoding/json"
	"strings"

	"rmask/core/engine"
	"rmask/gateway/internal/authz"
)

type blockKey struct{ item, part int }

type responseState struct {
	adapter     string
	rc          RestoreContext
	textAllowed bool
	texts       map[blockKey]*textBlock
	tools       map[blockKey]*toolBlock
	blocks      map[int]string
	items       map[int]*responseItem
	itemIDs     map[string]int
	provisional int
	closed      map[int]bool
	registered  string
	sequence    *int
	buffered    int
	ready       bool
	finished    bool
}

type textBlock struct {
	lexer *engine.StreamRestorer
	emit  func(string) SSEEvent
	done  bool
	copy  *responseText
}

type toolBlock struct {
	name, id    string
	allowed     bool
	provisional bool
	pending     strings.Builder
	emit        func(string) SSEEvent
	overflow    bool
	invalid     bool
	done        bool
	raw, result string
}

type responseItem struct {
	id, kind string
	done     bool
}

func (a adapter) NewResponseRestorer(rc RestoreContext) ResponseRestorer {
	if rc.ToolBytes <= 0 {
		rc.ToolBytes = 4 << 20
	}
	if rc.TotalBytes <= 0 {
		rc.TotalBytes = 64 << 20
	}
	if rc.CopyBytes <= 0 {
		rc.CopyBytes = min(rc.TotalBytes, 8<<20)
	}
	s := &responseState{adapter: a.name, rc: rc, texts: make(map[blockKey]*textBlock),
		tools: make(map[blockKey]*toolBlock), blocks: make(map[int]string), items: make(map[int]*responseItem),
		itemIDs: make(map[string]int), closed: make(map[int]bool), provisional: -1}
	s.textAllowed = s.authorized(authz.PositionText, "")
	return s
}

func (s *responseState) authorized(position authz.Position, name string) bool {
	return s.rc.Source != nil && s.rc.Authorize != nil &&
		(position != authz.PositionToolArgs || name != "") && s.rc.Authorize(position, name)
}

func (s *responseState) decision(allowed bool) bool {
	if s.rc.OnDecision != nil {
		s.rc.OnDecision(allowed)
	}
	return allowed
}

func (s *responseState) register(id string) error {
	if !validResponseID(id) || s.registered != "" && s.registered != id {
		return ErrOwner
	}
	if s.registered == id {
		return nil
	}
	if s.rc.RegisterResponse == nil || s.rc.RegisterResponse(id) != nil {
		return ErrOwner
	}
	s.registered = id
	return nil
}

func (s *responseState) Event(ev SSEEvent) ([]SSEEvent, error) {
	ev.HasData = ev.HasData || ev.Data != ""
	if s.finished || s.ready && ev.HasData {
		return nil, ErrStream
	}
	if !ev.HasData {
		return []SSEEvent{ev}, nil
	}
	if len(s.blocks)+len(s.closed)+len(s.items)+len(s.texts)+len(s.tools) >= 65536 {
		return nil, ErrStream
	}
	if s.adapter == Chat && ev.Data == "[DONE]" {
		for _, t := range s.tools {
			if !t.done {
				return nil, ErrStream
			}
		}
		s.ready = true
		ev.Terminal = true
		return append(s.flushTexts(), ev), nil
	}
	d, err := parse([]byte(ev.Data), false)
	if err != nil || d.root.kind != '{' {
		if s.adapter != Chat && ev.Event != "" && ev.Event != "message" && !s.nativeEvent(ev.Event) {
			return []SSEEvent{ev}, nil
		}
		return nil, ErrStream
	}
	if !d.root.unique() {
		return nil, ErrStream
	}
	s.sequence = nil
	if sequence, ok := d.root.get("sequence_number").index(); ok {
		s.sequence = &sequence
	}
	typ := d.root.get("type").str()
	if s.adapter != Chat && ev.Event != "" && ev.Event != "message" && ev.Event != typ &&
		(s.nativeEvent(ev.Event) || s.nativeEvent(typ)) {
		return nil, ErrStream
	}
	switch s.adapter {
	case Anthropic:
		return s.anthropicEvent(ev, d)
	case Chat:
		return s.chatEvent(ev, d)
	default:
		return s.responsesEvent(ev, d)
	}
}

func (s *responseState) nativeEvent(typ string) bool {
	if typ == "error" {
		return true
	}
	if s.adapter == Anthropic {
		switch typ {
		case "message_start", "message_delta", "message_stop", "content_block_start", "content_block_delta",
			"content_block_stop", "ping":
			return true
		}
	} else if s.adapter == Responses {
		switch typ {
		case "response.created", "response.queued", "response.in_progress", "response.completed", "response.failed", "response.incomplete",
			"response.output_item.added", "response.output_item.done", "response.content_part.added", "response.content_part.done",
			"response.output_text.delta", "response.output_text.done", "response.function_call_arguments.delta", "response.function_call_arguments.done":
			return true
		}
	}
	return false
}

func (s *responseState) Finish() ([]SSEEvent, error) {
	if !s.ready || s.finished {
		return nil, ErrStream
	}
	s.finished = true
	return nil, nil
}

// Abort ends the stream with the protocol's own error frame, so a client SDK
// raises instead of treating the cut-off stream as complete. Pending tool
// arguments are discarded and no normal end marker ([DONE], message_stop,
// response.completed) is ever sent.
func (s *responseState) Abort(string) []SSEEvent {
	s.finished = true
	s.tools, s.texts = nil, nil
	switch s.adapter {
	case Anthropic:
		return []SSEEvent{{Event: "error", Data: `{"type":"error","error":{"type":"api_error","message":"gateway stream aborted"}}`, HasData: true}}
	case Chat:
		return []SSEEvent{{Data: `{"error":{"type":"gateway_error","message":"stream aborted safely"}}`, HasData: true}}
	default:
		return []SSEEvent{{Event: "error", Data: `{"type":"error","error":{"type":"gateway_error","message":"stream aborted safely"}}`, HasData: true}}
	}
}

func eventOutput(ev SSEEvent, d *document) SSEEvent { return ev.withData(string(d.encode())) }

func synthetic(event string, v any) SSEEvent {
	data, _ := json.Marshal(v)
	return SSEEvent{Event: event, Data: string(data), HasData: true}
}

func segmentText(parts []engine.RestoreSegment) string {
	var out strings.Builder
	for _, part := range parts {
		out.WriteString(part.Text)
	}
	return out.String()
}

func (s *responseState) text(key blockKey) *textBlock {
	t := s.texts[key]
	if t == nil {
		t = &textBlock{}
		if s.decision(s.textAllowed) {
			t.lexer = engine.NewStreamRestorer(s.rc.Source)
		}
		s.texts[key] = t
	}
	return t
}

func (t *textBlock) write(d *document, n *node, emit func(string) SSEEvent) ([]SSEEvent, error) {
	if t.done || n == nil || n.kind != '"' {
		return nil, ErrStream
	}
	if t.lexer == nil {
		return nil, nil
	}
	if n.bad {
		return t.flush(false), nil
	}
	t.emit = emit
	d.put(n, segmentText(t.lexer.Write(n.text)))
	return nil, nil
}

func (t *textBlock) flush(done bool) []SSEEvent {
	t.done = t.done || done
	if t.lexer != nil && t.emit != nil {
		out := segmentText(t.lexer.Flush())
		if out != "" {
			return []SSEEvent{t.emit(out)}
		}
	}
	return nil
}

func (s *responseState) flushTexts() []SSEEvent {
	// Normally each protocol closes its own blocks at their end markers.
	// Chat also permits a [DONE] sentinel after content-only chunks.
	var out []SSEEvent
	for _, key := range orderedKeys(s.texts) {
		out = append(out, s.texts[key].flush(true)...)
	}
	return out
}

func (s *responseState) bindTool(key blockKey, name, id string, allowName bool) (*toolBlock, error) {
	if t := s.tools[key]; t != nil {
		if (t.name != "" && name != "" && name != t.name) || (t.id != "" && id != "" && id != t.id) {
			return nil, ErrStream
		}
		// A name or ID arriving late may establish identity for later
		// conflict checks, but cannot change the original authorization.
		if t.name == "" {
			t.name = name
		}
		if t.id == "" {
			t.id = id
		}
		return t, nil
	}
	t := &toolBlock{name: name, id: id, allowed: s.decision(allowName && s.authorized(authz.PositionToolArgs, name))}
	s.tools[key] = t
	return t, nil
}

func (s *responseState) fallback() {
	if s.rc.OnToolFallback != nil {
		s.rc.OnToolFallback()
	}
}

func (s *responseState) appendTool(t *toolBlock, n *node, emit func(string) SSEEvent) ([]SSEEvent, bool, error) {
	if t.done || n == nil || n.kind != '"' {
		return nil, false, ErrStream
	}
	if t.overflow {
		return nil, false, nil
	}
	if n.bad || len(n.text) > s.rc.ToolBytes-t.pending.Len() || len(n.text) > s.rc.TotalBytes-s.buffered {
		t.overflow = true
		s.fallback()
		out := s.drainTool(t, t.pending.String())
		return out, false, nil
	}
	if t.emit == nil {
		t.emit = emit
	}
	s.buffered += len(n.text)
	t.pending.WriteString(n.text)
	return nil, true, nil
}

func (s *responseState) drainTool(t *toolBlock, value string) []SSEEvent {
	n := t.pending.Len()
	s.buffered -= n
	t.pending.Reset()
	if n != 0 && t.emit != nil {
		return []SSEEvent{t.emit(value)}
	}
	return nil
}

func (s *responseState) endTool(t *toolBlock, full *node, remember bool) ([]SSEEvent, error) {
	if t.done {
		return nil, ErrStream
	}
	t.done = true
	if t.overflow {
		return nil, nil
	}
	raw := t.pending.String()
	if full != nil {
		if full.bad || full.kind != '"' || len(full.text) > s.rc.ToolBytes ||
			(raw != "" && raw != full.text) {
			t.invalid = true
		} else if raw == "" {
			raw = full.text
		}
	}
	// Reserve bounded space for the result reused by Responses copies.
	if remember && (len(raw) > s.rc.TotalBytes-s.buffered+t.pending.Len() || len(raw) > s.rc.CopyBytes) {
		t.invalid = true
	}
	result := raw
	if !t.invalid && t.allowed {
		result = s.restoreJSON(raw)
		if len(result) > s.rc.ToolBytes ||
			remember && len(raw)+len(result) > min(s.rc.TotalBytes-s.buffered+t.pending.Len(), s.rc.CopyBytes) {
			result = raw
			t.invalid = true
		}
	}
	if t.invalid {
		s.fallback()
	}
	out := s.drainTool(t, result)
	t.emit = nil
	if remember && !t.invalid && t.allowed {
		t.raw, t.result = raw, result
		s.buffered += len(raw) + len(result)
	}
	return out, nil
}

func (s *responseState) restoreJSON(raw string) string {
	d, err := parse([]byte(raw), false)
	if err != nil {
		s.fallback()
		return raw
	}
	s.restoreLeaves(d, d.root)
	encoded := d.encode()
	if !json.Valid(encoded) {
		s.fallback()
		return raw
	}
	return string(encoded)
}

func (s *responseState) restoreObject(d *document, n *node, allowed bool) {
	if !allowed || n == nil {
		return
	}
	if n.span.End-n.span.Start > s.rc.ToolBytes {
		s.fallback()
		return
	}
	raw := string(d.raw[n.span.Start:n.span.End])
	restored := s.restoreJSON(raw)
	if len(restored) > s.rc.ToolBytes {
		s.fallback()
	} else if restored != raw {
		d.replace(n, []byte(restored))
	}
}

func (s *responseState) restoreLeaves(d *document, n *node) {
	if n.kind == '"' && !n.bad {
		d.put(n, engine.RestoreIssued(n.text, s.rc.Source).Output)
	}
	for _, m := range n.obj {
		s.restoreLeaves(d, m.value)
	}
	for _, entry := range n.arr {
		s.restoreLeaves(d, entry)
	}
}

func (s *responseState) restoreText(d *document, n *node) {
	if n != nil && n.kind == '"' && !n.bad && s.decision(s.textAllowed) {
		d.put(n, engine.RestoreIssued(n.text, s.rc.Source).Output)
	}
}

func (s *responseState) restoreArgs(d *document, n *node, allowed bool) {
	if n == nil || n.kind != '"' || n.bad {
		return
	}
	if len(n.text) > s.rc.ToolBytes {
		s.fallback()
		return
	}
	if allowed {
		out := s.restoreJSON(n.text)
		if len(out) <= s.rc.ToolBytes {
			d.put(n, out)
		} else {
			s.fallback()
		}
	}
}
