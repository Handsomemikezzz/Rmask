package filter

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"rmask/core/engine"
	"rmask/llm/audit"
	"rmask/llm/authz"
	"rmask/llm/identity"
	"rmask/llm/keys"
	"rmask/llm/protocol"
	"rmask/llm/store"
)

var (
	errLarge    = errors.New("filter: body or node exceeds limit")
	errEncoding = errors.New("filter: invalid content encoding")
)

// Begin decodes, masks and commits one request. It returns a Txn only when
// the masked body is safe to forward: the mappings are committed and
// confirmed, and the re-decoded body passed verification. Otherwise it
// returns the Rejection to answer with, and nothing may be forwarded.
func (f *Filter) Begin(ctx context.Context, in Request) (*Txn, *Rejection) {
	event := in.Audit
	if event == nil {
		event = &audit.Event{}
	}
	for _, m := range []*map[string]int{&event.Media, &event.Restored, &event.NotFound} {
		if *m == nil {
			*m = make(map[string]int)
		}
	}
	t := &Txn{f: f, settings: in.Settings, principal: in.Principal, route: in.Route, event: event}
	if in.URL == nil {
		return nil, t.reject(404, "not_found")
	}
	a, endpoint, ok := Match(in.Method, in.URL)
	if !ok {
		return nil, t.reject(404, "not_found")
	}
	t.adapter, t.endpoint = a, endpoint
	event.Endpoint = endpoint.Path
	s := &t.settings
	if in.URL.RawQuery != "" {
		return nil, t.reject(400, "bad_request")
	}
	control, ok := controlHeaders(in.Header, a.Name())
	if !ok {
		return nil, t.reject(400, "bad_request")
	}
	t.header = control
	if in.ContentLength > int64(s.Limits.RequestBytes) {
		return nil, t.reject(413, "too_large")
	}
	raw := in.Body
	if raw == nil {
		raw = http.NoBody
	}
	body, err := decodeBody(raw, in.Header.Values("Content-Encoding"), s.Limits.RequestBytes, s.Limits.DecodedBytes)
	if err != nil {
		if errors.Is(err, errLarge) {
			return nil, t.reject(413, "too_large")
		}
		return nil, t.reject(400, "bad_request")
	}
	request, err := a.DecodeRequest(body)
	if err != nil {
		if errors.Is(err, protocol.ErrJSONSize) {
			return nil, t.reject(413, "too_large")
		}
		return nil, t.reject(400, "bad_request")
	}
	event.Model = request.Model
	if len(request.Unknown) != 0 {
		return nil, t.reject(400, "unknown_field")
	}
	for _, m := range request.Media {
		event.Media[m.MIME]++
		if m.FileID {
			event.FileIDs++
		}
	}
	if len(request.Media) != 0 && !s.AllowUnscannedMedia {
		return nil, t.reject(400, "unscanned_media")
	}
	if s.Keys == nil {
		return nil, t.reject(503, "store_unavailable")
	}
	if s.Policy == nil || s.Restore == nil {
		return nil, t.reject(500, "policy")
	}
	scope, err := f.scope(ctx, in.Header, request, in.Principal, s.Keys, in.Route.ID)
	if err != nil {
		if errors.Is(err, identity.ErrIdentity) || errors.Is(err, authz.ErrContinuation) {
			return nil, t.reject(403, "forbidden")
		}
		return nil, t.reject(503, "store_unavailable")
	}
	t.scope = scope
	event.ScopeID = scope.ID
	request.SetPseudonym(keys.MetadataPseudonym(s.Keys.TenantScopeHMACKey(), "", scope.ID))
	// The memo lives with the principal, not the (client-chosen) session.
	var target *sentTarget
	if in.Route.Memo != "" {
		if container, err := identity.ComputeScopeID(s.Keys.TenantScopeHMACKey(), in.Principal.PrincipalID, ""); err == nil {
			target = &sentTarget{container: store.Scope{Tenant: in.Principal.Tenant, ID: container}, route: in.Route.Memo}
		}
	}
	m, err := f.mask(ctx, s, scope, target, a, request)
	if err != nil {
		if m.commit.LeaseID != "" {
			f.release(scope, m.commit.LeaseID)
		}
		switch {
		case errors.Is(err, errLarge), errors.Is(err, engine.ErrTooLarge):
			return nil, t.reject(413, "too_large")
		case errors.Is(err, errSensitiveStructure):
			return nil, t.reject(400, "policy")
		case errors.Is(err, engine.ErrUnsafe):
			return nil, t.reject(500, "unsafe_render")
		case errors.Is(err, store.ErrConflict):
			return nil, t.reject(503, "mapping_conflict")
		case errors.Is(err, store.ErrUnavailable), errors.Is(err, store.ErrInvalid), errors.Is(err, store.ErrCapacity):
			return nil, t.reject(503, "store_unavailable")
		default:
			return nil, t.reject(500, "policy")
		}
	}
	t.m = m
	event.Hits = m.hits
	event.SentReplayed, event.SentFallback = m.sentReplayed, m.sentFallback
	t.ctx, t.stop = f.keepLease(ctx, scope, m.commit.LeaseID)
	return t, nil
}

