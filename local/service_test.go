package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rmask/core/engine"
	"rmask/core/policy"
	"rmask/llm/audit"
	"rmask/llm/protocol"
)

// Synthetic fixtures: none of these is a real secret or credential.
const (
	logical   = "example\"\\\n雪A42"
	short     = "aB7xQ2"
	email     = "private@example.test"
	clientKey = "sk-client-credential-fixture-0001"
	otherKey  = "sk-client-credential-fixture-0002"
	oauth     = "oauth-bearer-fixture-0003"
	fieldSeed = "Zq7-synthetic-Secret-91x"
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

// secrets are every form a seeded value or credential could take on disk.
func secrets() []string {
	escaped := quote(logical)
	return []string{logical, escaped[1 : len(escaped)-1], short, email, clientKey, otherKey, oauth, fieldSeed, "雪A42"}
}

func adapterFor(name string) protocol.Adapter {
	for _, a := range protocol.Adapters() {
		if a.Name() == name {
			return a
		}
	}
	return nil
}

// requestFixture is the gateway's three-protocol fixture: the same values
// in text, in tool arguments (inner JSON, two spellings) and in a session
// hint, so every request path masks them.
func requestFixture(name string, streaming bool) string {
	inner := `{"password":"example\u0022\\\n\u96eaA42","password":"example\"\\\n雪A42","db_password":"` + short + `"}`
	plain := quote(logical + " " + short)
	s := fmt.Sprintf(`,"stream":%t}`, streaming)
	switch name {
	case protocol.Anthropic:
		return `{"model":"claude-sonnet-4-6","max_tokens":40,"system":` + plain + `,"metadata":{"user_id":"` + email + `"},"messages":[{"role":"assistant","content":[{"type":"text","text":` + plain + `},{"type":"tool_use","id":"t1","name":"write","input":` + inner + `},{"type":"thinking","thinking":"opaque","signature":"abc\\u0041"}]}]` + s
	case protocol.Chat:
		return `{"model":"gpt-4o","user":"` + email + `","messages":[{"role":"system","content":` + plain + `},{"role":"assistant","content":` + plain + `,"tool_calls":[{"type":"function","id":"t1","function":{"name":"write","arguments":` + quote(inner) + `}}]}]` + s
	default:
		return `{"model":"gpt-4o","prompt_cache_key":"` + email + `","instructions":` + plain + `,"input":[{"role":"user","content":[{"type":"input_text","text":` + plain + `}]},{"type":"function_call","call_id":"t1","name":"write","arguments":` + quote(inner) + `},{"type":"reasoning","id":"rs1","encrypted_content":"opaque\\u0041","summary":[]}]` + s
	}
}

func writeResponse(w http.ResponseWriter, name, combined, args string) {
	w.Header().Set("Content-Type", "application/json")
	switch name {
	case protocol.Anthropic:
		_, _ = fmt.Fprintf(w, `{"content":[{"type":"text","text":%s},{"type":"tool_use","id":"t1","name":"write","input":%s}]}`, quote(combined), args)
	case protocol.Chat:
		_, _ = fmt.Fprintf(w, `{"choices":[{"index":0,"message":{"content":%s,"tool_calls":[{"type":"function","id":"t1","function":{"name":"write","arguments":%s}}]}}]}`, quote(combined), quote(args))
	default:
		_, _ = fmt.Fprintf(w, `{"id":"resp_1","output":[{"type":"message","id":"text1","content":[{"type":"output_text","text":%s}]},{"type":"function_call","id":"item1","name":"write","call_id":"t1","arguments":%s}]}`, quote(combined), quote(args))
	}
}

func stream(w http.ResponseWriter, frames ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, frame := range frames {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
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

// upstream records what the mock LLM API received.
type mockAPI struct {
	mu      sync.Mutex
	hits    atomic.Int32
	headers []http.Header
	bodies  [][]byte
	reply   func(w http.ResponseWriter, r *http.Request, body []byte)
}

func (u *mockAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.hits.Add(1)
	body, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.headers = append(u.headers, r.Header.Clone())
	u.bodies = append(u.bodies, body)
	u.mu.Unlock()
	if u.reply != nil {
		u.reply(w, r, body)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"ok"}]}`)
}

func (u *mockAPI) last(t *testing.T) (http.Header, []byte) {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.bodies) == 0 {
		t.Fatal("upstream was not called")
	}
	return u.headers[len(u.headers)-1], u.bodies[len(u.bodies)-1]
}

func mockUpstream(t *testing.T, u *mockAPI) string {
	t.Helper()
	server := httptest.NewServer(u)
	t.Cleanup(server.Close)
	return server.URL
}

// start runs a service on a free loopback port with a file KEK in dir.
func start(t *testing.T, o Options) *Service {
	t.Helper()
	if o.Listen == "" {
		o.Listen = "127.0.0.1:0"
	}
	if o.KeyProvider == nil {
		o.KeyProvider = FileKeyProvider(filepath.Join(o.DataDir, KeyFile))
	}
	s, err := New(o)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	return s
}

var testClient = &http.Client{Transport: &http.Transport{Proxy: nil}}

type reply struct {
	status int
	header http.Header
	body   []byte
}

func post(t *testing.T, s *Service, path, body string, header http.Header, edit ...func(*http.Request)) reply {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, "http://"+s.Addr()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	for _, e := range edit {
		e(req)
	}
	res, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return reply{res.StatusCode, res.Header, out}
}

func credentialFor(name, key string) http.Header {
	if name == protocol.Anthropic {
		return http.Header{"X-Api-Key": {key}}
	}
	return http.Header{"Authorization": {"Bearer " + key}}
}

// masking answers like a model that repeats the placeholders it received:
// the text holds both, the tool arguments the password's.
func masking(t *testing.T, name string, streaming bool) func(http.ResponseWriter, *http.Request, []byte) {
	return func(w http.ResponseWriter, r *http.Request, body []byte) {
		d, err := adapterFor(name).DecodeRequest(body)
		if err != nil || len(d.Unknown) != 0 {
			t.Error("upstream got an undecodable masked request")
			w.WriteHeader(502)
			return
		}
		var key, small string
		for _, node := range d.Nodes {
			switch node.KeyName {
			case "password":
				key = node.Value
			case "db_password":
				small = node.Value
			}
		}
		if len(engine.FindPlaceholders(key)) != 1 || len(engine.FindPlaceholders(small)) != 1 {
			t.Error("tool argument values were not masked to placeholders")
		}
		args := `{"x":` + quote(key) + `}`
		if streaming {
			writeStream(w, name, key+" "+small, args)
			return
		}
		writeResponse(w, name, key+" "+small, args)
	}
}

func TestThreeProtocolsMaskRestoreAndPassThroughCredential(t *testing.T) {
	for _, rt := range routes {
		for _, streaming := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%v", rt.name, streaming), func(t *testing.T) {
				up := &mockAPI{}
				up.reply = masking(t, rt.name, streaming)
				url := mockUpstream(t, up)
				var log bytes.Buffer
				dir := t.TempDir()
				s := start(t, Options{DataDir: dir, AnthropicUpstream: url, OpenAIUpstream: url, Audit: &log})
				header := credentialFor(rt.name, clientKey)
				header.Set("Cookie", "client-cookie-fixture")
				header.Set("X-Custom-Token", "custom-header-fixture")
				header.Set("Content-Type", "application/json")
				r := post(t, s, rt.path, requestFixture(rt.name, streaming), header)
				if r.status != 200 || up.hits.Load() != 1 {
					t.Fatalf("status %d, upstream called %d times: %s", r.status, up.hits.Load(), r.body)
				}
				got, body := up.last(t)
				for _, secret := range []string{logical, short, email, "雪A42", quote(logical)[1 : len(quote(logical))-1]} {
					if bytes.Contains(body, []byte(secret)) {
						t.Fatal("upstream received a plaintext value")
					}
				}
				// Exactly the client's credential header, byte for byte, and
				// no other client header.
				want, absent := "X-Api-Key", "Authorization"
				if rt.name != protocol.Anthropic {
					want, absent = absent, want
				}
				if !equal(got.Values(want), header.Values(want)) || len(got.Values(absent)) != 0 ||
					got.Get("Cookie") != "" || got.Get("X-Custom-Token") != "" || got.Get("Accept-Encoding") != "identity" {
					t.Fatalf("upstream headers were not passed through exactly: %v", got)
				}
				if rt.name == protocol.Anthropic && got.Get("Anthropic-Version") != "2023-06-01" {
					t.Fatal("anthropic-version was not set")
				}
				if !bytes.Contains(r.body, []byte(quote(logical+" "+short))) {
					t.Fatalf("client did not receive the restored text: %s", r.body)
				}
				if rt.name != protocol.Anthropic && !bytes.Contains(r.body, []byte(quote(quote(logical))[1:len(quote(quote(logical)))-1])) {
					t.Fatal("client did not receive restored tool arguments")
				}
				for _, value := range []string{log.String(), fmt.Sprint(s.Stats())} {
					for _, secret := range secrets() {
						if strings.Contains(value, secret) {
							t.Fatal("audit or stats hold a value or credential")
						}
					}
				}
				st := s.Stats()
				if st.Requests != 1 || st.Forwarded != 1 || st.Masked["PASSWORD"] == 0 || st.Restored == 0 || len(st.Rejected) != 0 {
					t.Fatalf("unexpected stats: %+v", st)
				}
			})
		}
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSubscriptionTokenAndBetaQuery(t *testing.T) {
	up := &mockAPI{}
	var query string
	up.reply = func(w http.ResponseWriter, r *http.Request, _ []byte) {
		query = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"ok"}]}`)
	}
	url := mockUpstream(t, up)
	s := start(t, Options{DataDir: t.TempDir(), AnthropicUpstream: url, OpenAIUpstream: url})
	header := http.Header{"Authorization": {"Bearer " + oauth}, "Anthropic-Beta": {"oauth-2025-04-20,claude-code-20250219"}}
	body := `{"model":"claude-sonnet-4-6","max_tokens":10,"messages":[{"role":"user","content":"hello"}]}`
	if r := post(t, s, "/v1/messages?beta=true", body, header); r.status != 200 {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	got, _ := up.last(t)
	if got.Get("Authorization") != "Bearer "+oauth || got.Get("X-Api-Key") != "" || got.Get("Anthropic-Beta") != header.Get("Anthropic-Beta") ||
		query != "beta=true" {
		t.Fatal("subscription token, beta header or beta query was not passed through")
	}
	// Any other query is refused before anything is forwarded.
	if r := post(t, s, "/v1/messages?debug=1", body, header); r.status != 400 || up.hits.Load() != 1 {
		t.Fatalf("an unknown query was accepted: %d", r.status)
	}
}

