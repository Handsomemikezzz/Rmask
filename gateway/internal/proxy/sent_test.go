package proxy

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"rmask/core/engine"
	"rmask/core/policy"
	"rmask/gateway/internal/audit"
	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/config"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/protocol"
	"rmask/gateway/internal/store"
)

// sentValue is missed by the rules in plain prose and found as a field value.
const (
	sentValue = "Tulip-Garden-77"
	sentPlain = "please deploy with " + sentValue + " tonight"
	sentField = "password: " + sentValue
	sentAgain = "again " + sentValue + " now"
)

// sentBody builds a request whose user messages are texts, in order.
// escape rewrites each JSON string literal (default: quote).
func sentBody(name string, escape func(string) string, texts ...string) string {
	if escape == nil {
		escape = quote
	}
	var parts []string
	for _, text := range texts {
		switch name {
		case protocol.Responses:
			parts = append(parts, `{"role":"user","content":[{"type":"input_text","text":`+escape(text)+`}]}`)
		default:
			parts = append(parts, `{"role":"user","content":`+escape(text)+`}`)
		}
	}
	list := "[" + strings.Join(parts, ",") + "]"
	switch name {
	case protocol.Anthropic:
		return `{"model":"claude-sonnet-4-6","max_tokens":40,"messages":` + list + `}`
	case protocol.Chat:
		return `{"model":"gpt-4o","messages":` + list + `}`
	default:
		return `{"model":"gpt-4o","input":` + list + `}`
	}
}

