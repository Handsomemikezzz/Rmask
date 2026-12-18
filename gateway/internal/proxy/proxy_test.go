package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"rmask/core/engine"
	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/config"
	"rmask/gateway/internal/redisstore"
	"rmask/llm/audit"
	"rmask/llm/identity"
	"rmask/llm/keys"
	"rmask/llm/protocol"
	"rmask/llm/store"
)

const (
	testKey     = "virtual-primary-fixture"
	otherKey    = "virtual-secondary-fixture"
	upstreamKey = "managed-upstream-fixture"
	keyEnv      = "RMASK_PROXY_TEST_KEK"
	upstreamEnv = "RMASK_PROXY_TEST_CREDENTIAL"
	logical     = "example\"\\\n雪A42"
	short       = "aB7xQ2"
	tiny        = "root"
)

var routes = []struct{ name, path string }{
	{protocol.Anthropic, "/v1/messages"},
	{protocol.Chat, "/v1/chat/completions"},
	{protocol.Responses, "/v1/responses"},
}

func quote(value string) string {
	b, _ := json.Marshal(value)
	return string(b)
}

func testConfig(t *testing.T, upstream string) *config.Config {
	t.Helper()
	env := []byte("32bytes-of-synthetic-test-kek!!!")
	if len(env) != 32 {
		t.Fatal("invalid fixture")
	}
	t.Setenv(keyEnv, string(env))
	t.Setenv(upstreamEnv, upstreamKey)
	provider, err := keys.NewLocalKeyProvider(env)
	if err != nil {
		t.Fatal(err)
	}
	wrap := func(aad []byte) string {
		out, err := provider.Wrap(context.Background(), env, aad)
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(out)
	}
	hash := func(key string) string { sum := authn.HashKey(key); return hex.EncodeToString(sum[:]) }
	spec := fmt.Sprintf(`kek: { env: %s }
storage: { backend: memory }
tenants:
  - id: tenant-test
    keys:
      wrapped_hmac_root: %s
      wrapped_deks: {"1": %s}
    upstreams:
      - { id: anthropic, url: %s, protocol: anthropic-messages, credential_env: %s }
      - { id: chat, url: %s, protocol: openai-chat, credential_env: %s }
      - { id: responses, url: %s, protocol: openai-responses, credential_env: %s }
    virtual_keys:
      - { key_id: first, hash: %s, principal_id: principal-a }
      - { key_id: second, hash: %s, principal_id: principal-b }
    restore:
      rules:
        - match: { tool: scrape }
          where: tool_args
          action: masked
`, keyEnv, wrap(keys.RootAAD("tenant-test")), wrap(keys.DEKAAD("tenant-test", 1)),
		upstream, upstreamEnv, upstream, upstreamEnv, upstream, upstreamEnv, hash(testKey), hash(otherKey))
	cfg, err := config.Load(context.Background(), strings.NewReader(spec))
	if err != nil {
		t.Fatalf("load gateway fixture: %v", err)
	}
	return cfg
}

type createStore func(*testing.T, store.Options) store.Store

func newRedis(t *testing.T, o store.Options) store.Store {
	t.Helper()
	return redisstore.NewRedis(redisClient(t, startRedisServer(t)), o)
}

