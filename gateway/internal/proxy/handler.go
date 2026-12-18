// Package proxy is the enterprise gateway shell around rmask/llm/filter:
// virtual-key authentication, tenant lookup, per-tenant concurrency, routing
// to the tenant's upstream, forwarding with the tenant-held credential, the
// gateway's error envelope and the audit log. Masking, commit and restore
// are the filter's.
package proxy

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/config"
	"rmask/llm/audit"
	"rmask/llm/filter"
	"rmask/llm/httpshell"
	"rmask/llm/known"
	"rmask/llm/store"
)

var ErrOptions = errors.New("proxy: invalid dependencies")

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
	config *config.Config
	filter *filter.Filter
	auth   *authn.Authenticator
	audit  *audit.Logger
	client *http.Client
	slots  map[string]chan struct{}
	routes map[string]map[string]tenantRoute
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
	if o.Config.Store.Sent.Disabled {
		o.Sent = nil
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
	f, err := filter.New(filter.Options{Store: o.Store, Sent: o.Sent, Known: o.Known, MaxValueBytes: o.Config.Store.MaxValueBytes,
		LeaseTTL: o.LeaseTTL, StoreTimeout: o.StoreTimeout})
	if err != nil {
		return nil, ErrOptions
	}
	h := &Handler{config: o.Config, filter: f, auth: o.Authenticator, audit: o.Audit, client: &client,
		slots: make(map[string]chan struct{}), routes: make(map[string]map[string]tenantRoute)}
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

// The error envelope and response writer are shared with other shells
// (llm/httpshell); the bytes on the wire are unchanged.
type (
	errorEnvelope  = httpshell.Envelope
	publicError    = httpshell.Error
	responseWriter = httpshell.ResponseWriter
)

func emitError(w http.ResponseWriter, err publicError) { httpshell.WriteError(w, err) }

func reject(w http.ResponseWriter, event *audit.Event, status int, code string) {
	event.Decision, event.Reason = "reject", code
	emitError(w, publicError{Status: status, Type: "gateway_error", Code: code, Message: http.StatusText(status)})
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	writer := httpshell.NewResponseWriter(w)
	start := time.Now()
	event := &audit.Event{Decision: "reject", Reason: "aborted", Media: make(map[string]int),
		Restored: make(map[string]int), NotFound: make(map[string]int)}
	defer func() {
		if recover() != nil {
			event.Decision, event.Reason = "abort", "aborted"
			if !writer.Written() {
				emitError(writer, publicError{Status: 500, Type: "gateway_error", Code: "internal_error", Message: "Internal Server Error"})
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

// fail answers with a rejection the filter decided (and recorded).
func fail(w http.ResponseWriter, rej *filter.Rejection) {
	emitError(w, publicError{Status: rej.Status, Type: "gateway_error", Code: rej.Code, Message: http.StatusText(rej.Status)})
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
	a, endpoint, ok := filter.Match(r.Method, r.URL)
	if !ok {
		reject(w, event, 404, "not_found")
		return
	}
	event.Endpoint = endpoint.Path
	route, ok := h.routes[t.ID][a.Name()]
	if !ok {
		reject(w, event, 403, "forbidden")
		return
	}
	txn, rej := h.filter.Begin(r.Context(), filter.Request{
		Principal: principal, Settings: settings(t), Route: filter.Route{ID: route.upstream.ID, Memo: route.memo},
		Method: r.Method, URL: r.URL, Header: r.Header, ContentLength: r.ContentLength, Body: r.Body, Audit: event,
	})
	if rej != nil {
		fail(w, rej)
		return
	}
	defer txn.Close()
	h.forward(w, txn, route, event)
}

// settings are the filter's view of a tenant's configuration.
func settings(t config.Tenant) filter.Settings {
	return filter.Settings{Keys: t.Keys, Policy: t.Policy, Restore: t.Restore,
		AllowUnscannedMedia:       t.OnUnscannedMedia == config.AllowWithAudit,
		RemaskRestoredShortValues: t.RemaskRestoredShortValues, RetentionTTL: t.Retention.TTL,
		Limits: filter.Limits{RequestBytes: t.Limits.RequestBytes, DecodedBytes: t.Limits.DecodedBytes,
			NodeBytes: t.Limits.NodeBytes, OutputBytes: t.Limits.OutputBytes, ResponseBytes: t.Limits.ResponseBytes,
			EventBytes: t.Limits.EventBytes, ToolBytes: t.Limits.ToolBytes}}
}