func TestMissingCredentialIsForwardedWithout(t *testing.T) {
	up := &mockAPI{}
	up.reply = func(w http.ResponseWriter, r *http.Request, _ []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
	}
	url := mockUpstream(t, up)
	s := start(t, Options{DataDir: t.TempDir(), AnthropicUpstream: url, OpenAIUpstream: url})
	r := post(t, s, "/v1/messages", `{"model":"claude-sonnet-4-6","max_tokens":10,"messages":[{"role":"user","content":"hello"}]}`, nil)
	got, _ := up.last(t)
	if r.status != 401 || got.Get("X-Api-Key") != "" || got.Get("Authorization") != "" {
		t.Fatalf("missing credential was invented or the 401 was not relayed: %d", r.status)
	}
	var e struct{ Error struct{ Type string } }
	if json.Unmarshal(r.body, &e) != nil || e.Error.Type != "authentication_error" {
		t.Fatal("upstream error was not relayed in the fixed envelope")
	}
	if s.Stats().Rejected["upstream_error"] != 1 {
		t.Fatal("upstream error was not counted")
	}
}

// placeholderEcho answers with every placeholder it received, as text.
func placeholderEcho(seen *[]string) func(http.ResponseWriter, *http.Request, []byte) {
	return func(w http.ResponseWriter, _ *http.Request, body []byte) {
		for _, p := range engine.FindPlaceholders(string(body)) {
			*seen = append(*seen, p.Canonical)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"ok"}]}`)
	}
}

func anthropicText(text string) string {
	return `{"model":"claude-sonnet-4-6","max_tokens":10,"messages":[{"role":"user","content":` + quote(text) + `}]}`
}

func TestRestartRestoresEarlierPlaceholders(t *testing.T) {
	for _, torn := range []bool{false, true} {
		t.Run(fmt.Sprintf("torn-tail=%v", torn), func(t *testing.T) {
			dir := t.TempDir()
			var seen []string
			up := &mockAPI{reply: placeholderEcho(&seen)}
			url := mockUpstream(t, up)
			a, err := New(Options{DataDir: dir, Listen: "127.0.0.1:0", AnthropicUpstream: url, OpenAIUpstream: url,
				KeyProvider: FileKeyProvider(filepath.Join(dir, KeyFile))})
			if err != nil {
				t.Fatal(err)
			}
			if err := a.Start(); err != nil {
				t.Fatal(err)
			}
			if r := post(t, a, "/v1/messages", anthropicText("password: "+fieldSeed), credentialFor(protocol.Anthropic, clientKey)); r.status != 200 {
				t.Fatalf("first request failed: %d %s", r.status, r.body)
			}
			if len(seen) != 1 {
				t.Fatalf("expected one placeholder upstream, saw %d", len(seen))
			}
			if err := a.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}
			if torn {
				f, err := os.OpenFile(filepath.Join(dir, journalName), os.O_WRONLY|os.O_APPEND, 0)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = f.Write([]byte{0, 0, 1, 0, 9, 9, 9, 9, '{', '"'})
				_ = f.Close()
			}
			placeholder := seen[0]
			up.reply = func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"content":[{"type":"text","text":%s}]}`, quote("the value is "+placeholder))
			}
			b := start(t, Options{DataDir: dir, AnthropicUpstream: url, OpenAIUpstream: url})
			r := post(t, b, "/v1/messages", anthropicText("what was it?"), credentialFor(protocol.Anthropic, clientKey))
			if r.status != 200 || !bytes.Contains(r.body, []byte(quote("the value is "+fieldSeed))) {
				t.Fatalf("the restarted service did not restore an earlier placeholder: %d %s", r.status, r.body)
			}
		})
	}
}