// scope is the request's mapping scope: tenant + principal, narrowed by a
// session signal when there is one, or inherited from an owned Responses
// continuation.
func (f *Filter) scope(ctx context.Context, header http.Header, req *protocol.Request,
	p identity.Principal, ring *keys.TenantKeys, route string) (store.Scope, error) {
	session := req.Session.Key()
	present := req.Session.Present
	if values := header.Values("X-Rmask-Session"); len(values) != 0 {
		if len(values) != 1 {
			return store.Scope{}, identity.ErrIdentity
		}
		session, present = values[0], true
	}
	for _, hint := range []string{req.Session.UserID, req.Session.User, req.Session.SafetyIdentifier, req.Session.PromptCacheKey} {
		if _, err := identity.NormalizeIdentity(hint); err != nil {
			return store.Scope{}, err
		}
	}
	normalized, err := identity.NormalizeIdentity(session)
	if err != nil || present && normalized == "" {
		return store.Scope{}, identity.ErrIdentity
	}
	id, err := identity.ComputeScopeID(ring.TenantScopeHMACKey(), p.PrincipalID, normalized)
	if err != nil {
		return store.Scope{}, err
	}
	if len(req.Refs) != 0 {
		requested := ""
		if present {
			requested = id
		}
		ctx, cancel := context.WithTimeout(ctx, f.storeTimeout)
		defer cancel()
		return authz.ResolveContinuation(ctx, f.db, ring, p, req.Refs[0].ID, route, requested)
	}
	return store.Scope{Tenant: p.Tenant, ID: id}, nil
}

func decodeBody(raw io.Reader, encodings []string, wire, decoded int) ([]byte, error) {
	// Buffer the bounded wire body so the wire limit applies even when the
	// gzip stream ends before its enclosing HTTP body.
	b, err := readBounded(raw, wire)
	if err != nil {
		return nil, err
	}
	reader, close, err := decodedReader(bytes.NewReader(b), encodings)
	if err != nil {
		return nil, err
	}
	defer close()
	return readBounded(reader, decoded)
}

func readBounded(reader io.Reader, limit int) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if len(body) > limit {
		return nil, errLarge
	}
	return body, err
}

func decodedReader(raw io.Reader, encodings []string) (io.Reader, func(), error) {
	if len(encodings) == 0 || len(encodings) == 1 && strings.EqualFold(strings.TrimSpace(encodings[0]), "identity") {
		return raw, func() {}, nil
	}
	if len(encodings) != 1 || !strings.EqualFold(strings.TrimSpace(encodings[0]), "gzip") {
		return nil, nil, errEncoding
	}
	z, err := gzip.NewReader(raw)
	if err != nil {
		return nil, nil, errEncoding
	}
	return z, func() { _ = z.Close() }, nil
}

// IsEventStream reports whether an upstream response is an SSE stream, to be
// restored with RestoreStream rather than RestoreBody.
func IsEventStream(header http.Header) bool {
	typ, _, _ := mime.ParseMediaType(header.Get("Content-Type"))
	return typ == "text/event-stream"
}

// DefaultAnthropicVersion is sent when an Anthropic client sends none.
const DefaultAnthropicVersion = "2023-06-01"

// controlHeaders returns the client protocol controls that are forwarded
// upstream: anthropic-version and anthropic-beta for Anthropic, OpenAI-Beta
// for OpenAI. Each must appear at most once and hold a short list of plain
// tokens (no CR/LF, quotes or spaces inside a token); anything else rejects
// the request. Credentials and every other client header are never forwarded.
func controlHeaders(in http.Header, adapter string) (http.Header, bool) {
	out := make(http.Header)
	one := func(name string, valid func(string) bool) bool {
		values := in.Values(name)
		switch {
		case len(values) == 0:
			return true
		case len(values) > 1 || len(values[0]) > 512 || !valid(values[0]):
			return false
		}
		out.Set(name, values[0])
		return true
	}
	switch adapter {
	case protocol.Anthropic:
		if !one("Anthropic-Version", anthropicVersion) || !one("Anthropic-Beta", tokenList) {
			return nil, false
		}
		if out.Get("Anthropic-Version") == "" {
			out.Set("Anthropic-Version", DefaultAnthropicVersion)
		}
	default:
		if !one("OpenAI-Beta", tokenList) {
			return nil, false
		}
	}
	return out, true
}

func anthropicVersion(v string) bool {
	if len(v) != len("2006-01-02") {
		return false
	}
	_, err := time.Parse("2006-01-02", v)
	return err == nil
}

// tokenList accepts "a,b" or "a, b" where each token is [A-Za-z0-9._=-]+.
func tokenList(v string) bool {
	if v == "" {
		return false
	}
	for _, token := range strings.Split(v, ",") {
		token = strings.TrimPrefix(token, " ")
		if token == "" || len(token) > 128 {
			return false
		}
		for _, c := range token {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '=' || c == '-') {
				return false
			}
		}
	}
	return true
}
