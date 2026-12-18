package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rmask/core/engine"
	"rmask/core/policy"
	"rmask/gateway/internal/config"
	"rmask/gateway/internal/redisstore"
	"rmask/llm/protocol"
	"rmask/llm/store"
)

// P1-1: the memo lives in one container per principal, so a client opening
// many sessions cannot grow it past the principal's bound, while sessions
// still never share records.
func TestSentMemoBoundedPerPrincipal(t *testing.T) {
	up := &sentUpstream{name: protocol.Chat}
	server := httptest.NewServer(up)
	defer server.Close()
	cfg := testConfig(t, server.URL)
	cfg.Store.Sent = store.SentOptions{MaxEntries: 1000, MaxBytes: 4096, TTL: time.Hour}
	client := redisClient(t, startRedisServer(t))
	db := redisstore.NewRedis(client, cfg.Store)
	var log bytes.Buffer
	h := sentHandler(t, cfg, db, nil, &log)

	// Sessions do not share records: session b masks what session a sent as written.
	sendIn(t, h, protocol.Chat, testKey, "session-a", sentBody(protocol.Chat, nil, sentPlain))
	sendIn(t, h, protocol.Chat, testKey, "session-b", sentBody(protocol.Chat, nil, sentPlain, sentField))
	if _, b := textsOf(t, protocol.Chat, up.last(t)); strings.Contains(b[0], sentValue) ||
		lastAudit(t, &log)["sent_replayed"] != float64(0) {
		t.Fatal("a session hit another session's record")
	}
	sendIn(t, h, protocol.Chat, testKey, "session-a", sentBody(protocol.Chat, nil, sentPlain, sentField))
	if _, a := textsOf(t, protocol.Chat, up.last(t)); !strings.Contains(a[0], sentValue) ||
		lastAudit(t, &log)["sent_replayed"] != float64(1) {
		t.Fatal("a session lost its own record")
	}

	for i := range 80 {
		body := sentBody(protocol.Chat, nil, fmt.Sprintf("note %d alpha", i), fmt.Sprintf("note %d beta", i),
			fmt.Sprintf("note %d gamma", i))
		sendIn(t, h, protocol.Chat, testKey, fmt.Sprintf("session-%d", i), body)
	}
	ctx := context.Background()
	names, err := client.Keys(ctx, "rmask:sent:*").Result()
	if err != nil || len(names) == 0 || len(names) > 2 {
		t.Fatalf("memo is not one container per principal: %d keys, %v", len(names), err)
	}
	total := 0
	for _, name := range names {
		fields, err := client.HGetAll(ctx, name).Result()
		if err != nil {
			t.Fatal(err)
		}
		for f, v := range fields {
			if f != "#" {
				total += len(f) + len(v)
			}
		}
	}
	if total == 0 || total > 4096 {
		t.Fatalf("memo holds %d counted bytes for one principal; the bound is 4096", total)
	}
}

// sentPolicyPair returns a handler masking two e-mail addresses and a
// second one, built on the same stores, that allows them: after the policy
// change only the memo refers to their ids.
func sentPolicyPair(t *testing.T, url string, db store.Store, memo store.SentStore, log io.Writer) (*Handler, *Handler, *config.Config) {
	t.Helper()
	before := testConfig(t, url)
	after := testConfig(t, url)
	withPolicy(after, compiled(t, func(c *policy.Config) { c.Allow = []string{"alice.w@example.org", "bob.k@example.org"} }))
	return sentHandler(t, before, db, memo, log), sentHandler(t, after, db, memo, log), after
}

const sentMail = "mail alice.w@example.org and bob.k@example.org"

type memoCommitFault struct {
	store.Store
	mode    string // "missing" or "rebound"
	trigger func([]string) bool
	commits atomic.Int32
}

func (f *memoCommitFault) Commit(ctx context.Context, s store.Scope, r store.CommitRequest) (store.CommitResult, error) {
	f.commits.Add(1)
	if f.trigger != nil && f.trigger(r.Reused) {
		if f.mode == "missing" {
			// The record went away between Get and Commit.
			return store.CommitResult{}, store.ErrMissing
		}
		result, err := f.Store.Commit(ctx, s, r)
		result.Digest = "rebound" // the store holds another value under an id
		return result, err
	}
	return f.Store.Commit(ctx, s, r)
}

func (f *memoCommitFault) ReleaseLease(ctx context.Context, s store.Scope, id string) error {
	if r, ok := f.Store.(store.LeaseReleaser); ok {
		return r.ReleaseLease(ctx, s, id)
	}
	return nil
}

