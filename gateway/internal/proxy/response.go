package proxy

import (
	"bytes"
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
	"rmask/gateway/internal/audit"
	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/authz"
	"rmask/gateway/internal/config"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/protocol"
	"rmask/gateway/internal/store"
)

func (h *Handler) forward(w *responseWriter, parent context.Context, t config.Tenant, scope store.Scope,
	route tenantRoute, a protocol.Adapter, endpoint protocol.Endpoint, p authn.Principal,
	m maskResult, event *audit.Event) {
	body := m.body
	ctx, stop := h.keepLease(parent, scope, m.commit.LeaseID)
	defer stop()
	u := *route.url
	// The configured URL is a trusted base, e.g. https://api.openai.com.
	u.Path = strings.TrimRight(u.Path, "/") + endpoint.Path
	u.RawPath = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		reject(w, event, 502, "upstream_error")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Accept-Encoding", "identity")
	for name, values := range m.headers {
		req.Header[name] = append([]string(nil), values...)
	}
	if a.Name() == protocol.Anthropic {
		req.Header.Set("X-Api-Key", route.upstream.Credential())
		if req.Header.Get("Anthropic-Version") == "" {
			req.Header.Set("Anthropic-Version", defaultAnthropicVersion)
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+route.upstream.Credential())
	}
	res, err := h.client.Do(req)
	if err != nil {
		status, code := 502, "upstream_error"
		if ctx.Err() != nil {
			status, code = 503, "store_unavailable"
		}
		reject(w, event, status, code)
		return
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		event.Decision, event.Reason = "forward", "upstream_error"
		emitError(w, upstreamError(res))
		return
	}
	// The upstream accepted the request: its texts are now sent.
	h.sentSaveAsync(m.sent)
	raw := res.Body
	reader, close, err := decodedReader(raw, res.Header.Values("Content-Encoding"))
	if err != nil {
		reject(w, event, 502, "upstream_error")
		return
	}
	defer close()
	event.Decision, event.Reason = "forward", "ok"
	source := &responseSource{handler: h, ctx: ctx, scope: scope, ring: t.Keys, rows: m.rows,
		force: t.RemaskRestoredShortValues, event: event, budget: t.Limits.ResponseBytes,
		indexKey: t.Keys.ScopeIndexHMACKey(scope.ID), seen: make(map[string]bool),
		marks: make(map[string]bool), marked: make(map[string]bool)}
	defer source.markAsync()
	restorer := a.NewResponseRestorer(protocol.RestoreContext{
		Source: source,
		Authorize: func(position authz.Position, tool string) bool {
			return !endpoint.MaskOnly && t.Restore.Decide(authz.RestoreQuery{
				Principal: p, Endpoint: endpoint.Path, Position: position, ToolName: tool}) == authz.ActionRestore
		},
		OnDecision: func(allowed bool) {
			if allowed {
				event.RestoreAuthorized++
			} else {
				event.RestoreMasked++
			}
		},
		RegisterResponse: func(id string) error {
			write, cancel := context.WithTimeout(ctx, h.storeTimeout)
			defer cancel()
			k := t.Keys.TenantRespHMACKey()
			return h.db.PutResponseOwner(write, scope.Tenant, keys.ResponseIndex(k, id), store.Owner{
				PrincipalIndex: keys.PrincipalIndex(k, p.PrincipalID), ScopeID: scope.ID, UpstreamRoute: route.upstream.ID},
				max(t.Retention.TTL, h.leaseTTL))
		},
		OnToolFallback: func() { event.ResponseFallback++ },
		ToolBytes:      t.Limits.ToolBytes, TotalBytes: t.Limits.ResponseBytes,
	})
	if mediaType(res.Header) == "text/event-stream" {
		if endpoint.MaskOnly {
			reject(w, event, 502, "upstream_error")
			return
		}
		h.stream(w, ctx, restorer, reader, res.StatusCode, t.Limits.EventBytes, event)
		return
	}
	b, err := readBounded(reader, t.Limits.ResponseBytes)
	if err != nil {
		reject(w, event, 502, "upstream_error")
		return
	}
	out, err := restorer.Body(b)
	switch {
	case errors.Is(err, protocol.ErrOwner) || ctx.Err() != nil:
		reject(w, event, 503, "store_unavailable")
	case err != nil || len(out) > t.Limits.ResponseBytes:
		reject(w, event, 502, "upstream_error")
	default:
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		controller := http.NewResponseController(w)
		_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
		defer controller.SetWriteDeadline(time.Time{})
		w.WriteHeader(res.StatusCode)
		_, _ = w.Write(out)
	}
}

