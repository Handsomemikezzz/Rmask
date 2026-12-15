package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"rmask/core/engine"
	"rmask/gateway/internal/audit"
	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/authz"
	"rmask/gateway/internal/config"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/known"
	"rmask/gateway/internal/protocol"
	"rmask/gateway/internal/store"
)

var (
	ErrOptions  = errors.New("proxy: invalid dependencies")
	errLarge    = errors.New("proxy: body or node exceeds limit")
	errEncoding = errors.New("proxy: invalid content encoding")
)

type Options struct {
	Config *config.Config
	Store  store.Store
	// Sent holds the sent-text memo. When nil, Store is used if it implements
	// store.SentStore; config sent.enabled: false turns the memo off.
	Sent          store.SentStore
	Known         *known.Cache
	Authenticator *authn.Authenticator
	Audit         *audit.Logger
	Client        *http.Client
	LeaseTTL      time.Duration
	StoreTimeout  time.Duration
}

type tenantRoute struct {
	url      *url.URL
	upstream config.Upstream
	memo     string // routeIdentity, for the sent-text memo
}

type Handler struct {
	config                 *config.Config
	db                     store.Store
	sent                   store.SentStore
	known                  *known.Cache
	auth                   *authn.Authenticator
	audit                  *audit.Logger
	client                 *http.Client
	adapters               []protocol.Adapter
	slots                  map[string]chan struct{}
	routes                 map[string]map[string]tenantRoute
	markers                chan struct{}
	sentWrites             chan struct{}  // bounds background memo writes
	sentWG                 sync.WaitGroup // tracks them (tests wait on it)
	leaseTTL, storeTimeout time.Duration
}

func New(o Options) (*Handler, error) {
	if o.Config == nil || o.Store == nil {
		return nil, ErrOptions
	}
	if o.Authenticator == nil {
		o.Authenticator = o.Config.Authenticator
	}
	if o.Authenticator == nil {
		return nil, ErrOptions
	}
	if o.Known == nil {
		o.Known = known.New(o.Store, o.Config.Known)
	}
	if o.Sent == nil {
		o.Sent, _ = o.Store.(store.SentStore)
	}
	if o.Audit == nil {
		o.Audit = audit.New(nil)
	}
	if o.Client == nil {
		o.Client = http.DefaultClient
	}
	client := *o.Client
	// Credentials and masked inputs may only go to the configured origin.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Jar = nil
	if o.LeaseTTL <= 0 {
		o.LeaseTTL = 30 * time.Second
	}
	if o.LeaseTTL < 3*time.Millisecond {
		return nil, ErrOptions
	}
	if o.StoreTimeout <= 0 {
		o.StoreTimeout = 5 * time.Second
	}
	h := &Handler{config: o.Config, db: o.Store, sent: o.Sent, known: o.Known, auth: o.Authenticator, audit: o.Audit, client: &client,
		adapters: protocol.Adapters(), slots: make(map[string]chan struct{}), routes: make(map[string]map[string]tenantRoute),
		markers: make(chan struct{}, 32), sentWrites: make(chan struct{}, 64), leaseTTL: o.LeaseTTL, storeTimeout: o.StoreTimeout}
	for name, t := range o.Config.Tenants {
		if t.Limits.Concurrency <= 0 || t.Restore == nil || t.Policy == nil {
			return nil, ErrOptions
		}
		h.slots[name] = make(chan struct{}, t.Limits.Concurrency)
		h.routes[name] = make(map[string]tenantRoute)
		for _, route := range t.Upstreams {
			u, err := url.Parse(route.URL)
			if err != nil || u.Host == "" || h.routes[name][route.Protocol].url != nil {
				return nil, ErrOptions
			}
			h.routes[name][route.Protocol] = tenantRoute{u, route, routeIdentity(u, route)}
		}
	}
	return h, nil
}