// P1-2: ids the memo refers to never make a request fail.
func TestSentMemoIDsNeverFailRequests(t *testing.T) {
	for _, mode := range []string{"missing", "rebound", "capacity"} {
		t.Run(mode, func(t *testing.T) {
			up := &sentUpstream{name: protocol.Chat}
			server := httptest.NewServer(up)
			defer server.Close()
			cfg := testConfig(t, server.URL)
			opts := cfg.Store
			if mode == "capacity" {
				opts.Tenants = map[string]store.Retention{"tenant-test": {Capacity: 2}}
			}
			mem := store.NewMemory(opts)
			fault := &memoCommitFault{Store: mem, mode: mode}
			var log bytes.Buffer
			before, after, _ := sentPolicyPair(t, server.URL, fault, mem, &log)
			send(t, before, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentMail))
			_, one := textsOf(t, protocol.Chat, up.last(t))
			if strings.Contains(one[0], "@example.org") {
				t.Fatal("fixture addresses were not masked before the policy change")
			}
			memoIDs := map[string]bool{}
			for _, tok := range enginePlaceholders(one[0]) {
				memoIDs[tok[len(tok)-8:]] = true
			}
			fault.trigger = func(reused []string) bool {
				for _, id := range reused {
					if memoIDs[id] {
						return true
					}
				}
				return false
			}
			if mode == "capacity" {
				fault.trigger = nil // the real store refuses: both ids are pinned and a new value needs room
			}
			up.mu.Lock()
			calls := len(up.bodies)
			up.mu.Unlock()
			texts := []string{sentMail, "hello"}
			if mode == "capacity" {
				texts = []string{sentMail, sentField}
			}
			send(t, after, protocol.Chat, testKey, sentBody(protocol.Chat, nil, texts...))
			up.mu.Lock()
			n := len(up.bodies)
			up.mu.Unlock()
			if n != calls+1 {
				t.Fatalf("upstream called %d times", n-calls)
			}
			two, _ := textsOf(t, protocol.Chat, up.last(t))
			// Masked as new text under the current policy: the addresses are allowed now.
			if two[0] != sentMail || lastAudit(t, &log)["sent_fallback"] != float64(1) {
				t.Fatalf("the remembered node was not masked as new text: %q", two[0])
			}
			if mode == "capacity" && strings.Contains(two[1], sentValue) {
				t.Fatal("new value leaked")
			}
		})
	}
}

func enginePlaceholders(s string) []string {
	var out []string
	for _, tok := range engine.FindPlaceholders(s) {
		out = append(out, tok.Canonical)
	}
	return out
}

// P1-3: a route that keeps its id but points somewhere else does not reuse
// its records.
func TestSentMemoFollowsUpstreamTarget(t *testing.T) {
	first := &sentUpstream{name: protocol.Chat}
	one := httptest.NewServer(first)
	defer one.Close()
	second := &sentUpstream{name: protocol.Chat}
	two := httptest.NewServer(second)
	defer two.Close()
	cfg := testConfig(t, one.URL)
	db := store.NewMemory(cfg.Store)
	var log bytes.Buffer
	h := sentHandler(t, cfg, db, nil, &log)
	send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain))
	send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain, sentField))
	if _, got := textsOf(t, protocol.Chat, first.last(t)); !strings.Contains(got[0], sentValue) {
		t.Fatal("fixture: the first upstream should get the history as sent")
	}
	moved := sentHandler(t, testConfig(t, two.URL), db, nil, &log) // same route id "chat", new URL
	send(t, moved, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain))
	if body := second.last(t); bytes.Contains(body, []byte(sentValue)) || lastAudit(t, &log)["sent_replayed"] != float64(0) {
		t.Fatal("a record made for one upstream was replayed to another")
	}
}

func TestRouteIdentity(t *testing.T) {
	id := func(raw, env string) string {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return routeIdentity(u, config.Upstream{ID: "chat", CredentialEnv: env})
	}
	base := id("https://api.example.test", "KEY_A")
	if id("HTTPS://API.Example.test:443/", "KEY_A") != base {
		t.Fatal("equivalent targets differ")
	}
	for _, other := range []string{id("https://api.example.test:8443", "KEY_A"), id("http://api.example.test", "KEY_A"),
		id("https://proxy.example.test", "KEY_A"), id("https://api.example.test/v2", "KEY_A"), id("https://api.example.test", "KEY_B")} {
		if other == base {
			t.Fatal("a different upstream target or account has the same identity")
		}
	}
}

// P1-4: a text is remembered only once the upstream answered 2xx.
func TestSentMemoWrittenOnlyAfterUpstreamAccepts(t *testing.T) {
	for _, failure := range []string{"connection", "status"} {
		t.Run(failure, func(t *testing.T) {
			var calls atomic.Int32
			ok := &sentUpstream{name: protocol.Chat}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					if failure == "connection" {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err == nil {
							_ = conn.Close()
						}
						return
					}
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				ok.ServeHTTP(w, r)
			}))
			defer server.Close()
			cfg := testConfig(t, server.URL)
			var log bytes.Buffer
			h := sentHandler(t, cfg, store.NewMemory(cfg.Store), nil, &log)
			r := invoke(h, pathFor(protocol.Chat), sentBody(protocol.Chat, nil, sentPlain), testKey, "", "")
			h.filter.Wait()
			if r.Code == 200 {
				t.Fatal("fixture: the first upstream call should fail")
			}
			send(t, h, protocol.Chat, testKey, sentBody(protocol.Chat, nil, sentPlain, sentField))
			if body := ok.last(t); bytes.Contains(body, []byte(sentValue)) || lastAudit(t, &log)["sent_replayed"] != float64(0) {
				t.Fatal("a text the upstream never accepted was replayed as sent")
			}
		})
	}
}
