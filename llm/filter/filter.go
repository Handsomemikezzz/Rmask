// Package filter is Rmask's reusable outbound LLM filter: it decodes a client
// request for a supported protocol (Anthropic Messages, OpenAI Chat
// Completions, OpenAI Responses), masks it with stable per-scope
// placeholders, commits the mappings before anything leaves, and restores the
// upstream response block by block.
//
// The filter performs no upstream I/O and never sees upstream credentials.
// The caller authenticates the client, chooses the upstream, forwards the
// masked body with its own credentials and feeds the answer back:
//
//	txn, rej := f.Begin(ctx, filter.Request{...})
//	if rej != nil {
//		// answer rej.Status and rej.Code; nothing may be forwarded
//	}
//	defer txn.Close()
//	// POST txn.Body() with txn.Header() to the upstream under txn.Context()
//	if !txn.UpstreamStatus(res.StatusCode) {
//		// relay ReadUpstreamError(res.StatusCode, res.Header, res.Body)
//	}
//	out, rej := txn.RestoreBody(res.Header, res.Body) // or RestoreStream
//
// Fail closed: every reason the request cannot be masked and committed is a
// Rejection from Begin, and Begin returns a Txn only after the mappings are
// committed, confirmed and the re-decoded body has passed verification.
package filter

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"rmask/core/engine"
	"rmask/core/policy"
	"rmask/llm/audit"
	"rmask/llm/authz"
	"rmask/llm/identity"
	"rmask/llm/keys"
	"rmask/llm/known"
	"rmask/llm/protocol"
	"rmask/llm/store"
)

var ErrOptions = errors.New("filter: invalid options")

// Options configure a Filter.
type Options struct {
	// Store holds the scope mappings. Required.
	Store store.Store
	// Sent holds the sent-text memo; nil turns the memo off.
	Sent store.SentStore
	// Known caches per-scope known-value matchers; nil builds one over Store
	// with known.DefaultOptions.
	Known *known.Cache
	// MaxValueBytes refuses requests that would add a mapping for a longer
	// value; 0 leaves the bound to the store.
	MaxValueBytes int
	// LeaseTTL is the lease that pins a request's mappings while it is in
	// flight (default 30s, at least 3ms). StoreTimeout bounds each store call
	// (default 5s).
	LeaseTTL, StoreTimeout time.Duration
}

// Filter is safe for concurrent use; one Filter serves all tenants.
type Filter struct {
	db                     store.Store
	sent                   store.SentStore
	known                  *known.Cache
	maxValueBytes          int
	markers                chan struct{}  // bounds background restore markers
	sentWrites             chan struct{}  // bounds background memo writes
	sentWG                 sync.WaitGroup // tracks them (Wait)
	leaseTTL, storeTimeout time.Duration
}

func New(o Options) (*Filter, error) {
	if o.Store == nil {
		return nil, ErrOptions
	}
	if o.Known == nil {
		o.Known = known.New(o.Store, known.DefaultOptions())
	}
	if o.LeaseTTL <= 0 {
		o.LeaseTTL = 30 * time.Second
	}
	if o.LeaseTTL < 3*time.Millisecond {
		return nil, ErrOptions
	}
	if o.StoreTimeout <= 0 {
		o.StoreTimeout = 5 * time.Second
	}
	return &Filter{db: o.Store, sent: o.Sent, known: o.Known, maxValueBytes: o.MaxValueBytes,
		markers: make(chan struct{}, 32), sentWrites: make(chan struct{}, 64),
		leaseTTL: o.LeaseTTL, storeTimeout: o.StoreTimeout}, nil
}

// Wait blocks until the background sent-memo writes started so far finish.
func (f *Filter) Wait() { f.sentWG.Wait() }

// Limits bound one request and its response. A zero field refuses every
// request that needs it; DefaultLimits gives the gateway's defaults.
type Limits struct {
	RequestBytes  int // request body as received
	DecodedBytes  int // request body after Content-Encoding
	NodeBytes     int // one decoded text node (at most engine.MaxInput)
	OutputBytes   int // the masked request body
	ResponseBytes int // the upstream response, and the restored output
	EventBytes    int // one upstream SSE event
	ToolBytes     int // one buffered tool argument
}

func DefaultLimits() Limits {
	return Limits{RequestBytes: 32 << 20, DecodedBytes: 64 << 20, NodeBytes: engine.MaxInput, OutputBytes: 64 << 20,
		ResponseBytes: 64 << 20, EventBytes: 1 << 20, ToolBytes: 4 << 20}
}