// redisClient connects to a test server and checks it passes the gateway's
// deployment preflight (7.4+, noeviction, appendonly).
func redisClient(t *testing.T, addr string) *redis.Client {
	t.Helper()
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: addr, DialTimeout: 100 * time.Millisecond, MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	for client.Ping(ctx).Err() != nil {
		if ctx.Err() != nil {
			t.Fatal("Redis startup timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := redisstore.ValidateRedis(ctx, client); err != nil {
		t.Fatalf("test Redis fails the deployment preflight: %v", err)
	}
	return client
}

// startRedisServer starts a private redis-server and returns its socket.
func startRedisServer(t *testing.T, extra ...string) string {
	t.Helper()
	bin, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server is required for this integration test")
	}
	dir, err := os.MkdirTemp("", "rmask-redis-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	addr := filepath.Join(dir, "r")
	// macOS temp paths can exceed the Unix socket limit under go test.
	if len(addr) >= 100 {
		_ = os.RemoveAll(dir)
		dir, err = os.MkdirTemp("/tmp", "rmask-redis-")
		if err != nil {
			t.Fatal(err)
		}
		addr = filepath.Join(dir, "r")
	}
	args := append([]string{"--port", "0", "--dir", dir, "--save", "", "--appendonly", "yes", "--maxmemory-policy", "noeviction",
		"--unixsocket", addr, "--unixsocketperm", "700"}, extra...)
	cmd := exec.Command(bin, args...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-wait:
			if err != nil {
				t.Errorf("redis exit: %v", err)
			}
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-wait
			t.Error("Redis shutdown timed out")
		}
	})
	for range 300 {
		if _, err := os.Stat(addr); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return addr
}

func backends(t *testing.T, test func(*testing.T, createStore)) {
	t.Helper()
	t.Run("Memory", func(t *testing.T) {
		test(t, func(_ *testing.T, o store.Options) store.Store { return store.NewMemory(o) })
	})
	t.Run("Redis", func(t *testing.T) { test(t, newRedis) })
}

func handlerFor(t *testing.T, cfg *config.Config, db store.Store, log io.Writer) *Handler {
	t.Helper()
	h, err := New(Options{Config: cfg, Store: db, Audit: audit.New(log)})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func invoke(h http.Handler, path, body, key, session, encoding string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Cookie", "private-client-cookie")
	if session != "" {
		req.Header.Set("X-Rmask-Session", session)
	}
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func stream(w http.ResponseWriter, frames ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, frame := range frames {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
	}
}

func adapterFor(name string) protocol.Adapter {
	for _, a := range protocol.Adapters() {
		if a.Name() == name {
			return a
		}
	}
	return nil
}

func requestFixture(name string, streaming bool) string {
	inner := `{"password":"example\u0022\\\n\u96eaA42","password":"example\"\\\n雪A42","db_password":"` + short + `"}`
	plain := quote(logical + " " + short)
	s := fmt.Sprintf(`,"stream":%t}`, streaming)
	switch name {
	case protocol.Anthropic:
		return `{"model":"claude-sonnet-4-6","max_tokens":40,"system":` + plain + `,"metadata":{"user_id":"private@example.test"},"messages":[{"role":"assistant","content":[{"type":"text","text":` + plain + `},{"type":"tool_use","id":"t1","name":"write","input":` + inner + `},{"type":"thinking","thinking":"opaque","signature":"abc\\u0041"}]}]` + s
	case protocol.Chat:
		return `{"model":"gpt-4o","user":"private@example.test","messages":[{"role":"system","content":` + plain + `},{"role":"assistant","content":` + plain + `,"tool_calls":[{"type":"function","id":"t1","function":{"name":"write","arguments":` + quote(inner) + `}}]}]` + s
	default:
		return `{"model":"gpt-4o","prompt_cache_key":"private@example.test","instructions":` + plain + `,"input":[{"role":"user","content":[{"type":"input_text","text":` + plain + `}]},{"type":"function_call","call_id":"t1","name":"write","arguments":` + quote(inner) + `},{"type":"reasoning","id":"rs1","encrypted_content":"opaque\\u0041","summary":[]}]` + s
	}
}

func TestRoundTripThreeProtocols(t *testing.T) {
	backends(t, func(t *testing.T, create createStore) {
		for _, route := range routes {
			for _, streaming := range []bool{false, true} {
				label := fmt.Sprintf("%s/stream=%v", route.name, streaming)
				t.Run(label, func(t *testing.T) {
					var hits atomic.Int32
					up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						hits.Add(1)
						secret := r.Header.Get("Authorization")
						if route.name == protocol.Anthropic {
							secret = r.Header.Get("X-Api-Key")
						} else {
							secret = strings.TrimPrefix(secret, "Bearer ")
						}
						if secret != upstreamKey || r.Header.Get("Cookie") != "" || r.Header.Get("X-Rmask-Session") != "" ||
							r.Header.Get("Accept-Encoding") != "identity" || r.URL.Path != route.path {
							t.Error("upstream headers or route were incorrect")
						}
						body, _ := io.ReadAll(r.Body)
						if bytes.Contains(body, []byte(short)) || bytes.Contains(body, []byte("private@example.test")) ||
							bytes.Contains(body, []byte(testKey)) || bytes.Contains(body, []byte("example")) {
							t.Error("upstream received a plaintext value")
						}
						d, err := adapterFor(route.name).DecodeRequest(body)
						if err != nil || len(d.Unknown) != 0 || len(d.Session.Key()) != 64 {
							t.Error("invalid masked request or pseudonym")
							w.WriteHeader(502)
							return
						}
						var key, small string
						hitsByValue := make(map[string]int)
						for _, node := range d.Nodes {
							for _, token := range engine.FindPlaceholders(node.Value) {
								hitsByValue[token.Canonical]++
							}
							switch node.KeyName {
							case "password":
								if key != "" && key != node.Value {
									t.Error("duplicate values received different tokens")
								}
								key = node.Value
							case "db_password":
								small = node.Value
							}
						}
						if key == "" || small == "" || key == small || hitsByValue[key] != 4 || hitsByValue[small] != 3 {
							t.Errorf("expected shared tokens at all source locations, got %d and %d", hitsByValue[key], hitsByValue[small])
						}
						args := `{"x":` + quote(key) + `}`
						combined := key + " " + small
						if !streaming {
							writeResponse(w, route.name, combined, args)
							return
						}
						writeStream(w, route.name, combined, args)
					}))
					defer up.Close()
					cfg := testConfig(t, up.URL)
					var log bytes.Buffer
					h := handlerFor(t, cfg, create(t, cfg.Store), &log)
					r := invoke(h, route.path, requestFixture(route.name, streaming), testKey, "", "")
					if r.Code != 200 || hits.Load() != 1 {
						t.Fatalf("status %d, upstream called %d times", r.Code, hits.Load())
					}
					if !bytes.Contains(r.Body.Bytes(), []byte(quote(logical+" "+short))) ||
						!bytes.Contains(r.Body.Bytes(), []byte(quote(quote(logical))[1:len(quote(quote(logical)))-1])) && route.name != protocol.Anthropic {
						t.Fatal("round trip lost restored text or tool arguments")
					}
					assertPrivate(t, log.String())
				})
			}
		}
	})
}

