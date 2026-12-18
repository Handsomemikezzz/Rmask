package proxy

import (
	"bytes"
	"net"
	"net/http"
	"net/url"
	"strings"

	"rmask/gateway/internal/config"
	"rmask/llm/audit"
	"rmask/llm/filter"
	"rmask/llm/httpshell"
	"rmask/llm/keys"
	"rmask/llm/protocol"
)

// forward sends the committed, masked body to the tenant's upstream with the
// tenant-held credential and passes the answer back through the filter.
func (h *Handler) forward(w *responseWriter, txn *filter.Txn, route tenantRoute, event *audit.Event) {
	ctx := txn.Context()
	u := *route.url
	// The configured URL is a trusted base, e.g. https://api.openai.com.
	u.Path = strings.TrimRight(u.Path, "/") + txn.Endpoint().Path
	u.RawPath = ""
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
	if txn.Adapter().Name() == protocol.Anthropic {
		req.Header.Set("X-Api-Key", route.upstream.Credential())
		if req.Header.Get("Anthropic-Version") == "" {
			req.Header.Set("Anthropic-Version", filter.DefaultAnthropicVersion)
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
	if !txn.UpstreamStatus(res.StatusCode) {
		event.Decision, event.Reason = "forward", "upstream_error"
		e := filter.ReadUpstreamError(res.StatusCode, res.Header, res.Body)
		emitError(w, publicError{Status: e.Status, Type: e.Type, Code: e.Code, Message: e.Message})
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

// routeIdentity names an upstream for the memo: its route id, its target
// (scheme, host, port and path as forward builds them) and the name of the
// credential variable (the account), never the credential itself.
func routeIdentity(u *url.URL, up config.Upstream) string {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = "80"
		if scheme == "https" {
			port = "443"
		}
	}
	target := scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port) + strings.TrimRight(u.EscapedPath(), "/")
	return string(keys.EncodeLengthPrefixed(up.ID, target, up.CredentialEnv))
}