// escapeAll writes every ASCII letter of a literal as \u00XX: the same
// logical value in another JSON spelling.
func escapeAll(s string) string {
	q := quote(s)
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range []byte(q[1 : len(q)-1]) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			fmt.Fprintf(&b, `\u%04x`, c)
		} else {
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

type sentUpstream struct {
	mu     sync.Mutex
	name   string
	bodies [][]byte
	ids    atomic.Int64
}

func (u *sentUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	u.mu.Lock()
	u.bodies = append(u.bodies, body)
	u.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch u.name {
	case protocol.Anthropic:
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"ok"}]}`)
	case protocol.Chat:
		_, _ = io.WriteString(w, `{"choices":[{"index":0,"message":{"content":"ok"}}]}`)
	default:
		_, _ = fmt.Fprintf(w, `{"id":"resp_%d","output":[{"type":"message","id":"m1","content":[{"type":"output_text","text":"ok"}]}]}`, u.ids.Add(1))
	}
}

func (u *sentUpstream) last(t *testing.T) []byte {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.bodies) == 0 {
		t.Fatal("upstream was not called")
	}
	return u.bodies[len(u.bodies)-1]
}

// texts returns the logical value and the raw JSON literal of every message
// text the upstream received, in order.
func textsOf(t *testing.T, name string, body []byte) (values, raws []string) {
	t.Helper()
	d, err := adapterFor(name).DecodeRequest(body)
	if err != nil {
		t.Fatalf("upstream body does not decode: %v", err)
	}
	for _, n := range d.Nodes {
		if n.Writable && (n.KeyName == "content" || n.KeyName == "text") {
			values = append(values, n.Value)
			raws = append(raws, string(body[n.RawSpan.Start:n.RawSpan.End]))
		}
	}
	return values, raws
}

func onlyPlaceholder(t *testing.T, text string) string {
	t.Helper()
	found := engine.FindPlaceholders(text)
	if len(found) != 1 {
		t.Fatalf("expected one placeholder, found %d", len(found))
	}
	return found[0].Canonical
}

// sentSpy wraps a memo store: it can fail or corrupt reads and writes, and
// keeps every byte written for the privacy check.
type sentSpy struct {
	inner                     store.SentStore
	failGet, failPut, corrupt bool
	mu                        sync.Mutex
	written                   [][]byte
}

func (s *sentSpy) GetSent(ctx context.Context, sc store.Scope, k []string) (map[string]store.SentEntry, error) {
	if s.failGet {
		return nil, store.ErrUnavailable
	}
	got, err := s.inner.GetSent(ctx, sc, k)
	if s.corrupt {
		for key, e := range got {
			e.Value = bytes.Clone(e.Value)
			e.Value[len(e.Value)-1] ^= 0x55 // a damaged digest or id
			got[key] = e
		}
	}
	return got, err
}

func (s *sentSpy) PutSent(ctx context.Context, sc store.Scope, entries map[string][]byte) error {
	s.mu.Lock()
	for k, v := range entries {
		s.written = append(s.written, []byte(k), bytes.Clone(v))
	}
	s.mu.Unlock()
	if s.failPut {
		return store.ErrUnavailable
	}
	return s.inner.PutSent(ctx, sc, entries)
}

func sentHandler(t *testing.T, cfg *config.Config, db store.Store, memo store.SentStore, log io.Writer) *Handler {
	t.Helper()
	h, err := New(Options{Config: cfg, Store: db, Sent: memo, Audit: audit.New(log)})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func pathFor(name string) string {
	for _, r := range routes {
		if r.name == name {
			return r.path
		}
	}
	return ""
}

func send(t *testing.T, h *Handler, name, key, body string) {
	t.Helper()
	sendIn(t, h, name, key, "", body)
}

// sendIn sends one request in a session and waits for its memo write.
func sendIn(t *testing.T, h *Handler, name, key, session, body string) {
	t.Helper()
	r := invoke(h, pathFor(name), body, key, session, "")
	h.sentWG.Wait()
	if r.Code != 200 {
		t.Fatalf("request failed with %d: %s", r.Code, r.Body.String())
	}
}

func lastAudit(t *testing.T, log *bytes.Buffer) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	var out map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// memoBackend runs a test on the memory store and on a private Redis; raw
// returns every byte the memo holds (and, for Redis, the AOF files).
func memoBackends(t *testing.T, test func(t *testing.T, db store.Store, raw func() [][]byte)) {
	t.Run("Memory", func(t *testing.T) {
		db := store.NewMemory(store.Options{})
		spy := &sentSpy{inner: db}
		test(t, &withSent{db, spy}, func() [][]byte {
			spy.mu.Lock()
			defer spy.mu.Unlock()
			return spy.written
		})
	})
	t.Run("Redis", func(t *testing.T) {
		addr := startRedisServer(t)
		client := redisClient(t, addr)
		db := store.NewRedis(client, store.Options{})
		test(t, db, func() [][]byte {
			ctx := context.Background()
			var out [][]byte
			names, err := client.Keys(ctx, "rmask:sent:*").Result()
			if err != nil || len(names) == 0 {
				t.Fatalf("no memo keys in Redis: %v", err)
			}
			for _, name := range names {
				fields, err := client.HGetAll(ctx, name).Result()
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, []byte(name))
				for f, v := range fields {
					out = append(out, []byte(f), []byte(v))
				}
			}
			_ = filepath.WalkDir(filepath.Dir(addr), func(path string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					if raw, err := os.ReadFile(path); err == nil {
						out = append(out, raw)
					}
				}
				return nil
			})
			return out
		})
	})
}

// withSent pairs a mapping store with a memo store for New's type check.
type withSent struct {
	store.Store
	store.SentStore
}

func TestSentMemoKeepsHistoryAsSent(t *testing.T) {
	memoBackends(t, func(t *testing.T, db store.Store, raw func() [][]byte) {
		for _, route := range routes {
			t.Run(route.name, func(t *testing.T) {
				up := &sentUpstream{name: route.name}
				server := httptest.NewServer(up)
				defer server.Close()
				cfg := testConfig(t, server.URL)
				var log bytes.Buffer
				h := sentHandler(t, cfg, db, nil, &log)
				// Each protocol gets its own scope through its own session.
				key, session := testKey, route.name

				send1 := func(texts ...string) []string {
					r := invoke(h, route.path, sentBody(route.name, nil, texts...), key, session, "")
					h.sentWG.Wait()
					if r.Code != 200 {
						t.Fatalf("status %d", r.Code)
					}
					_, raws := textsOf(t, route.name, up.last(t))
					return raws
				}
				// Turn 1: the value goes as written; no rule finds it here.
				one := send1(sentPlain)
				if !strings.Contains(one[0], sentValue) {
					t.Fatal("fixture value was masked in turn 1; the scenario needs it missed")
				}
				// Turn 2: a field names it, so it becomes known in this scope.
				two := send1(sentPlain, sentField)
				placeholder := onlyPlaceholder(t, two[1])
				if two[0] != one[0] || strings.Contains(two[1], sentValue) {
					t.Fatal("turn 2 changed history or leaked the new field value")
				}
				// Turn 3: turn 1 and turn 2 go byte for byte as sent; the new text is masked.
				three := send1(sentPlain, sentField, sentAgain)
				if three[0] != one[0] || three[1] != two[1] {
					t.Fatalf("history was not resent as sent:\n%s\n%s", three[0], one[0])
				}
				if strings.Contains(three[2], sentValue) || !strings.Contains(three[2], placeholder) {
					t.Fatal("new text did not mask the known value with its placeholder")
				}
				event := lastAudit(t, &log)
				if event["sent_replayed"] != float64(2) || event["sent_fallback"] != float64(0) {
					t.Fatalf("audit replay counts: %v %v", event["sent_replayed"], event["sent_fallback"])
				}
				assertPrivate(t, log.String())
				for _, b := range raw() {
					if bytes.Contains(b, []byte(sentValue)) || bytes.Contains(b, []byte("Tulip")) || bytes.Contains(b, []byte("deploy")) {
						t.Fatal("memo holds plaintext")
					}
				}
			})
		}
	})
}

// Without the memo (the behaviour before it), turn 3 rewrites turn 1: this
// is the regression the memo fixes.
func TestSentMemoDisabledRewritesHistory(t *testing.T) {
	up := &sentUpstream{name: protocol.Chat}
	server := httptest.NewServer(up)
	defer server.Close()
	cfg := testConfig(t, server.URL)
	cfg.Store.Sent.Disabled = true
	h := sentHandler(t, cfg, store.NewMemory(cfg.Store), nil, io.Discard)
	send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain))
	_, one := textsOf(t, protocol.Chat, up.last(t))
	send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain, sentField))
	_, two := textsOf(t, protocol.Chat, up.last(t))
	if two[0] == one[0] || strings.Contains(two[0], sentValue) {
		t.Fatal("without the memo, history should have been masked again")
	}
}

func TestSentMemoEscapingAndRouteAndPrincipal(t *testing.T) {
	up := &sentUpstream{name: protocol.Chat}
	server := httptest.NewServer(up)
	defer server.Close()
	cfg := testConfig(t, server.URL)
	db := store.NewMemory(cfg.Store)
	var log bytes.Buffer
	h := sentHandler(t, cfg, db, nil, &log)
	send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain))
	_, one := textsOf(t, protocol.Chat, up.last(t))
	send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain, sentField))
	_, two := textsOf(t, protocol.Chat, up.last(t))

	// The same logical texts in another JSON spelling hit the memo. The
	// masked text is re-encoded, so its bytes are the same as before; the
	// unmasked one keeps the client's bytes and the same logical value.
	send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, escapeAll, sentPlain, sentField))
	values, three := textsOf(t, protocol.Chat, up.last(t))
	if three[1] != two[1] || values[0] != sentPlain || lastAudit(t, &log)["sent_replayed"] != float64(2) {
		t.Fatalf("escaped history missed the memo or changed bytes: %s vs %s", three[1], two[1])
	}
	if three[0] == one[0] {
		t.Fatal("fixture did not change the client's spelling")
	}

	// Another principal: another scope, no memo. Its own turn masks the
	// value in both texts.
	send(t, h, protocol.Chat, otherKey, sentBody(protocol.Chat, nil, sentPlain, sentField))
	if _, other := textsOf(t, protocol.Chat, up.last(t)); strings.Contains(other[0], sentValue) ||
		lastAudit(t, &log)["sent_replayed"] != float64(0) {
		t.Fatal("another principal hit this principal's memo")
	}

	// Another route (Anthropic) in the same scope: the memo of the chat
	// route does not apply, so turn 1's text is masked with what is known.
	anthropic := &sentUpstream{name: protocol.Anthropic}
	aServer := httptest.NewServer(anthropic)
	defer aServer.Close()
	cfg2 := testConfig(t, aServer.URL)
	h2 := sentHandler(t, cfg2, db, nil, &log)
	send(t, h2, protocol.Anthropic, testKey, sentBody(protocol.Anthropic, nil, sentPlain))
	if _, a := textsOf(t, protocol.Anthropic, anthropic.last(t)); strings.Contains(a[0], sentValue) ||
		lastAudit(t, &log)["sent_replayed"] != float64(0) {
		t.Fatal("another route hit the chat route's memo")
	}
}

func compiled(t *testing.T, edit func(*policy.Config)) *policy.Compiled {
	t.Helper()
	cfg := policy.Default()
	edit(&cfg)
	c, err := policy.Compile(cfg.Normalize())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func withPolicy(cfg *config.Config, p *policy.Compiled) {
	tenant := cfg.Tenants["tenant-test"]
	tenant.Policy = p
	cfg.Tenants[tenant.ID] = tenant
}

func TestSentMemoSurvivesPolicyChange(t *testing.T) {
	const email = "alice.w@example.org"
	masked := "contact " + email + " today"
	for _, memo := range []bool{true, false} {
		t.Run(fmt.Sprintf("memo=%v", memo), func(t *testing.T) {
			up := &sentUpstream{name: protocol.Chat}
			server := httptest.NewServer(up)
			defer server.Close()
			before := testConfig(t, server.URL)
			before.Store.Sent.Disabled = !memo
			db := store.NewMemory(before.Store)
			h := sentHandler(t, before, db, nil, io.Discard)
			send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, masked, sentPlain))
			_, one := textsOf(t, protocol.Chat, up.last(t))
			placeholder := onlyPlaceholder(t, one[0])
			if !strings.Contains(one[1], sentValue) {
				t.Fatal("fixture value masked before the policy change")
			}

			// A restart with a new policy: the e-mail is now allowed, and the
			// fixture value is a term to mask.
			after := testConfig(t, server.URL)
			after.Store.Sent.Disabled = !memo
			withPolicy(after, compiled(t, func(c *policy.Config) {
				c.Allow = []string{email}
				c.Terms = []string{sentValue}
			}))
			h2 := sentHandler(t, after, db, nil, io.Discard)
			send(t, h2, protocol.Chat, testKey, sentBody(protocol.Chat, nil, masked, sentPlain, sentAgain))
			_, two := textsOf(t, protocol.Chat, up.last(t))
			if strings.Contains(two[2], sentValue) {
				t.Fatal("new text was not masked under the new policy")
			}
			if memo {
				if two[0] != one[0] || two[1] != one[1] || !strings.Contains(two[0], placeholder) {
					t.Fatal("old texts were not resent as sent after the policy change")
				}
			} else if two[0] == one[0] || two[1] == one[1] {
				t.Fatal("control: without the memo the new policy should rewrite both old texts")
			}
		})
	}
}

// A memo record whose placeholder id no longer maps to the value at its
// place (the mapping expired past the tombstone window and the id was bound
// again) is not replayed: the text is masked as new, with another id.
func TestSentMemoRebindingFallsBack(t *testing.T) {
	up := &sentUpstream{name: protocol.Chat}
	server := httptest.NewServer(up)
	defer server.Close()
	cfg := testConfig(t, server.URL)
	memo := store.NewMemory(cfg.Store) // memo only: it outlives the mappings
	var log bytes.Buffer
	h := sentHandler(t, cfg, store.NewMemory(cfg.Store), memo, &log)
	send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentField))
	_, one := textsOf(t, protocol.Chat, up.last(t))
	old := onlyPlaceholder(t, one[0])
	id := old[len(old)-engine.IDLength:]

	// A new mapping store where that id now holds another value.
	fresh := store.NewMemory(cfg.Store)
	ring := cfg.Tenants["tenant-test"].Keys
	scopeID, err := authn.ComputeScopeID(ring.TenantScopeHMACKey(), "principal-a", "")
	if err != nil {
		t.Fatal(err)
	}
	scope := store.Scope{Tenant: "tenant-test", ID: scopeID}
	kind := old[len(engine.Prefix) : len(old)-engine.IDLength-1]
	other := "Another-Value-42"
	index := keys.BlindIndex(ring.ScopeIndexHMACKey(scopeID), other)
	enc, err := ring.Encrypt(scopeID, old, kind, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.Commit(context.Background(), scope, store.CommitRequest{IdemKey: []byte("rebind"), LeaseTTL: 1e9,
		New: []store.Record{{ID: id, Kind: kind, BlindIndex: hex.EncodeToString(index[:]), Encrypted: enc}}}); err != nil {
		t.Fatal(err)
	}
	h2 := sentHandler(t, cfg, fresh, memo, &log)
	send(t, h2, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentField))
	_, two := textsOf(t, protocol.Chat, up.last(t))
	if strings.Contains(two[0], sentValue) || strings.Contains(two[0], old) {
		t.Fatal("a rebound id was replayed for the old value")
	}
	if event := lastAudit(t, &log); event["sent_fallback"] != float64(1) || event["sent_replayed"] != float64(0) {
		t.Fatalf("expected a fallback, got %v", event)
	}
}

func TestSentMemoFaultsMaskAsNew(t *testing.T) {
	for _, fault := range []string{"read", "write", "corrupt"} {
		t.Run(fault, func(t *testing.T) {
			up := &sentUpstream{name: protocol.Chat}
			server := httptest.NewServer(up)
			defer server.Close()
			cfg := testConfig(t, server.URL)
			db := store.NewMemory(cfg.Store)
			spy := &sentSpy{inner: db}
			var log bytes.Buffer
			h := sentHandler(t, cfg, db, spy, &log)
			send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain))
			spy.failGet, spy.failPut, spy.corrupt = fault == "read", fault == "write", fault == "corrupt"
			send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain, sentField))
			send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain, sentField, sentAgain))
			body := up.last(t)
			switch fault {
			case "read", "corrupt":
				// Nothing remembered: the request is masked as usual, and
				// the value is masked everywhere it is known.
				if bytes.Contains(body, []byte(sentValue)) || lastAudit(t, &log)["sent_replayed"] != float64(0) {
					t.Fatal("a memo fault let plaintext through or replayed")
				}
			case "write":
				// Turn 2's records were lost; turn 1's still holds.
				if event := lastAudit(t, &log); event["sent_replayed"] != float64(1) {
					t.Fatalf("unexpected replay count after a write fault: %v", event["sent_replayed"])
				}
				if _, three := textsOf(t, protocol.Chat, body); strings.Contains(three[1], sentValue) ||
					strings.Contains(three[2], sentValue) {
					t.Fatal("a memo write fault let plaintext through")
				}
			}
			assertPrivate(t, log.String())
		})
	}
}

// The residual checks are waived only for replayed nodes: a value left as
// written in new text is still refused.
func TestSentMemoVerifyStillCatchesNewText(t *testing.T) {
	a := adapterFor(protocol.Chat)
	r, err := a.DecodeRequest([]byte(sentBody(protocol.Chat, nil, sentPlain, sentAgain)))
	if err != nil {
		t.Fatal(err)
	}
	o := newOverlay()
	placeholder := engine.Format("PASSWORD", "12ab34cd")
	o.insert("12ab34cd", placeholder, sentValue)
	p := &requestPlan{values: map[string]candidate{sentValue: {kind: "PASSWORD"}}, seeds: map[string]candidate{},
		forced: map[string]bool{}}
	var at []int
	original := make([]string, len(r.Nodes))
	for i, n := range r.Nodes {
		original[i] = n.Value
		if n.Writable && n.KeyName == "content" {
			at = append(at, i)
		}
	}
	if len(at) != 2 {
		t.Fatal("fixture has two message texts")
	}
	memo := &sentState{key: keys.Key{7}, found: make([]*sentRecord, len(r.Nodes)), replayed: make([]bool, len(r.Nodes))}
	memo.found[at[0]] = &sentRecord{digest: keys.SentOutputDigest(keys.Key{7}, sentPlain)}
	memo.replayed[at[0]] = true
	check := func(second string, m *sentState) error {
		r.Nodes[at[0]].Value, r.Nodes[at[1]].Value = sentPlain, second
		body, err := a.EncodeRequest(r)
		if err != nil {
			t.Fatal(err)
		}
		return verify(a, r, p, o, original, body, m)
	}
	if err := check(strings.Replace(sentAgain, sentValue, placeholder, 1), memo); err != nil {
		t.Fatalf("a replayed node with the value as sent was refused: %v", err)
	}
	if err := check(sentAgain, memo); err != engine.ErrUnsafe {
		t.Fatal("a value left as written in new text passed verification")
	}
	if err := check(strings.Replace(sentAgain, sentValue, placeholder, 1), nil); err != engine.ErrUnsafe {
		t.Fatal("without a replay the value as written in history passed verification")
	}
	tampered := *memo
	tampered.found = make([]*sentRecord, len(r.Nodes))
	tampered.found[at[0]] = &sentRecord{digest: keys.SentOutputDigest(keys.Key{7}, "something else")}
	if err := check(strings.Replace(sentAgain, sentValue, placeholder, 1), &tampered); err != engine.ErrUnsafe {
		t.Fatal("a replayed node that differs from its record passed verification")
	}
}