func writeResponse(w http.ResponseWriter, name, combined, args string) {
	w.Header().Set("Content-Type", "application/json")
	switch name {
	case protocol.Anthropic:
		_, _ = fmt.Fprintf(w, `{"content":[{"type":"text","text":%s},{"type":"tool_use","id":"t1","name":"write","input":%s},{"type":"thinking","thinking":"hold","signature":"opaque\\u0041"}]}`, quote(combined), args)
	case protocol.Chat:
		_, _ = fmt.Fprintf(w, `{"choices":[{"index":0,"message":{"content":%s,"tool_calls":[{"type":"function","id":"t1","function":{"name":"write","arguments":%s}}]}}]}`, quote(combined), quote(args))
	default:
		_, _ = fmt.Fprintf(w, `{"id":"resp_1","output":[{"type":"message","id":"text1","content":[{"type":"output_text","text":%s}]},{"type":"function_call","id":"item1","name":"write","call_id":"t1","arguments":%s}]}`, quote(combined), quote(args))
	}
}

func writeStream(w http.ResponseWriter, name, combined, args string) {
	switch name {
	case protocol.Anthropic:
		stream(w, `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":`+quote(combined)+`}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"write","id":"t1","input":{}}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":`+quote(args)+`}}`,
			`{"type":"content_block_stop","index":1}`, `{"type":"message_stop"}`)
	case protocol.Chat:
		stream(w, `{"choices":[{"index":0,"delta":{"content":`+quote(combined)+`}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","function":{"name":"write","arguments":`+quote(args)+`}}]}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]")
	default:
		stream(w, `{"type":"response.created","response":{"id":"resp_1"}}`,
			`{"type":"response.output_text.delta","output_index":0,"item_id":"text1","content_index":0,"delta":`+quote(combined)+`}`,
			`{"type":"response.output_text.done","output_index":0,"item_id":"text1","content_index":0,"text":`+quote(combined)+`}`,
			`{"type":"response.output_item.added","output_index":1,"item":{"id":"item1","type":"function_call","name":"write","call_id":"t1","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"item1","delta":`+quote(args)+`}`,
			`{"type":"response.function_call_arguments.done","output_index":1,"item_id":"item1","arguments":`+quote(args)+`}`,
			`{"type":"response.completed","response":{"id":"resp_1","output":[]}}`)
	}
}

func assertPrivate(t *testing.T, values ...string) {
	t.Helper()
	for _, value := range values {
		escaped := quote(logical)
		for _, secret := range []string{testKey, otherKey, upstreamKey, logical, escaped[1 : len(escaped)-1],
			"private@example.test", short, os.Getenv(keyEnv)} {
			if secret != "" && strings.Contains(value, secret) {
				t.Fatal("seed value found in audit, log, or error response")
			}
		}
	}
}

func TestShortValueMultiTurn(t *testing.T) {
	backends(t, func(t *testing.T, create createStore) {
		for _, scenario := range []string{"off", "on", "mark_failure"} {
			t.Run(scenario, func(t *testing.T) {
				var hits atomic.Int32
				var first string
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					n := hits.Add(1)
					data, _ := io.ReadAll(r.Body)
					matches := engine.FindPlaceholders(string(data))
					if n == 1 {
						if len(matches) != 1 {
							t.Error("initial short password was not masked")
							return
						}
						first = matches[0].Canonical
						writeResponse(w, protocol.Chat, first, `{}`)
						return
					}
					wantMasked := scenario == "on"
					if wantMasked && (len(matches) != 1 || matches[0].Canonical != first) ||
						!wantMasked && !bytes.Contains(data, []byte(tiny)) || !bytes.Contains(data, []byte("rootfs")) {
						t.Error("multi-turn remasking failed")
					}
					_, _ = io.WriteString(w, `{"choices":[]}`)
				}))
				defer up.Close()
				cfg := testConfig(t, up.URL)
				tenant := cfg.Tenants["tenant-test"]
				tenant.RemaskRestoredShortValues = scenario != "off"
				cfg.Tenants[tenant.ID] = tenant
				db := create(t, cfg.Store)
				if scenario == "mark_failure" {
					db = &faultStore{Store: db, mark: true}
				}
				var log bytes.Buffer
				h := handlerFor(t, cfg, db, &log)
				start := `{"messages":[{"role":"assistant","tool_calls":[{"type":"function","function":{"name":"write","arguments":` +
					quote(`{"password":"root"}`) + `}}]}]}`
				one := invoke(h, routes[1].path, start, testKey, "session", "")
				if one.Code != 200 || scenario == "mark_failure" && strings.Contains(one.Body.String(), tiny) ||
					scenario != "mark_failure" && !strings.Contains(one.Body.String(), tiny) {
					t.Fatalf("unexpected short-value response status %d", one.Code)
				}
				two := invoke(h, routes[1].path, `{"messages":[{"role":"user","content":"root rootfs"}]}`, testKey, "session", "")
				if two.Code != 200 || hits.Load() != 2 {
					t.Fatalf("second round status %d, hits %d", two.Code, hits.Load())
				}
				assertPrivate(t, log.String())
			})
		}
	})
}

