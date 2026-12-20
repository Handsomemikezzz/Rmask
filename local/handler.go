package local

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net"
	"net/http"
	"strings"
	"time"

	"rmask/llm/audit"
	"rmask/llm/filter"
	"rmask/llm/httpshell"
	"rmask/llm/keys"
	"rmask/llm/protocol"
)

// errorType names the local service in its error envelope.
const errorType = "rmask_error"

// credentialHeaders are the client headers passed through to the upstream
// unchanged: an API key (Anthropic x-api-key) or a bearer token (OpenAI keys,
// Anthropic subscription OAuth). No other client header carries a
// credential upstream. They are never logged, audited, stored or echoed.
var credentialHeaders = []string{"X-Api-Key", "Authorization"}

func reject(w http.ResponseWriter, event *audit.Event, status int, code string) {
	event.Decision, event.Reason = "reject", code
	httpshell.WriteError(w, httpshell.Error{Status: status, Type: errorType, Code: code, Message: http.StatusText(status)})
}

func fail(w http.ResponseWriter, rej *filter.Rejection) {
	httpshell.WriteError(w, httpshell.Error{Status: rej.Status, Type: errorType, Code: rej.Code, Message: http.StatusText(rej.Status)})
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	writer := httpshell.NewResponseWriter(w)
	start := time.Now()
	event := &audit.Event{Tenant: tenant, KeyID: localPrincipal.KeyID, Decision: "reject", Reason: "aborted",
		Media: make(map[string]int), Restored: make(map[string]int), NotFound: make(map[string]int)}
	s.mu.Lock()
	draining := s.draining
	if !draining {
		s.inflight.Add(1)
	}
	s.mu.Unlock()
	if draining {
		reject(writer, event, 503, "store_unavailable")
		return
	}
	defer s.inflight.Done()
	defer func() {
		if recover() != nil {
			event.Decision, event.Reason = "abort", "aborted"
			if !writer.Written() {
				httpshell.WriteError(writer, httpshell.Error{Status: 500, Type: errorType, Code: "internal_error",
					Message: "Internal Server Error"})
			}
		}
		event.Latency = time.Since(start)
		s.stats.record(event)
		if s.onEvent != nil {
			ev := cloneAuditEvent(event)
			func() {
				defer func() { _ = recover() }()
				s.onEvent(ev)
			}()
		}
		if s.audit != nil {
			func() {
				defer func() { _ = recover() }()
				_ = s.audit.Write(*event)
			}()
		}
	}()
	s.handle(writer, r, event)
}

// allowedHost accepts a Host header that names this machine: "localhost" or
// a loopback IP, or any IP literal when non-loopback listening is allowed.
// A DNS name pointing here (DNS rebinding from a web page) is refused.
func (s *Service) allowedHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	if loopbackName(host) {
		return true
	}
	return s.anyIP && net.ParseIP(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")) != nil
}

func (s *Service) handle(w *httpshell.ResponseWriter, r *http.Request, event *audit.Event) {
	// Browsers send Origin with every cross-site POST; LLM clients do not.
	if _, browser := r.Header["Origin"]; browser || !s.allowedHost(r.Host) {
		reject(w, event, 403, "forbidden")
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		reject(w, event, 429, "rate_limited")
		return
	}
	// Only the protocol endpoints are served; nothing else is passed
	// through, masked or not.
	a, endpoint, ok := filter.Match(r.Method, r.URL)
	if !ok {
		reject(w, event, 404, "not_found")
		return
	}
	event.Endpoint = endpoint.Path
	rt := s.routes["openai"]
	if a.Name() == protocol.Anthropic {
		rt = s.routes["anthropic"]
	}
	// The Anthropic SDKs' beta client (Claude Code) adds ?beta=true. That
	// fixed query is passed through; any other query is the filter's 400.
	u, query := r.URL, ""
	if a.Name() == protocol.Anthropic && r.URL.RawQuery == betaQuery {
		plain := *r.URL
		plain.RawQuery = ""
		u, query = &plain, betaQuery
	}
	txn, rej := s.filter.Begin(r.Context(), filter.Request{
		Principal: localPrincipal, Settings: s.settings, Route: filter.Route{ID: rt.id, Memo: s.memoIdentity(rt, r.Header)},
		Method: r.Method, URL: u, Header: r.Header, ContentLength: r.ContentLength, Body: r.Body, Audit: event,
	})
	if rej != nil {
		fail(w, rej)
		return
	}
	defer txn.Close()
	s.forward(w, r.Header, query, txn, rt, event)
}

const betaQuery = "beta=true"

// memoIdentity names the upstream account for the sent-text memo: the
// route, its normalized target, and a keyed digest of the client's
// credential headers. Two credentials never share memo records, and the
// credential itself is never stored.
func (s *Service) memoIdentity(rt *route, header http.Header) string {
	mac := hmac.New(sha256.New, s.credentials[:])
	for _, name := range credentialHeaders {
		values := header.Values(name)
		_, _ = mac.Write(keys.EncodeLengthPrefixed(name, strings.Join(values, "\n")))
		_, _ = mac.Write([]byte{byte(len(values))})
	}
	return string(keys.EncodeLengthPrefixed(rt.id, rt.target, hex.EncodeToString(mac.Sum(nil))))
}

// forward sends the committed, masked body to the upstream with the
// client's credential headers and passes the answer back through the filter.
func (s *Service) forward(w *httpshell.ResponseWriter, client http.Header, query string, txn *filter.Txn, rt *route, event *audit.Event) {
	ctx := txn.Context()
	u := *rt.url
	u.Path = strings.TrimRight(u.Path, "/") + txn.Endpoint().Path
	u.RawPath = ""
	u.RawQuery = query
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(txn.Body()))
	if err != nil {
		reject(w, event, 502, "upstream_error")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Accept-Encoding", "identity")
	for name, values := range txn.Header() {
		req.Header[name] = append([]string(nil), values...)
	}
	for _, name := range credentialHeaders {
		if values, ok := client[name]; ok {
			req.Header[name] = append([]string(nil), values...)
		}
	}
	res, err := s.client.Do(req)
	if err != nil {
		status, code := 502, "upstream_error"
		if ctx.Err() != nil {
			status, code = 503, "store_unavailable"
		}
		reject(w, event, status, code)
		return
	}
	defer res.Body.Close()
	if !txn.UpstreamStatus(res.StatusCode) {
		event.Decision, event.Reason = "forward", "upstream_error"
		e := filter.ReadUpstreamError(res.StatusCode, res.Header, res.Body)
		httpshell.WriteError(w, httpshell.Error{Status: e.Status, Type: e.Type, Code: e.Code, Message: e.Message})
		return
	}
	if filter.IsEventStream(res.Header) {
		if rej := txn.RestoreStream(res.Header, res.Body, httpshell.FrameWriter(w, res.StatusCode)); rej != nil {
			fail(w, rej)
		}
		return
	}
	out, rej := txn.RestoreBody(res.Header, res.Body)
	if rej != nil {
		fail(w, rej)
		return
	}
	httpshell.WriteBody(w, res.StatusCode, out)
}

func cloneAuditEvent(e *audit.Event) audit.Event {
	out := *e
	out.Hits = maps.Clone(e.Hits)
	out.Restored = maps.Clone(e.Restored)
	out.NotFound = maps.Clone(e.NotFound)
	out.Media = maps.Clone(e.Media)
	return out
}
