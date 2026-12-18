package filter_test

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"rmask/core/engine"
	"rmask/core/policy"
	"rmask/llm/audit"
	"rmask/llm/authz"
	"rmask/llm/filter"
	"rmask/llm/identity"
	"rmask/llm/keys"
	"rmask/llm/protocol"
	"rmask/llm/store"
)

// The filter on its own, as a caller without the gateway uses it: Begin,
// forward (simulated), UpstreamStatus, then RestoreBody or RestoreStream.
func TestTxnWithoutGateway(t *testing.T) {
	const secret = "Synthetic-Txn-Value-9x"
	ring, err := keys.NewTenantKeys("solo", keys.Key{5}, map[uint32]keys.Key{1: {6}})
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := policy.Compile(policy.Default())
	if err != nil {
		t.Fatal(err)
	}
	restore, err := authz.Compile(authz.Config{})
	if err != nil {
		t.Fatal(err)
	}
	db := store.NewMemory(store.Options{})
	f, err := filter.New(filter.Options{Store: db, Sent: db})
	if err != nil {
		t.Fatal(err)
	}
	settings := filter.Settings{Keys: ring, Policy: compiled, Restore: restore, RetentionTTL: store.DefaultRetention().TTL,
		Limits: filter.DefaultLimits()}
	begin := func(s filter.Settings, event *audit.Event) (*filter.Txn, *filter.Rejection) {
		body := `{"model":"gpt-4o","messages":[{"role":"user","content":"password=` + secret + `"}]}`
		return f.Begin(context.Background(), filter.Request{
			Principal: identity.Principal{Tenant: "solo", PrincipalID: "local-user"}, Settings: s,
			Route:  filter.Route{ID: "chat", Memo: "chat-upstream"},
			Method: http.MethodPost, URL: &url.URL{Path: "/v1/chat/completions"}, Header: http.Header{},
			ContentLength: int64(len(body)), Body: strings.NewReader(body), Audit: event,
		})
	}
	placeholderOf := func(txn *filter.Txn) string {
		t.Helper()
		found := engine.FindPlaceholders(string(txn.Body()))
		if strings.Contains(string(txn.Body()), secret) || len(found) != 1 {
			t.Fatalf("masked body: %d placeholders, plaintext present: %v", len(found), strings.Contains(string(txn.Body()), secret))
		}
		return found[0].Canonical
	}

	t.Run("body", func(t *testing.T) {
		var event audit.Event
		txn, rej := begin(settings, &event)
		if rej != nil {
			t.Fatalf("rejected: %+v", rej)
		}
		defer txn.Close()
		placeholder := placeholderOf(txn)
		if txn.Adapter().Name() != protocol.Chat || txn.Endpoint().Path != "/v1/chat/completions" || txn.Header().Get("Authorization") != "" {
			t.Fatal("unexpected endpoint or forwarded header")
		}
		if !txn.UpstreamStatus(200) {
			t.Fatal("2xx not accepted")
		}
		out, rej := txn.RestoreBody(http.Header{"Content-Type": {"application/json"}},
			strings.NewReader(`{"choices":[{"index":0,"message":{"content":"use `+placeholder+`"}}]}`))
		if rej != nil || !bytes.Contains(out, []byte("use "+secret)) {
			t.Fatalf("not restored: %v %s", rej, out)
		}
		if event.Decision != "forward" || event.Reason != "ok" || event.Restored["PASSWORD"] != 1 {
			t.Fatalf("audit event: %+v", event)
		}
	})

	t.Run("stream", func(t *testing.T) {
		txn, rej := begin(settings, nil)
		if rej != nil {
			t.Fatalf("rejected: %+v", rej)
		}
		defer txn.Close()
		placeholder := placeholderOf(txn)
		txn.UpstreamStatus(200)
		half := len(placeholder) / 2
		upstream := `data: {"choices":[{"index":0,"delta":{"content":"use ` + placeholder[:half] + `"}}]}` + "\n\n" +
			`data: {"choices":[{"index":0,"delta":{"content":"` + placeholder[half:] + `"}}]}` + "\n\n" + "data: [DONE]\n\n"
		var client bytes.Buffer
		rej = txn.RestoreStream(http.Header{"Content-Type": {"text/event-stream"}}, strings.NewReader(upstream),
			func(frames []protocol.SSEEvent) error {
				for _, frame := range frames {
					if err := protocol.WriteSSE(&client, frame); err != nil {
						return err
					}
				}
				return nil
			})
		if rej != nil || !strings.Contains(client.String(), secret) || !strings.Contains(client.String(), "[DONE]") {
			t.Fatalf("stream not restored: %v %q", rej, client.String())
		}
	})

	t.Run("fail-closed", func(t *testing.T) {
		var event audit.Event
		broken := settings
		broken.Keys = nil
		if txn, rej := begin(broken, &event); txn != nil || rej == nil || rej.Status != 503 || rej.Code != "store_unavailable" ||
			event.Decision != "reject" {
			t.Fatalf("missing keys did not fail closed: %+v %+v", rej, event)
		}
		txn, rej := begin(settings, nil)
		if rej != nil {
			t.Fatal(rej)
		}
		defer txn.Close()
		if txn.UpstreamStatus(500) {
			t.Fatal("a non-2xx status was accepted")
		}
		if _, rej := txn.RestoreBody(http.Header{}, strings.NewReader(`{}`)); rej == nil || rej.Status != 502 {
			t.Fatal("restored a response the upstream did not accept")
		}
	})
}