type faultStore struct {
	store.Store
	meta, check, reply, owner, mark, renew, panic bool
}

func (f *faultStore) Meta(ctx context.Context, s store.Scope) (store.ScopeMeta, bool, error) {
	if f.panic {
		panic(upstreamKey)
	}
	if f.meta {
		return store.ScopeMeta{}, false, store.ErrUnavailable
	}
	return f.Store.Meta(ctx, s)
}
func (f *faultStore) Commit(ctx context.Context, s store.Scope, r store.CommitRequest) (store.CommitResult, error) {
	out, err := f.Store.Commit(ctx, s, r)
	if err == nil && f.reply {
		return store.CommitResult{}, store.ErrUnavailable
	}
	return out, err
}
func (f *faultStore) CheckCommit(ctx context.Context, s store.Scope, k []byte) (store.CommitResult, bool, error) {
	if f.check {
		return store.CommitResult{}, false, store.ErrUnavailable
	}
	return f.Store.CheckCommit(ctx, s, k)
}
func (f *faultStore) MarkRestored(ctx context.Context, s store.Scope, ids []string) error {
	if f.mark {
		return store.ErrUnavailable
	}
	return f.Store.MarkRestored(ctx, s, ids)
}
func (f *faultStore) PutResponseOwner(ctx context.Context, t, i string, o store.Owner, ttl time.Duration) error {
	if f.owner {
		return store.ErrUnavailable
	}
	return f.Store.PutResponseOwner(ctx, t, i, o, ttl)
}
func (f *faultStore) RenewLease(ctx context.Context, s store.Scope, id string, ttl time.Duration) error {
	if f.renew {
		return store.ErrMissing
	}
	return f.Store.RenewLease(ctx, s, id, ttl)
}
func (f *faultStore) ReleaseLease(ctx context.Context, s store.Scope, id string) error {
	if releaser, ok := f.Store.(store.LeaseReleaser); ok {
		return releaser.ReleaseLease(ctx, s, id)
	}
	return nil
}

