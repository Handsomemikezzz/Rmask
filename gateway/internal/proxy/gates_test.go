package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rmask/core/engine"
	"rmask/gateway/internal/config"
	"rmask/gateway/internal/redisstore"
	"rmask/llm/audit"
	"rmask/llm/filter"
	"rmask/llm/identity"
	"rmask/llm/store"
)

// chatEcho answers a Chat Completions request with the (masked) content of
// its first message, as a model that repeats its input would.
func chatEcho(t *testing.T, received func([]byte)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if received != nil {
			received(body)
		}
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &req); err != nil || len(req.Messages) == 0 {
			t.Error("upstream received an invalid Chat request")
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"choices":[{"index":0,"message":{"role":"assistant","content":%s}}]}`, quote(req.Messages[0].Content))
	}
}

func chatBody(content string) string {
	return `{"model":"gpt-4o","messages":[{"role":"user","content":` + quote(content) + `}]}`
}

func chatContent(t *testing.T, raw []byte) string {
	t.Helper()
	var res struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || len(res.Choices) != 1 {
		t.Fatalf("invalid Chat response: %s", raw)
	}
	return res.Choices[0].Message.Content
}

func TestControlHeadersForwarding(t *testing.T) {
	var mu sync.Mutex
	var last http.Header
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		last = r.Header.Clone()
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/messages" {
			_, _ = io.WriteString(w, `{"content":[]}`)
		} else {
			_, _ = io.WriteString(w, `{"choices":[]}`)
		}
	}))
	defer up.Close()
	cfg := testConfig(t, up.URL)
	h := handlerFor(t, cfg, store.NewMemory(cfg.Store), io.Discard)
	send := func(path string, headers map[string][]string) int {
		body := `{"model":"claude-sonnet-4-6","max_tokens":5,"messages":[{"role":"user","content":"hello"}]}`
		if path != "/v1/messages" {
			body = chatBody("hello")
		}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testKey)
		for k, v := range headers {
			req.Header[http.CanonicalHeaderKey(k)] = v
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	upstream := func() http.Header {
		mu.Lock()
		defer mu.Unlock()
		return last
	}

	beta := "interleaved-thinking-2025-05-14, fine-grained-tool-streaming-2025-05-14"
	if code := send("/v1/messages", map[string][]string{"anthropic-beta": {beta}, "anthropic-version": {"2023-06-01"},
		"x-api-key-extra": {"no"}}); code != 200 {
		t.Fatalf("valid Anthropic controls rejected: %d", code)
	}
	got := upstream()
	if got.Get("Anthropic-Beta") != beta || got.Get("Anthropic-Version") != "2023-06-01" || got.Get("X-Api-Key") != upstreamKey ||
		got.Get("Authorization") != "" || got.Get("X-Api-Key-Extra") != "" {
		t.Fatalf("Anthropic controls not forwarded as expected: %v", got)
	}
	if code := send("/v1/messages", nil); code != 200 || upstream().Get("Anthropic-Version") != filter.DefaultAnthropicVersion ||
		upstream().Get("Anthropic-Beta") != "" {
		t.Fatal("anthropic-version default was not applied")
	}
	if code := send("/v1/chat/completions", map[string][]string{"OpenAI-Beta": {"assistants=v2"}, "anthropic-beta": {"x"}}); code != 200 {
		t.Fatalf("valid OpenAI control rejected: %d", code)
	}
	got = upstream()
	if got.Get("OpenAI-Beta") != "assistants=v2" || got.Get("Anthropic-Beta") != "" || got.Get("Authorization") != "Bearer "+upstreamKey {
		t.Fatalf("OpenAI controls not forwarded as expected: %v", got)
	}
	before := hits.Load()
	for _, bad := range []struct {
		path    string
		headers map[string][]string
	}{
		{"/v1/messages", map[string][]string{"anthropic-beta": {"a b"}}},
		{"/v1/messages", map[string][]string{"anthropic-beta": {`"quoted"`}}},
		{"/v1/messages", map[string][]string{"anthropic-beta": {"one", "two"}}},
		{"/v1/messages", map[string][]string{"anthropic-beta": {strings.Repeat("a", 600)}}},
		{"/v1/messages", map[string][]string{"anthropic-beta": {"ok,"}}},
		{"/v1/messages", map[string][]string{"anthropic-version": {"2023-6-1"}}},
		{"/v1/messages", map[string][]string{"anthropic-version": {"2023-06-01\r\nX-Injected: 1"}}},
		{"/v1/chat/completions", map[string][]string{"OpenAI-Beta": {"v2;drop"}}},
	} {
		if code := send(bad.path, bad.headers); code != 400 {
			t.Fatalf("invalid control %v accepted with %d", bad.headers, code)
		}
	}
	if hits.Load() != before {
		t.Fatal("a request with an invalid control reached the upstream")
	}
}

// A long conversation reuses far more than MaxNew earlier values in one
// request; it must still mask, commit and restore every one of them.
func TestLongSessionReusesManyMappings(t *testing.T) {
	backends(t, func(t *testing.T, create createStore) {
		const n = 640
		var lines []string
		for i := range n {
			lines = append(lines, fmt.Sprintf("token_%03d=Zq%03dSynthLongSession9", i, i))
		}
		var leaked atomic.Bool
		var placeholders atomic.Int32
		up := httptest.NewServer(chatEcho(t, func(body []byte) {
			if bytes.Contains(body, []byte("SynthLongSession")) {
				leaked.Store(true)
			}
			placeholders.Store(int32(len(engine.FindPlaceholders(string(body)))))
		}))
		defer up.Close()
		cfg := testConfig(t, up.URL)
		h := handlerFor(t, cfg, create(t, cfg.Store), io.Discard)
		// Earlier turns introduce the values in batches below MaxNew.
		for _, part := range [][]string{lines[:n/2], lines[n/2:]} {
			text := strings.Join(part, "\n")
			r := invoke(h, routes[1].path, chatBody(text), testKey, "", "")
			if r.Code != 200 || chatContent(t, r.Body.Bytes()) != text {
				t.Fatalf("seeding turn failed: %d", r.Code)
			}
		}
		text := strings.Join(lines, "\n")
		r := invoke(h, routes[1].path, chatBody(text), testKey, "", "")
		if r.Code != 200 {
			t.Fatalf("a request reusing %d mappings failed with %d", n, r.Code)
		}
		if got := chatContent(t, r.Body.Bytes()); got != text {
			t.Fatal("the long session did not restore every value")
		}
		if leaked.Load() || placeholders.Load() < n {
			t.Fatalf("upstream saw plaintext or too few placeholders (%d)", placeholders.Load())
		}
	})
}

func TestResponsesFailedAndIncompleteCopiesKeepToolAuthorization(t *testing.T) {
	const secret = "Synthetic-Copy-Seed-9x"
	for _, terminal := range []string{"response.failed", "response.incomplete"} {
		t.Run(terminal, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				tokens := engine.FindPlaceholders(string(body))
				if len(tokens) == 0 || bytes.Contains(body, []byte(secret)) {
					t.Error("upstream did not receive a masked request")
					w.WriteHeader(500)
					return
				}
				p := tokens[0].Canonical
				denied, allowed := `{"u":"`+p+`"}`, `{"v":"`+p+`"}`
				item := func(id, name, call, args string) string {
					return `{"type":"function_call","id":"` + id + `","name":"` + name + `","call_id":"` + call + `","arguments":` + quote(args) + `}`
				}
				stream(w,
					`{"type":"response.created","response":{"id":"resp_copy"}}`,
					`{"type":"response.output_item.added","output_index":0,"item":`+item("i0", "scrape", "c0", "")+`}`,
					`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"i0","delta":`+quote(denied)+`}`,
					`{"type":"response.function_call_arguments.done","output_index":0,"item_id":"i0","arguments":`+quote(denied)+`}`,
					`{"type":"response.output_item.done","output_index":0,"item":`+item("i0", "scrape", "c0", denied)+`}`,
					`{"type":"response.output_item.added","output_index":1,"item":`+item("i1", "write", "c1", "")+`}`,
					`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"i1","delta":`+quote(allowed)+`}`,
					`{"type":"response.function_call_arguments.done","output_index":1,"item_id":"i1","arguments":`+quote(allowed)+`}`,
					`{"type":"`+terminal+`","response":{"id":"resp_copy","status":"failed","error":{"message":"`+p+`"},"output":[`+
						item("i0", "scrape", "c0", denied)+`,`+item("i1", "write", "c1", allowed)+`]}}`)
			}))
			defer up.Close()
			cfg := testConfig(t, up.URL)
			h := handlerFor(t, cfg, store.NewMemory(cfg.Store), io.Discard)
			body := `{"model":"gpt-4o","stream":true,"input":[{"role":"user","content":[{"type":"input_text","text":"password=` + secret + `"}]}]}`
			r := invoke(h, routes[2].path, body, testKey, "", "")
			if r.Code != 200 {
				t.Fatalf("status %d", r.Code)
			}
			restoredCopies := 0
			for _, frame := range strings.Split(r.Body.String(), "\n\n") {
				data, ok := strings.CutPrefix(strings.TrimSpace(frame), "data: ")
				if !ok {
					continue
				}
				var ev map[string]any
				if err := json.Unmarshal([]byte(data), &ev); err != nil {
					t.Fatalf("invalid frame %q", data)
				}
				typ, _ := ev["type"].(string)
				if typ == terminal {
					response := ev["response"].(map[string]any)
					out := response["output"].([]any)
					denied, _ := json.Marshal(out[0])
					allowed, _ := json.Marshal(out[1])
					errText, _ := json.Marshal(response["error"])
					if strings.Contains(string(denied), secret) || strings.Contains(string(errText), secret) {
						t.Fatalf("%s copy restored a denied tool or the error: %s", terminal, data)
					}
					if !strings.Contains(string(allowed), secret) {
						t.Fatalf("%s copy did not restore the allowed tool", terminal)
					}
					restoredCopies++
					continue
				}
				index, _ := ev["output_index"].(float64)
				if index == 0 && strings.Contains(data, secret) {
					t.Fatalf("denied tool restored in %s", typ)
				}
				if typ == "response.function_call_arguments.done" && index == 1 {
					if !strings.Contains(data, secret) {
						t.Fatal("allowed tool not restored")
					}
					restoredCopies++
				}
			}
			if restoredCopies != 2 {
				t.Fatalf("expected the allowed tool restored in its done event and the %s copy, got %d", terminal, restoredCopies)
			}
		})
	}
}

// Several gateway replicas (own Redis client, own matcher cache) masking the
// same value at once converge on one mapping, and every response restores.
func TestReplicasShareOneRedisScope(t *testing.T) {
	addr := startRedisServer(t)
	const text = "deploy with password=Synthetic-Replica-7x please"
	var mu sync.Mutex
	seen := make(map[string]int)
	up := httptest.NewServer(chatEcho(t, func(body []byte) {
		mu.Lock()
		defer mu.Unlock()
		for _, tok := range engine.FindPlaceholders(string(body)) {
			seen[tok.Canonical]++
		}
		if bytes.Contains(body, []byte("Synthetic-Replica")) {
			seen["LEAK"]++
		}
	}))
	defer up.Close()
	cfg := testConfig(t, up.URL)
	const replicas, rounds = 6, 4
	handlers := make([]*Handler, replicas)
	for i := range handlers {
		handlers[i] = handlerFor(t, cfg, redisstore.NewRedis(redisClient(t, addr), cfg.Store), io.Discard)
	}
	var wg sync.WaitGroup
	failures := make(chan string, replicas*rounds)
	start := make(chan struct{})
	for i := range replicas {
		for range rounds {
			wg.Add(1)
			go func(h *Handler) {
				defer wg.Done()
				<-start
				r := invoke(h, routes[1].path, chatBody(text), testKey, "", "")
				if r.Code != 200 {
					failures <- fmt.Sprintf("status %d", r.Code)
				} else if got := chatContent(t, r.Body.Bytes()); got != text {
					failures <- "not restored"
				}
			}(handlers[i])
		}
	}
	close(start)
	wg.Wait()
	close(failures)
	for f := range failures {
		t.Fatal(f)
	}
	if len(seen) != 1 || seen["LEAK"] != 0 {
		t.Fatalf("replicas did not converge on one mapping: %v", seen)
	}
}

type countingStore struct {
	store.Store
	renews atomic.Int32
}

func (c *countingStore) RenewLease(ctx context.Context, s store.Scope, id string, ttl time.Duration) error {
	c.renews.Add(1)
	return c.Store.RenewLease(ctx, s, id, ttl)
}
func (c *countingStore) ReleaseLease(ctx context.Context, s store.Scope, id string) error {
	if r, ok := c.Store.(store.LeaseReleaser); ok {
		return r.ReleaseLease(ctx, s, id)
	}
	return nil
}

// A long stream renews its lease many times; while it is open, capacity
// eviction cannot remove its mapping, and once it ends the lease is released.
func TestLongStreamLeaseSurvivesEviction(t *testing.T) {
	backends(t, func(t *testing.T, create createStore) {
		const first, second = "Synthetic-Lease-First-1x", "Synthetic-Lease-Second-2x"
		started, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if !bytes.Contains(body, []byte(`"stream":true`)) {
				r.Body = io.NopCloser(bytes.NewReader(body))
				chatEcho(t, nil)(w, r)
				return
			}
			p := engine.FindPlaceholders(string(body))[0].Canonical
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"start "}}]}`+"\n\n")
			w.(http.Flusher).Flush()
			once.Do(func() { close(started) })
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":`+quote(p)+`},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		}))
		defer up.Close()
		cfg := testConfig(t, up.URL)
		cfg.Store.Tenants["tenant-test"] = store.Retention{Capacity: 1, TTL: time.Hour, ReplayTTL: time.Hour}
		db := &countingStore{Store: create(t, cfg.Store)}
		// The lease must outlast scheduling delays when all packages run under
		// -race in parallel; renewals happen every LeaseTTL/3 (100ms).
		h, err := New(Options{Config: cfg, Store: db, Audit: audit.New(io.Discard), LeaseTTL: 300 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		streamed := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			streamed <- invoke(h, routes[1].path, `{"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"password=`+first+`"}]}`, testKey, "", "")
		}()
		<-started
		time.Sleep(450 * time.Millisecond) // several lease renewals (every 100ms)
		if r := invoke(h, routes[1].path, chatBody("password="+second), testKey, "", ""); r.Code != 503 {
			t.Fatalf("eviction of a mapping pinned by an open stream was allowed: %d", r.Code)
		}
		close(release)
		r := <-streamed
		if r.Code != 200 || !strings.Contains(r.Body.String(), first) || !strings.Contains(r.Body.String(), "[DONE]") {
			t.Fatalf("long stream did not restore its pinned mapping: %d %s", r.Code, r.Body.String())
		}
		if db.renews.Load() < 3 {
			t.Fatalf("expected several lease renewals, got %d", db.renews.Load())
		}
		if r := invoke(h, routes[1].path, chatBody("password="+second), testKey, "", ""); r.Code != 200 ||
			chatContent(t, r.Body.Bytes()) != "password="+second {
			t.Fatalf("the released lease still blocked eviction: %d", r.Code)
		}
	})
}