// Settings are one tenant's masking and restore settings.
type Settings struct {
	// Keys is the tenant's key ring; nil fails every request closed.
	Keys *keys.TenantKeys
	// Policy is the compiled masking policy, enforced on every request.
	Policy *policy.Compiled
	// Restore decides, per response block, whether placeholders are restored.
	Restore *authz.Policy
	// AllowUnscannedMedia forwards media the filter cannot scan (counted in
	// the audit event); false rejects such requests.
	AllowUnscannedMedia bool
	// RemaskRestoredShortValues masks short values again once they have been
	// restored to a client (gateway-plan §5.9).
	RemaskRestoredShortValues bool
	// RetentionTTL is the tenant's mapping TTL. Response ownership bindings
	// live at least this long (and at least LeaseTTL).
	RetentionTTL time.Duration
	Limits       Limits
}

// Route identifies the upstream a request goes to.
type Route struct {
	// ID names the route. Responses continuations are bound to it: a
	// previous_response_id is honored only on the route that issued it.
	ID string
	// Memo is the upstream's identity for the sent-text memo: records match
	// only the same Memo. It must change whenever the upstream target or
	// account changes (the gateway encodes route id, normalized URL and
	// credential variable name). Empty turns the memo off for the request.
	Memo string
}

// Request is one client request entering the filter. Principal must come
// from the caller's authentication, never from the request.
type Request struct {
	Principal     identity.Principal
	Settings      Settings
	Route         Route
	Method        string
	URL           *url.URL
	Header        http.Header
	ContentLength int64 // -1 if unknown
	Body          io.Reader
	// Audit, when set, receives the request's audit fields: endpoint,
	// model, media counts, scope, hits, memo and restore counters, and the
	// decision and reason of every outcome the filter decides. Callers write
	// it out themselves (audit.Logger).
	Audit *audit.Event
}

// Rejection is a refusal with the HTTP status and stable error code to
// answer with. When the filter returns one, it has recorded it in the audit
// event, and nothing of the request may be forwarded.
type Rejection struct {
	Status int
	Code   string
}

func (r *Rejection) Error() string { return "filter: rejected: " + r.Code }

var adapters = protocol.Adapters()

// Match finds the protocol adapter and endpoint for a request line. Callers
// that route by protocol call it before Begin; an unmatched request (or one
// whose path is not in canonical form) is answered 404.
func Match(method string, u *url.URL) (protocol.Adapter, protocol.Endpoint, bool) {
	for _, a := range adapters {
		if ep, ok := a.Match(method, u.Path); ok {
			if u.RawPath != "" && u.EscapedPath() != u.Path {
				break
			}
			return a, ep, true
		}
	}
	return nil, protocol.Endpoint{}, false
}

// Txn is one request in flight, from its committed masked body to its
// restored response. It is not safe for concurrent use. Close it when the
// response is done.
type Txn struct {
	f         *Filter
	ctx       context.Context
	stop      func()
	settings  Settings
	principal identity.Principal
	route     Route
	adapter   protocol.Adapter
	endpoint  protocol.Endpoint
	scope     store.Scope
	header    http.Header
	m         maskResult
	event     *audit.Event
	accepted  bool
	source    *responseSource
	closeBody func()
	closed    bool
}

// Context is cancelled when the lease on the request's mappings is lost or
// the Txn is closed. Use it for the upstream request: mappings must stay
// pinned for as long as the upstream may echo their placeholders.
func (t *Txn) Context() context.Context { return t.ctx }

// Body is the masked request body to forward.
func (t *Txn) Body() []byte { return t.m.body }

// Header holds the client protocol controls to forward (anthropic-version
// and anthropic-beta, or OpenAI-Beta), validated. It never holds a
// credential: which credential goes upstream is the caller's decision.
func (t *Txn) Header() http.Header { return t.header }

func (t *Txn) Adapter() protocol.Adapter   { return t.adapter }
func (t *Txn) Endpoint() protocol.Endpoint { return t.endpoint }

// Close releases the request's lease and schedules its restore markers. It
// is safe to call more than once.
func (t *Txn) Close() {
	if t == nil || t.closed {
		return
	}
	t.closed = true
	if t.source != nil {
		t.source.markAsync()
	}
	if t.closeBody != nil {
		t.closeBody()
	}
	t.stop()
	if t.m.commit.LeaseID != "" {
		t.f.release(t.scope, t.m.commit.LeaseID)
	}
}

func (t *Txn) reject(status int, code string) *Rejection {
	t.event.Decision, t.event.Reason = "reject", code
	return &Rejection{Status: status, Code: code}
}