func TestContinuationIsolationAndOwnerFailure(t *testing.T) {
	backends(t, func(t *testing.T, create createStore) {
		var hits atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch hits.Add(1) {
			case 1:
				_, _ = io.WriteString(w, `{"id":"resp_parent","output":[]}`)
			case 2:
				_, _ = io.WriteString(w, `{"id":"resp_child","output":[]}`)
			default:
				stream(w, `{"type":"response.created","response":{"id":"resp_unregistered"}}`)
			}
		}))
		defer up.Close()
		cfg := testConfig(t, up.URL)
		var log bytes.Buffer
		db := create(t, cfg.Store)
		h := handlerFor(t, cfg, db, &log)
		path := routes[2].path
		start := invoke(h, path, `{"input":"hello"}`, testKey, "original", "")
		if start.Code != 200 || hits.Load() != 1 {
			t.Fatal("initial ownership registration failed")
		}
		for _, c := range []struct {
			raw, key, session string
			status            int
		}{
			{`{"input":"hi","previous_response_id":"resp_parent"}`, otherKey, "original", 403},
			{`{"input":"hi","previous_response_id":"resp_parent"}`, testKey, "different", 403},
			{`{"input":"hi","previous_response_id":"resp_unknown"}`, testKey, "", 403},
			{`{"input":"hi","conversation":"conv"}`, testKey, "", 400},
			{`{"input":[{"type":"item_reference","id":"item"}]}`, testKey, "", 400},
		} {
			r := invoke(h, path, c.raw, c.key, c.session, "")
			if r.Code != c.status || hits.Load() != 1 {
				t.Fatalf("ineligible continuation got %d; %d upstream calls", r.Code, hits.Load())
			}
			assertPrivate(t, r.Body.String())
		}
		child := invoke(h, path, `{"input":"hi","previous_response_id":"resp_parent"}`, testKey, "", "")
		if child.Code != 200 || hits.Load() != 2 {
			t.Fatal("continuation did not inherit the scope")
		}
		ownerFault := handlerFor(t, cfg, &faultStore{Store: db, owner: true}, &log)
		bad := invoke(ownerFault, path, `{"input":"hello","stream":true}`, testKey, "original", "")
		if bad.Code != 503 || strings.Contains(bad.Body.String(), "resp_unregistered") {
			t.Fatal("unregistered response id was exposed")
		}
		assertPrivate(t, log.String(), bad.Body.String())
	})
}