// snapshotDir returns every file's bytes and mode in dir.
func snapshotDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := make(map[string]string)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		info, _ := e.Info()
		raw, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		out[e.Name()] = info.Mode().String() + ":" + string(raw)
	}
	return out
}

func equalDirs(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// populated runs one masked request in a new data directory and stops.
func populated(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	up := &mockAPI{}
	url := mockUpstream(t, up)
	s := start(t, Options{DataDir: dir, AnthropicUpstream: url, OpenAIUpstream: url})
	if r := post(t, s, "/v1/messages", anthropicText("password: "+fieldSeed), credentialFor(protocol.Anthropic, clientKey)); r.status != 200 {
		t.Fatalf("setup request failed: %d", r.status)
	}
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	return dir, url
}

func TestUnopenableKeysRefuseAndLeaveFiles(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string) error{
		"corrupt-key-material": func(t *testing.T, dir string) error {
			return os.WriteFile(filepath.Join(dir, keysFile), []byte(`{"format":"rmask-local-keys-v1","tenant":"local","wrapped_hmac_root":"AAAA","wrapped_deks":{"1":"AAAA"}}`), 0o600)
		},
		"wrong-kek": func(t *testing.T, dir string) error {
			return os.WriteFile(filepath.Join(dir, KeyFile), bytes.Repeat([]byte{7}, 32), 0o600)
		},
		"missing-kek": func(t *testing.T, dir string) error { return os.Remove(filepath.Join(dir, KeyFile)) },
		"missing-key-material": func(t *testing.T, dir string) error {
			return os.Remove(filepath.Join(dir, keysFile))
		},
		"corrupt-journal": func(t *testing.T, dir string) error {
			path := filepath.Join(dir, journalName)
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			raw[0] ^= 0xff // a damaged header is never a torn tail
			return os.WriteFile(path, raw, 0o600)
		},
	}
	want := map[string]error{"corrupt-key-material": ErrKeyMaterial, "wrong-kek": ErrKeyMaterial, "missing-kek": ErrKeyMaterial,
		"missing-key-material": ErrKeyMissing, "corrupt-journal": ErrStore}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			dir, url := populated(t)
			if err := damage(t, dir); err != nil {
				t.Fatal(err)
			}
			before := snapshotDir(t, dir)
			_, err := New(Options{DataDir: dir, Listen: "127.0.0.1:0", AnthropicUpstream: url, OpenAIUpstream: url,
				KeyProvider: FileKeyProvider(filepath.Join(dir, KeyFile))})
			if !errors.Is(err, want[name]) {
				t.Fatalf("got %v, want %v", err, want[name])
			}
			if !equalDirs(before, snapshotDir(t, dir)) {
				t.Fatal("a refused start modified the data directory")
			}
			for _, secret := range secrets() {
				if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), dir) {
					t.Fatal("the error names a value or path")
				}
			}
		})
	}
}

