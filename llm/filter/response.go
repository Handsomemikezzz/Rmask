package filter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"rmask/core/engine"
	"rmask/llm/audit"
	"rmask/llm/authz"
	"rmask/llm/keys"
	"rmask/llm/protocol"
	"rmask/llm/store"
)

// UpstreamStatus records the upstream's answer. A 2xx status means the
// upstream accepted the masked request: its texts are now sent, so the
// sent-text memo is written in the background, and the response may be
// restored. Any other status returns false; relay it with ReadUpstreamError
// and restore nothing.
func (t *Txn) UpstreamStatus(status int) bool {
	if status < 200 || status >= 300 {
		return false
	}
	if !t.accepted {
		t.accepted = true
		t.f.sentSaveAsync(t.m.sent)
	}
	return true
}

// response starts restoring the one 2xx response of this transaction.
func (t *Txn) response(header http.Header, body io.Reader) (protocol.ResponseRestorer, io.Reader, *Rejection) {
	if !t.accepted || t.source != nil {
		return nil, nil, t.reject(502, "upstream_error")
	}
	reader, close, err := decodedReader(body, header.Values("Content-Encoding"))
	if err != nil {
		return nil, nil, t.reject(502, "upstream_error")
	}
	t.closeBody = close
	event, s, scope, f := t.event, &t.settings, t.scope, t.f
	event.Decision, event.Reason = "forward", "ok"
	source := &responseSource{filter: f, ctx: t.ctx, scope: scope, ring: s.Keys, rows: t.m.rows,
		force: s.RemaskRestoredShortValues, event: event, budget: s.Limits.ResponseBytes,
		indexKey: s.Keys.ScopeIndexHMACKey(scope.ID), seen: make(map[string]bool),
		marks: make(map[string]bool), marked: make(map[string]bool)}
	t.source = source
	restorer := t.adapter.NewResponseRestorer(protocol.RestoreContext{
		Source: source,
		Authorize: func(position authz.Position, tool string) bool {
			return !t.endpoint.MaskOnly && s.Restore.Decide(authz.RestoreQuery{
				Principal: t.principal, Endpoint: t.endpoint.Path, Position: position, ToolName: tool}) == authz.ActionRestore
		},
		OnDecision: func(allowed bool) {
			if allowed {
				event.RestoreAuthorized++
			} else {
				event.RestoreMasked++
			}
		},
		RegisterResponse: func(id string) error {
			write, cancel := context.WithTimeout(t.ctx, f.storeTimeout)
			defer cancel()
			k := s.Keys.TenantRespHMACKey()
			return f.db.PutResponseOwner(write, scope.Tenant, keys.ResponseIndex(k, id), store.Owner{
				PrincipalIndex: keys.PrincipalIndex(k, t.principal.PrincipalID), ScopeID: scope.ID, UpstreamRoute: t.route.ID},
				max(s.RetentionTTL, f.leaseTTL))
		},
		OnToolFallback: func() { event.ResponseFallback++ },
		ToolBytes:      s.Limits.ToolBytes, TotalBytes: s.Limits.ResponseBytes,
	})
	return restorer, reader, nil
}

// RestoreBody restores a non-streaming 2xx response (body as received, with
// its Content-Encoding in header) and returns the body to send to the client.
// On a rejection nothing restored may be sent.
func (t *Txn) RestoreBody(header http.Header, body io.Reader) ([]byte, *Rejection) {
	restorer, reader, rej := t.response(header, body)
	if rej != nil {
		return nil, rej
	}
	b, err := readBounded(reader, t.settings.Limits.ResponseBytes)
	if err != nil {
		return nil, t.reject(502, "upstream_error")
	}
	out, err := restorer.Body(b)
	switch {
	case errors.Is(err, protocol.ErrOwner) || t.ctx.Err() != nil:
		return nil, t.reject(503, "store_unavailable")
	case err != nil || len(out) > t.settings.Limits.ResponseBytes:
		return nil, t.reject(502, "upstream_error")
	}
	return out, nil
}

// RestoreStream restores a 2xx SSE response and hands each batch of restored
// frames to write, in order; the first call to write starts the client
// response. It ends after the upstream's terminal event or the end of the
// stream. On failure after the response started, it writes the protocol's
// abort frames (never a normal end, and never a partial tool argument) and
// returns nil. A non-nil Rejection means nothing was written: answer with it
// instead.
func (t *Txn) RestoreStream(header http.Header, body io.Reader, write func([]protocol.SSEEvent) error) *Rejection {
	restorer, reader, rej := t.response(header, body)
	if rej != nil {
		return rej
	}
	if t.endpoint.MaskOnly {
		return t.reject(502, "upstream_error")
	}
	return t.stream(restorer, reader, write)
}