func TestUnscannedMediaAuditFields(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"data":"iVBORw0KGgo="`)) || !bytes.Contains(body, []byte(`"file_id":"file_fixture"`)) {
			t.Error("unscanned media was not forwarded unchanged")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"content":[]}`)
	}))
	defer up.Close()
	body := `{"model":"claude-sonnet-4-6","max_tokens":5,"messages":[{"role":"user","content":[` +
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},` +
		`{"type":"document","source":{"type":"file","file_id":"file_fixture"}},{"type":"text","text":"describe"}]}]}`
	cfg := testConfig(t, up.URL)
	var log bytes.Buffer
	h := handlerFor(t, cfg, store.NewMemory(cfg.Store), &log)
	if r := invoke(h, routes[0].path, body, testKey, "", ""); r.Code != 200 || hits.Load() != 1 {
		t.Fatalf("allow_with_audit did not forward media: %d", r.Code)
	}
	var record map[string]any
	if err := json.Unmarshal(log.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	types, _ := json.Marshal(record["media_types"])
	if record["decision"] != "forward" || record["unscanned_media_count"] != float64(2) || record["file_id_count"] != float64(1) ||
		string(types) != `{"image/png":1,"other":1}` {
		t.Fatalf("audit media fields: %s", log.String())
	}

	tenant := cfg.Tenants["tenant-test"]
	tenant.OnUnscannedMedia = config.RejectMedia
	cfg.Tenants["tenant-test"] = tenant
	log.Reset()
	if r := invoke(h, routes[0].path, body, testKey, "", ""); r.Code != 400 || hits.Load() != 1 {
		t.Fatalf("reject mode forwarded media: %d", r.Code)
	}
	if !strings.Contains(log.String(), `"reason":"unscanned_media"`) || !strings.Contains(log.String(), `"unscanned_media_count":2`) {
		t.Fatalf("reject mode audit: %s", log.String())
	}
}

// Once a mapping's restore is recorded, later turns that reuse and restore it
// must not write markers again: the scope version stays put, so steady
// traffic cannot fill the change log (async path for ordinary values, sync
// path for short values under remask_restored_short_values).
func TestSteadyRestoresKeepScopeVersion(t *testing.T) {
	backends(t, func(t *testing.T, create createStore) {
		for _, tc := range []struct {
			name, value string
			force       bool
		}{{"async", "Synthetic-Steady-9x", false}, {"sync-short", short, true}} {
			t.Run(tc.name, func(t *testing.T) {
				up := httptest.NewServer(chatEcho(t, nil))
				defer up.Close()
				cfg := testConfig(t, up.URL)
				tenant := cfg.Tenants["tenant-test"]
				tenant.RemaskRestoredShortValues = tc.force
				cfg.Tenants["tenant-test"] = tenant
				db := create(t, cfg.Store)
				h := handlerFor(t, cfg, db, io.Discard)
				id, err := identity.ComputeScopeID(tenant.Keys.TenantScopeHMACKey(), "principal-a", "")
				if err != nil {
					t.Fatal(err)
				}
				scope := store.Scope{Tenant: tenant.ID, ID: id}
				text := "password=" + tc.value
				turn := func() {
					t.Helper()
					r := invoke(h, routes[1].path, chatBody(text), testKey, "", "")
					if r.Code != 200 || chatContent(t, r.Body.Bytes()) != text {
						t.Fatalf("turn failed: %d", r.Code)
					}
				}
				// Turn one creates the mapping and records its restore (the
				// ordinary-value marker is written asynchronously).
				turn()
				var settled store.ScopeMeta
				deadline := time.Now().Add(5 * time.Second)
				for {
					meta, ok, err := db.Meta(context.Background(), scope)
					if err != nil || !ok {
						t.Fatal("scope missing after the first turn")
					}
					if meta.Version >= 2 {
						settled = meta
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("restore marker never recorded: %+v", meta)
					}
					time.Sleep(10 * time.Millisecond)
				}
				for range 5 {
					turn()
				}
				time.Sleep(100 * time.Millisecond) // let any stray async marker land
				meta, _, err := db.Meta(context.Background(), scope)
				if err != nil || meta != settled {
					t.Fatalf("steady reuse and restore changed the scope version: %+v -> %+v (%v)", settled, meta, err)
				}
			})
		}
	})
}