func TestFailClosedMediaAndUpstreamErrors(t *testing.T) {
	backends(t, func(t *testing.T, create createStore) {
		var hits atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			switch hits.Add(1) {
			case 1:
				if !strings.Contains(string(data), "data:image/png;base64,eA==") {
					t.Error("audited media changed")
				}
				_, _ = io.WriteString(w, `{"choices":[]}`)
			case 2:
				w.WriteHeader(400)
				_, _ = fmt.Fprintf(w, `{"error":{"type":"invalid_request_error","code":"model_not_found","message":%s},"other":%s}`,
					quote("invalid request "+upstreamKey+" "+testKey+" "+logical+" "+short), quote(otherKey))
			default:
				w.Header().Set("Content-Encoding", "gzip")
				zip := gzip.NewWriter(w)
				_, _ = io.WriteString(zip, `{"choices":[]}`)
				_ = zip.Close()
			}
		}))
		defer up.Close()
		cfg := testConfig(t, up.URL)
		db := create(t, cfg.Store)
		var log bytes.Buffer
		h := handlerFor(t, cfg, db, &log)
		path := routes[1].path
		media := `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,eA=="}}]}]}`
		if r := invoke(h, path, media, testKey, "", ""); r.Code != 200 || hits.Load() != 1 ||
			!strings.Contains(log.String(), `"unscanned_media_count":1,"media_types":{"image/png":1}`) {
			t.Fatal("allow_with_audit did not forward and count media")
		}
		tenant := cfg.Tenants["tenant-test"]
		tenant.OnUnscannedMedia = config.RejectMedia
		tenant.Limits.NodeBytes = 128
		tenant.Limits.RequestBytes = 1024
		tenant.Limits.DecodedBytes = 2048
		cfg.Tenants[tenant.ID] = tenant
		for _, c := range []struct {
			body, encoding string
			want           int
		}{
			{media, "", 400},
			{`{"messages":[{"role":"user","content":[{"type":"unknown"}]}]}`, "", 400},
			{`{"messages":[{"role":"user","content":"\ud800"}]}`, "", 400},
			{`{"messages":[{"role":"user","content":"hello"}]}`, "br", 400},
			{strings.Repeat("a", 1025), "", 413},
			{`{"messages":[{"role":"user","content":` + quote(strings.Repeat("a", 129)) + `}]}`, "", 413},
			{`{"metadata":{"password":"` + short + `","` + short + `":"ok"},"messages":[]}`, "", 400},
			{`{"messages":[{"role":"assistant","tool_calls":[{"type":"function","function":{"name":"write","arguments":"{\"password\":12345678}"}}]}]}`, "", 400},
		} {
			r := invoke(h, path, c.body, testKey, "", c.encoding)
			if r.Code != c.want || hits.Load() != 1 {
				t.Fatalf("rejected fixture got %d (want %d); upstream called %d", r.Code, c.want, hits.Load())
			}
			assertPrivate(t, r.Body.String())
		}
		var squeezed bytes.Buffer
		z := gzip.NewWriter(&squeezed)
		_, _ = z.Write([]byte(strings.Repeat("a", 2050)))
		_ = z.Close()
		if r := invoke(h, path, squeezed.String(), testKey, "", "gzip"); r.Code != 413 || hits.Load() != 1 {
			t.Fatal("gzip expansion exceeded the limit without rejection")
		}
		// The lost-acknowledgement fault needs a request that commits; a
		// request without mappings writes nothing to the store.
		secretBody := `{"messages":[{"role":"user","content":"DB_PASSWORD=Synthetic-Fault-9x"}]}`
		for _, f := range []*faultStore{{Store: db, meta: true}, {Store: db, reply: true, check: true}, {Store: db, panic: true}} {
			r := invoke(handlerFor(t, cfg, f, &log), path, secretBody, testKey, "", "")
			if (r.Code != 503 && r.Code != 500) || hits.Load() != 1 {
				t.Fatal("storage or panic path forwarded")
			}
			assertPrivate(t, r.Body.String())
		}
		noRing := tenant
		noRing.Keys = nil
		cfg.Tenants[tenant.ID] = noRing
		if r := invoke(h, path, `{"messages":[]}`, testKey, "", ""); r.Code != 503 || hits.Load() != 1 {
			t.Fatal("unavailable tenant keys did not fail closed")
		}
		cfg.Tenants[tenant.ID] = tenant
		r := invoke(handlerFor(t, cfg, &faultStore{Store: db, reply: true}, &log), path, `{"messages":[]}`, testKey, "", "")
		if r.Code != 400 || hits.Load() != 2 {
			t.Fatal("confirmed commit did not forward or upstream status was changed")
		}
		var parsed errorEnvelope
		if json.Unmarshal(r.Body.Bytes(), &parsed) != nil || parsed.Error.Status != 400 ||
			parsed.Error.Type != "invalid_request_error" || parsed.Error.Code != "model_not_found" ||
			strings.Contains(r.Body.String(), `"other"`) {
			t.Fatal("upstream error was not fixed-format wrapped")
		}
		assertPrivate(t, r.Body.String(), log.String())
		squeezed.Reset()
		z = gzip.NewWriter(&squeezed)
		_, _ = z.Write([]byte(`{"messages":[]}`))
		_ = z.Close()
		r = invoke(h, path, squeezed.String(), testKey, "", "gzip")
		if r.Code != 200 || r.Body.String() != `{"choices":[]}` || hits.Load() != 3 {
			t.Fatal("gzip request or gzip response did not round trip")
		}
	})
}