func (t *Txn) stream(restorer protocol.ResponseRestorer, reader io.Reader,
	emit func([]protocol.SSEEvent) error) (result *Rejection) {
	ctx, event := t.ctx, t.event
	events := protocol.NewSSEReader(reader, t.settings.Limits.EventBytes)
	started := false
	write := func(frames []protocol.SSEEvent) error {
		if len(frames) == 0 {
			return nil
		}
		started = true
		return emit(frames)
	}
	abort := func(err error) {
		if !started && (errors.Is(err, protocol.ErrOwner) || ctx.Err() != nil) {
			result = t.reject(503, "store_unavailable")
			return
		}
		event.Decision, event.Reason = "abort", "aborted"
		if frames := restorer.Abort("aborted"); len(frames) != 0 {
			_ = write(frames)
		} else if !started {
			result = &Rejection{Status: 502, Code: "aborted"}
		}
	}
	defer func() {
		if recover() != nil {
			abort(protocol.ErrStream)
		}
	}()
	for {
		frame, err := events.Read()
		if ctx.Err() != nil {
			abort(ctx.Err())
			return
		}
		if errors.Is(err, io.EOF) {
			out, err := restorer.Finish()
			if err == nil {
				err = write(out)
			}
			if err != nil {
				abort(err)
			}
			return
		}
		if err == nil {
			var out []protocol.SSEEvent
			out, err = restorer.Event(frame)
			if err == nil {
				err = ctx.Err()
			}
			if err == nil {
				err = write(out)
			}
			if err == nil && len(out) != 0 && out[len(out)-1].Terminal {
				tail, finishErr := restorer.Finish()
				if finishErr == nil {
					finishErr = write(tail)
				}
				if finishErr != nil {
					abort(finishErr)
				}
				return
			}
		}
		if err != nil {
			abort(err)
			return
		}
	}
}

func (f *Filter) keepLease(ctx context.Context, scope store.Scope, id string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	if id == "" {
		// The request used no mapping, so there is nothing to keep pinned.
		return ctx, cancel
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if recover() != nil {
				cancel()
			}
		}()
		tick := time.NewTicker(f.leaseTTL / 3)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				renew, stop := context.WithTimeout(ctx, min(f.storeTimeout, f.leaseTTL/3))
				err := f.db.RenewLease(renew, scope, id, f.leaseTTL)
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(); <-done }
}

func (f *Filter) release(scope store.Scope, id string) {
	if db, ok := f.db.(store.LeaseReleaser); ok {
		ctx, cancel := context.WithTimeout(context.Background(), f.storeTimeout)
		defer cancel()
		_ = db.ReleaseLease(ctx, scope, id)
	}
}

type responseSource struct {
	filter      *Filter
	ctx         context.Context
	scope       store.Scope
	ring        *keys.TenantKeys
	indexKey    keys.Key
	rows        map[string]store.Record
	force       bool
	event       *audit.Event
	seen, marks map[string]bool
	marked      map[string]bool
	budget      int
}

func (s *responseSource) row(id string) (store.Record, bool) {
	if engine.CheckID(id) != nil || s.ctx.Err() != nil {
		return store.Record{}, false
	}
	if s.seen[id] {
		r, ok := s.rows[id]
		return r, ok
	}
	if r, ok := s.rows[id]; ok {
		return r, true
	}
	// Bound per-response random store lookups and result cache.
	if len(s.seen) >= maxLookups {
		return store.Record{}, false
	}
	s.seen[id] = true
	ctx, cancel := context.WithTimeout(s.ctx, s.filter.storeTimeout)
	defer cancel()
	rows, err := s.filter.db.Get(ctx, s.scope, []string{id})
	r, ok := rows[id]
	if err != nil || !ok {
		return store.Record{}, false
	}
	if s.rows == nil {
		s.rows = make(map[string]store.Record)
	}
	s.rows[id] = r
	return r, true
}