func TestSecondInstanceIsRefused(t *testing.T) {
	dir := t.TempDir()
	o := Options{DataDir: dir, Listen: "127.0.0.1:0", KeyProvider: FileKeyProvider(filepath.Join(dir, KeyFile))}
	first, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(o); !errors.Is(err, ErrLocked) {
		t.Fatalf("second instance started: %v", err)
	}
	if err := first.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	third, err := New(o)
	if err != nil {
		t.Fatalf("the lock was not released: %v", err)
	}
	_ = third.Shutdown(context.Background())
}

func TestLocalOnlyAccess(t *testing.T) {
	up := &mockAPI{}
	url := mockUpstream(t, up)
	dir := t.TempDir()
	s := start(t, Options{DataDir: dir, AnthropicUpstream: url, OpenAIUpstream: url})
	body := anthropicText("hello")
	cred := credentialFor(protocol.Anthropic, clientKey)
	refused := []struct {
		name, method, path string
		status             int
		edit               func(*http.Request)
	}{
		{"rebinding-host", "POST", "/v1/messages", 403, func(r *http.Request) { r.Host = "attacker.example:8787" }},
		{"lan-ip-host", "POST", "/v1/messages", 403, func(r *http.Request) { r.Host = "192.168.1.20:8787" }},
		{"browser-origin", "POST", "/v1/messages", 403, func(r *http.Request) { r.Header.Set("Origin", "https://attacker.example") }},
		{"null-origin", "POST", "/v1/messages", 403, func(r *http.Request) { r.Header.Set("Origin", "null") }},
		{"unknown-path", "POST", "/v1/complete", 404, nil},
		{"models", "GET", "/v1/models", 404, nil},
		{"get-messages", "GET", "/v1/messages", 404, nil},
		{"files", "POST", "/v1/files", 404, nil},
		{"escaped-path", "POST", "/v1/%6Dessages", 404, nil},
		{"root", "POST", "/", 404, nil},
	}
	for _, c := range refused {
		req, _ := http.NewRequest(c.method, "http://"+s.Addr()+c.path, strings.NewReader(body))
		for k, v := range cred {
			req.Header[k] = v
		}
		if c.edit != nil {
			c.edit(req)
		}
		res, err := testClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != c.status || !bytes.Contains(out, []byte(`"type":"rmask_error"`)) {
			t.Fatalf("%s: got %d %s", c.name, res.StatusCode, out)
		}
	}
	if up.hits.Load() != 0 {
		t.Fatal("a refused request reached the upstream")
	}
	for _, host := range []string{"localhost", "127.0.0.1", "[::1]:8787", "LOCALHOST:1"} {
		if r := post(t, s, "/v1/messages", body, cred, func(r *http.Request) { r.Host = host }); r.status != 200 {
			t.Fatalf("loopback host %s refused: %d", host, r.status)
		}
	}
	st := s.Stats()
	if st.Rejected["forbidden"] != 4 || st.Rejected["not_found"] != 6 {
		t.Fatalf("refusals were not counted: %+v", st.Rejected)
	}
}