func (h *Handler) stream(w *responseWriter, ctx context.Context, restorer protocol.ResponseRestorer,
	reader io.Reader, status, maxEvent int, event *audit.Event) {
	events := protocol.NewSSEReader(reader, maxEvent)
	controller := http.NewResponseController(w)
	write := func(frames []protocol.SSEEvent) error {
		if len(frames) == 0 {
			return nil
		}
		if !w.written {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Accel-Buffering", "no")
			w.WriteHeader(status)
		}
		for _, frame := range frames {
			_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
			err := protocol.WriteSSE(w, frame)
			if err == nil {
				err = controller.Flush()
			}
			_ = controller.SetWriteDeadline(time.Time{})
			if err != nil && !errors.Is(err, http.ErrNotSupported) {
				return err
			}
		}
		return nil
	}
	abort := func(err error) {
		if !w.written && (errors.Is(err, protocol.ErrOwner) || ctx.Err() != nil) {
			reject(w, event, 503, "store_unavailable")
			return
		}
		event.Decision, event.Reason = "abort", "aborted"
		if frames := restorer.Abort("aborted"); len(frames) != 0 {
			_ = write(frames)
		} else if !w.written {
			emitError(w, publicError{502, "gateway_error", "aborted", "Bad Gateway"})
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

func (h *Handler) keepLease(ctx context.Context, scope store.Scope, id string) (context.Context, func()) {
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
		tick := time.NewTicker(h.leaseTTL / 3)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				renew, stop := context.WithTimeout(ctx, min(h.storeTimeout, h.leaseTTL/3))
				err := h.db.RenewLease(renew, scope, id, h.leaseTTL)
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

type leaseReleaser interface {
	ReleaseLease(context.Context, store.Scope, string) error
}

func (h *Handler) release(scope store.Scope, id string) {
	if db, ok := h.db.(leaseReleaser); ok {
		ctx, cancel := context.WithTimeout(context.Background(), h.storeTimeout)
		defer cancel()
		_ = db.ReleaseLease(ctx, scope, id)
	}
}

type responseSource struct {
	handler     *Handler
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
	ctx, cancel := context.WithTimeout(s.ctx, s.handler.storeTimeout)
	defer cancel()
	rows, err := s.handler.db.Get(ctx, s.scope, []string{id})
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
			ctx, cancel := context.WithTimeout(s.ctx, s.handler.storeTimeout)
			err := s.handler.db.MarkRestored(ctx, s.scope, []string{id})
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
	case s.handler.markers <- struct{}{}:
		ids := sortedKeys(s.marks)
		h, scope := s.handler, s.scope
		go func() {
			defer func() { <-h.markers; _ = recover() }()
			ctx, stop := context.WithTimeout(context.Background(), h.storeTimeout)
			defer stop()
			for len(ids) > 0 {
				n := min(len(ids), store.MaxNew)
				_ = h.db.MarkRestored(ctx, scope, ids[:n])
				ids = ids[n:]
			}
		}()
	default:
		// Best-effort marking must not consume unbounded shutdown capacity.
	}
}

func upstreamError(res *http.Response) publicError {
	status := res.StatusCode
	if status < 400 || status > 599 {
		status = 502
	}
	out := publicError{status, "upstream_error", "upstream_error", "Upstream request failed"}
	r, close, err := decodedReader(res.Body, res.Header.Values("Content-Encoding"))
	if err != nil {
		return out
	}
	defer close()
	raw, err := readBounded(r, 16<<10)
	if err != nil {
		return out
	}
	var wrapper errorEnvelope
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