func (s *responseSource) ValueOf(p string) (string, bool) {
	at := strings.LastIndexByte(p, '_')
	if at <= len(engine.Prefix) {
		return "", false
	}
	id, kind := p[at+1:], p[len(engine.Prefix):at]
	r, ok := s.row(id)
	if !ok || r.Placeholder() != p {
		s.event.NotFound[kind]++
		return "", false
	}
	value, err := decrypt(s.ring, s.scope, s.indexKey, r)
	if err != nil || len(value) > s.budget {
		s.event.NotFound[kind]++
		return "", false
	}
	switch {
	case r.RestoredAt != 0:
		// Already recorded in the store: no further write is needed.
	case s.force && (len(value) < 8 || !engine.HasLeakedValue(value, value, false)):
		if !s.marked[id] {
			ctx, cancel := context.WithTimeout(s.ctx, s.filter.storeTimeout)
			err := s.filter.db.MarkRestored(ctx, s.scope, []string{id})
			cancel()
			if err != nil {
				return "", false
			}
			s.marked[id] = true
		}
	default:
		s.marks[id] = true
	}
	s.event.Restored[kind]++
	s.budget -= len(value)
	return value, true
}

func (s *responseSource) PlaceholderByID(id string) (string, bool) {
	r, ok := s.row(id)
	if !ok {
		return "", false
	}
	return r.Placeholder(), true
}

func (s *responseSource) markAsync() {
	if len(s.marks) == 0 {
		return
	}
	select {
	case s.filter.markers <- struct{}{}:
		ids := sortedKeys(s.marks)
		f, scope := s.filter, s.scope
		go func() {
			defer func() { <-f.markers; _ = recover() }()
			ctx, stop := context.WithTimeout(context.Background(), f.storeTimeout)
			defer stop()
			for len(ids) > 0 {
				n := min(len(ids), store.MaxNew)
				_ = f.db.MarkRestored(ctx, scope, ids[:n])
				ids = ids[n:]
			}
		}()
	default:
		// Best-effort marking must not consume unbounded shutdown capacity.
	}
}

// UpstreamError is the fixed-format description of a failed upstream
// response that may be relayed to the client. Type and Code are kept only
// from a known list, and Message only when, after engine.Redact, it consists
// of known diagnostic words and redaction markers; otherwise each is a fixed
// value. Nothing else of the upstream body is kept.
type UpstreamError struct {
	Status  int
	Type    string
	Code    string
	Message string
}

// ReadUpstreamError reads at most 16 KiB of a non-2xx upstream response
// (body as received, with its Content-Encoding in header) and returns the
// sanitized error to relay. A status outside 400-599 becomes 502.
func ReadUpstreamError(status int, header http.Header, body io.Reader) UpstreamError {
	if status < 400 || status > 599 {
		status = 502
	}
	out := UpstreamError{status, "upstream_error", "upstream_error", "Upstream request failed"}
	r, close, err := decodedReader(body, header.Values("Content-Encoding"))
	if err != nil {
		return out
	}
	defer close()
	raw, err := readBounded(r, 16<<10)
	if err != nil {
		return out
	}
	// Same shape as the gateway's own error envelope: a "status" that is not
	// a number makes the body unparsable, as before.
	var wrapper struct {
		Error struct {
			Status  int    `json:"status"`
			Type    string `json:"type"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &wrapper) != nil {
		return out
	}
	in := wrapper.Error
	switch in.Type {
	case "invalid_request_error", "authentication_error", "permission_error", "not_found_error", "rate_limit_error", "api_error", "overloaded_error", "server_error", "billing_error":
		out.Type = in.Type
	}
	switch in.Code {
	case "invalid_api_key", "model_not_found", "context_length_exceeded", "rate_limit_exceeded", "insufficient_quota", "invalid_request_error", "server_error", "overloaded_error", "content_policy_violation":
		out.Code = in.Code
	}
	if safe := safeUpstreamMessage(engine.Redact(in.Message)); safe != "" {
		out.Message = safe
	}
	return out
}

// A recognized diagnostic can contain redaction markers. Unknown prose may
// echo unscanned media or opaque signed fields, so use a fixed message for it.
func safeUpstreamMessage(s string) string {
	if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	words := strings.Fields(s)
	for _, word := range words {
		trimmed := strings.Trim(word, ".,:;!?()")
		switch strings.ToLower(trimmed) {
		case "invalid", "request", "failed", "authentication", "permission", "denied", "not", "found", "model", "rate",
			"limit", "exceeded", "server", "error", "service", "unavailable", "overloaded", "api", "key", "incorrect",
			"missing", "context", "length", "is", "for", "the", "token", "timeout", "provided":
			continue
		}
		if !strings.HasPrefix(trimmed, "[REDACTED:") || !strings.HasSuffix(trimmed, "]") ||
			!engine.ValidKind(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[REDACTED:"), "]")) {
			return ""
		}
	}
	return s[:min(len(s), 256)]
}