func TestLeaseReleaseAndAbort(t *testing.T) {
	backends(t, func(t *testing.T, create createStore) {
		done := make(chan struct{})
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			tokens := engine.FindPlaceholders(string(raw))
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","function":{"name":"write","arguments":"{"}}]}}]}`+"\n\n")
			if len(tokens) == 1 {
				w.(http.Flusher).Flush()
			}
			select {
			case <-done:
				return
			case <-r.Context().Done():
				return
			}
		}))
		defer up.Close()
		defer close(done)
		cfg := testConfig(t, up.URL)
		var log bytes.Buffer
		db := create(t, cfg.Store)
		f := &faultStore{Store: db, renew: true}
		h, err := New(Options{Config: cfg, Store: f, Audit: audit.New(&log), LeaseTTL: 45 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		r := invoke(h, routes[1].path, `{"messages":[{"role":"user","content":"password=fixture43"}]}`, testKey, "", "")
		if strings.Contains(r.Body.String(), "[DONE]") || strings.Contains(r.Body.String(), `"arguments":"{"`) ||
			!strings.Contains(log.String(), `"decision":"abort"`) {
			t.Fatal("lease loss yielded a normal termination or partial arguments")
		}
		tenant := cfg.Tenants["tenant-test"]
		id, err := identity.ComputeScopeID(tenant.Keys.TenantScopeHMACKey(), "principal-a", "")
		if err != nil {
			t.Fatal(err)
		}
		scope := store.Scope{Tenant: tenant.ID, ID: id}
		meta, ok, err := db.Meta(context.Background(), scope)
		if err != nil || !ok {
			t.Fatal("committed scope missing")
		}
		first, err := db.Commit(context.Background(), scope, store.CommitRequest{Epoch: meta.Epoch, IdemKey: []byte("release fixture"), LeaseTTL: time.Minute})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.ReleaseLease(context.Background(), scope, first.LeaseID); err != nil {
			t.Fatal(err)
		}
		if err := db.RenewLease(context.Background(), scope, first.LeaseID, time.Minute); !errors.Is(err, store.ErrMissing) {
			t.Fatal("released lease could still be renewed")
		}
	})
}