func TestListenAddressMustBeLoopback(t *testing.T) {
	for _, address := range []string{"0.0.0.0:8787", ":8787", "192.168.1.20:8787", "example.com:8787", "[::]:8787"} {
		dir := t.TempDir()
		if _, err := New(Options{DataDir: dir, Listen: address, KeyProvider: FileKeyProvider(filepath.Join(dir, KeyFile))}); !errors.Is(err, ErrNonLoopback) {
			t.Fatalf("%s accepted without AllowNonLoopback: %v", address, err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatal("a refused start wrote to the data directory")
		}
	}
	for _, address := range []string{"127.0.0.1:8787", "localhost:8787", "[::1]:8787", "127.0.0.2:0"} {
		if err := checkListen(address, false); err != nil {
			t.Fatalf("%s refused: %v", address, err)
		}
	}
	if err := checkListen("0.0.0.0:8787", true); err != nil {
		t.Fatal("explicit non-loopback listening was refused")
	}
	for _, raw := range []string{"http://api.example.com", "ftp://127.0.0.1", "https://user:pw@api.example.com", "https://api.example.com?x=1", "notaurl"} {
		if _, err := upstream("x", raw); err == nil {
			t.Fatalf("upstream %s accepted", raw)
		}
	}
}

// The sent-text memo replays history as sent only to the account that
// received it: a second credential gets the history masked as new.
func TestMemoIsolatedPerCredential(t *testing.T) {
	const value = "Tulip-Garden-77"
	plain := "please deploy with " + value + " tonight"
	field := "password: " + value
	up := &mockAPI{}
	url := mockUpstream(t, up)
	s := start(t, Options{DataDir: t.TempDir(), AnthropicUpstream: url, OpenAIUpstream: url})
	send := func(key string, texts ...string) []byte {
		t.Helper()
		var parts []string
		for _, text := range texts {
			parts = append(parts, `{"role":"user","content":`+quote(text)+`}`)
		}
		body := `{"model":"claude-sonnet-4-6","max_tokens":10,"messages":[` + strings.Join(parts, ",") + `]}`
		if r := post(t, s, "/v1/messages", body, credentialFor(protocol.Anthropic, key)); r.status != 200 {
			t.Fatalf("request failed: %d %s", r.status, r.body)
		}
		s.filter.Wait()
		_, got := up.last(t)
		return got
	}
	if got := send(clientKey, plain); !bytes.Contains(got, []byte(value)) {
		t.Fatal("fixture: prose alone should not be masked")
	}
	if got := send(clientKey, plain, field); !bytes.Contains(got, []byte(quote(plain))) {
		t.Fatal("fixture: the same account should get its history as sent")
	}
	if got := send(otherKey, plain); bytes.Contains(got, []byte(value)) {
		t.Fatal("a memo record made for one credential was replayed to another")
	}
	if got := send(clientKey, plain); !bytes.Contains(got, []byte(value)) {
		t.Fatal("the first credential lost its memo")
	}
	s1 := &route{id: "anthropic", target: "https://api.anthropic.com:443"}
	a := s.memoIdentity(s1, http.Header{"X-Api-Key": {clientKey}})
	for _, other := range []http.Header{{"X-Api-Key": {otherKey}}, {"Authorization": {clientKey}}, {}, {"X-Api-Key": {clientKey, clientKey}}} {
		if s.memoIdentity(s1, other) == a {
			t.Fatal("distinct credentials share a memo identity")
		}
	}
	if strings.Contains(a, clientKey) || a != s.memoIdentity(s1, http.Header{"X-Api-Key": {clientKey}}) {
		t.Fatal("memo identity holds the credential or is unstable")
	}
}

func TestDataDirHoldsNoPlaintext(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data") // created by New
	up := &mockAPI{}
	url := mockUpstream(t, up)
	s := start(t, Options{DataDir: dir, AnthropicUpstream: url, OpenAIUpstream: url})
	for _, rt := range routes {
		up.reply = masking(t, rt.name, false)
		for _, key := range []string{clientKey, otherKey} {
			if r := post(t, s, rt.path, requestFixture(rt.name, false), credentialFor(rt.name, key)); r.status != 200 {
				t.Fatalf("request failed: %d %s", r.status, r.body)
			}
		}
	}
	up.reply = nil
	header := http.Header{"Authorization": {"Bearer " + oauth}}
	if r := post(t, s, "/v1/messages", anthropicText("password: "+fieldSeed), header); r.status != 200 {
		t.Fatal("request failed")
	}
	s.filter.Wait()
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		names[info.Name()] = true
		if info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is readable by others", info.Name())
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, secret := range secrets() {
			if bytes.Contains(raw, []byte(secret)) {
				t.Errorf("%s holds a seeded value or credential", info.Name())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{keysFile, journalName, sentName, KeyFile, lockName} {
		if !names[name] {
			t.Fatalf("expected %s in the data directory", name)
		}
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0o700 {
		t.Fatalf("data directory mode %v", info.Mode().Perm())
	}
}

func TestShutdownIsIdempotentAndStartOnce(t *testing.T) {
	s := start(t, Options{DataDir: t.TempDir()})
	if err := s.Start(); !errors.Is(err, ErrStarted) {
		t.Fatal("a service started twice")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); !errors.Is(err, ErrStarted) {
		t.Fatal("a shut-down service started again")
	}
}

func TestPolicyCannotWeakenCredentials(t *testing.T) {
	dir := t.TempDir()
	cfg := testPolicyWithoutAPIKeys(t)
	if _, err := New(Options{DataDir: dir, Listen: "127.0.0.1:0", Policy: cfg, KeyProvider: FileKeyProvider(filepath.Join(dir, KeyFile))}); !errors.Is(err, ErrPolicy) {
		t.Fatalf("a weakened policy was accepted: %v", err)
	}
}

func testPolicyWithoutAPIKeys(t *testing.T) *policy.Compiled {
	t.Helper()
	cfg := policy.Default()
	cfg.Allow = []string{"sk-ant-api03-" + strings.Repeat("A", 40)}
	p, err := policy.Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOnEventFiresAndRecoversPanic(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`))
	}))
	defer up.Close()
	var mu sync.Mutex
	var events []audit.Event
	s := start(t, Options{
		DataDir:           t.TempDir(),
		AnthropicUpstream: up.URL,
		OnEvent: func(e audit.Event) {
			mu.Lock()
			events = append(events, e)
			mu.Unlock()
			panic("observer boom")
		},
	})
	res, err := http.Post("http://"+s.Addr()+"/v1/messages", "application/json", strings.NewReader(`{"model":"claude-sonnet-4-6","max_tokens":10,"messages":[{"role":"user","content":"hello"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("forwarded request status = %d, want 200", res.StatusCode)
	}
	res2, err := http.Get("http://" + s.Addr() + "/v1/unknown")
	if err != nil {
		t.Fatal(err)
	}
	res2.Body.Close()
	if res2.StatusCode != 404 {
		t.Fatalf("rejected request status = %d, want 404", res2.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 {
		t.Fatalf("got %d events, want 2", len(events))
	}
	if events[0].Decision != "forward" || events[0].Reason != "ok" {
		t.Fatalf("event[0] = %s/%s, want forward/ok", events[0].Decision, events[0].Reason)
	}
	if events[1].Decision != "reject" || events[1].Reason != "not_found" {
		t.Fatalf("event[1] = %s/%s, want reject/not_found", events[1].Decision, events[1].Reason)
	}
}