type errorEnvelope struct {
	Error publicError `json:"error"`
}
type publicError struct {
	Status  int    `json:"status"`
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func emitError(w http.ResponseWriter, err publicError) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(err.Status)
	_ = json.NewEncoder(w).Encode(errorEnvelope{err})
}

func reject(w http.ResponseWriter, event *audit.Event, status int, code string) {
	event.Decision, event.Reason = "reject", code
	emitError(w, publicError{status, "gateway_error", code, http.StatusText(status)})
}

type responseWriter struct {
	http.ResponseWriter
	written bool
}

func (w *responseWriter) WriteHeader(n int) {
	if !w.written {
		w.written = true
		w.ResponseWriter.WriteHeader(n)
	}
}

func (w *responseWriter) Write(p []byte) (int, error) {
	if !w.written {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	writer := &responseWriter{ResponseWriter: w}
	start := time.Now()
	event := &audit.Event{Decision: "reject", Reason: "aborted", Media: make(map[string]int),
		Restored: make(map[string]int), NotFound: make(map[string]int)}
	defer func() {
		if recover() != nil {
			event.Decision, event.Reason = "abort", "aborted"
			if !writer.written {
				emitError(writer, publicError{500, "gateway_error", "internal_error", "Internal Server Error"})
			}
		}
		event.Latency = time.Since(start)
		h.log(*event)
	}()
	h.handle(writer, r, event)
}

func (h *Handler) log(event audit.Event) {
	defer func() { _ = recover() }()
	_ = h.audit.Write(event)
}

func (h *Handler) handle(w *responseWriter, r *http.Request, event *audit.Event) {
	principal, err := h.auth.Authenticate(r.Header)
	if err != nil {
		reject(w, event, 401, "unauthenticated")
		return
	}
	event.Tenant, event.KeyID = principal.Tenant, principal.KeyID
	t, ok := h.config.Tenants[principal.Tenant]
	if !ok {
		reject(w, event, 403, "forbidden")
		return
	}
	limit := h.slots[t.ID]
	select {
	case limit <- struct{}{}:
		defer func() { <-limit }()
	default:
		reject(w, event, 429, "rate_limited")
		return
	}
	var a protocol.Adapter
	var endpoint protocol.Endpoint
	for _, candidate := range h.adapters {
		if ep, ok := candidate.Match(r.Method, r.URL.Path); ok {
			a, endpoint = candidate, ep
			break
		}
	}
	if a == nil || r.URL.RawPath != "" && r.URL.EscapedPath() != r.URL.Path {
		reject(w, event, 404, "not_found")
		return
	}
	event.Endpoint = endpoint.Path
	route, ok := h.routes[t.ID][a.Name()]
	if !ok {
		reject(w, event, 403, "forbidden")
		return
	}
	if r.URL.RawQuery != "" {
		reject(w, event, 400, "bad_request")
		return
	}
	control, ok := controlHeaders(r.Header, a.Name())
	if !ok {
		reject(w, event, 400, "bad_request")
		return
	}
	if r.ContentLength > int64(t.Limits.RequestBytes) {
		reject(w, event, 413, "too_large")
		return
	}
	body, err := decodeBody(r.Body, r.Header.Values("Content-Encoding"), t.Limits.RequestBytes, t.Limits.DecodedBytes)
	if err != nil {
		if errors.Is(err, errLarge) {
			reject(w, event, 413, "too_large")
		} else {
			reject(w, event, 400, "bad_request")
		}
		return
	}
	request, err := a.DecodeRequest(body)
	if err != nil {
		if errors.Is(err, protocol.ErrJSONSize) {
			reject(w, event, 413, "too_large")
		} else {
			reject(w, event, 400, "bad_request")
		}
		return
	}
	event.Model = request.Model
	if len(request.Unknown) != 0 {
		reject(w, event, 400, "unknown_field")
		return
	}
	for _, m := range request.Media {
		event.Media[m.MIME]++
		if m.FileID {
			event.FileIDs++
		}
	}
	if len(request.Media) != 0 && t.OnUnscannedMedia != config.AllowWithAudit {
		reject(w, event, 400, "unscanned_media")
		return
	}
	if t.Keys == nil {
		reject(w, event, 503, "store_unavailable")
		return
	}
	ctx := r.Context()
	scope, err := h.scope(ctx, r, request, principal, t.Keys, route.upstream.ID)
	if err != nil {
		if errors.Is(err, authn.ErrIdentity) || errors.Is(err, authz.ErrContinuation) {
			reject(w, event, 403, "forbidden")
		} else {
			reject(w, event, 503, "store_unavailable")
		}
		return
	}
	event.ScopeID = scope.ID
	request.SetPseudonym(keys.MetadataPseudonym(t.Keys.TenantScopeHMACKey(), "", scope.ID))
	// The memo lives with the principal, not the (client-chosen) session.
	var target *sentTarget
	if container, err := authn.ComputeScopeID(t.Keys.TenantScopeHMACKey(), principal.PrincipalID, ""); err == nil {
		target = &sentTarget{container: store.Scope{Tenant: principal.Tenant, ID: container}, route: route.memo}
	}
	m, err := h.mask(ctx, t, scope, target, a, request)
	if m.commit.LeaseID != "" {
		defer h.release(scope, m.commit.LeaseID)
	}
	if err != nil {
		switch {
		case errors.Is(err, errLarge), errors.Is(err, engine.ErrTooLarge):
			reject(w, event, 413, "too_large")
		case errors.Is(err, errSensitiveStructure):
			reject(w, event, 400, "policy")
		case errors.Is(err, engine.ErrUnsafe):
			reject(w, event, 500, "unsafe_render")
		case errors.Is(err, store.ErrConflict):
			reject(w, event, 503, "mapping_conflict")
		case errors.Is(err, store.ErrUnavailable), errors.Is(err, store.ErrInvalid), errors.Is(err, store.ErrCapacity):
			reject(w, event, 503, "store_unavailable")
		default:
			reject(w, event, 500, "policy")
		}
		return
	}
	event.Hits = m.hits
	event.SentReplayed, event.SentFallback = m.sentReplayed, m.sentFallback
	m.headers = control
	h.forward(w, ctx, t, scope, route, a, endpoint, principal, m, event)
}

func (h *Handler) scope(ctx context.Context, r *http.Request, req *protocol.Request,
	p authn.Principal, ring *keys.TenantKeys, route string) (store.Scope, error) {
	session := req.Session.Key()
	present := req.Session.Present
	if values := r.Header.Values("X-Rmask-Session"); len(values) != 0 {
		if len(values) != 1 {
			return store.Scope{}, authn.ErrIdentity
		}
		session, present = values[0], true
	}
	for _, hint := range []string{req.Session.UserID, req.Session.User, req.Session.SafetyIdentifier, req.Session.PromptCacheKey} {
		if _, err := authn.NormalizeIdentity(hint); err != nil {
			return store.Scope{}, err
		}
	}
	normalized, err := authn.NormalizeIdentity(session)
	if err != nil || present && normalized == "" {
		return store.Scope{}, authn.ErrIdentity
	}
	id, err := authn.ComputeScopeID(ring.TenantScopeHMACKey(), p.PrincipalID, normalized)
	if err != nil {
		return store.Scope{}, err
	}
	if len(req.Refs) != 0 {
		requested := ""
		if present {
			requested = id
		}
		ctx, cancel := context.WithTimeout(ctx, h.storeTimeout)
		defer cancel()
		return authz.ResolveContinuation(ctx, h.db, ring, p, req.Refs[0].ID, route, requested)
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

func mediaType(headers http.Header) string {
	typ, _, _ := mime.ParseMediaType(headers.Get("Content-Type"))
	return typ
}

const defaultAnthropicVersion = "2023-06-01"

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
			out.Set("Anthropic-Version", defaultAnthropicVersion)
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
