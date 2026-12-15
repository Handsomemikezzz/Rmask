package store

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/keys"
)

func sentKey(i int) string { return fmt.Sprintf("%032x", i+1) }

func otherScope(t *testing.T) Scope {
	t.Helper()
	id, err := authn.ComputeScopeID(keys.Key{42}, t.Name()+"/other", "")
	if err != nil {
		t.Fatal(err)
	}
	return Scope{Tenant: "test-tenant", ID: id}
}

func sentContract(t *testing.T, newStore func(Options) SentStore) {
	ctx := context.Background()
	t.Run("round-trip-and-isolation", func(t *testing.T) {
		db := newStore(Options{})
		s, other := scopeFor(t), otherScope(t)
		if err := db.PutSent(ctx, s, map[string][]byte{sentKey(0): []byte("a"), sentKey(1): []byte("bb")}); err != nil {
			t.Fatal(err)
		}
		got, err := db.GetSent(ctx, s, []string{sentKey(0), sentKey(1), sentKey(2)})
		if err != nil || len(got) != 2 || string(got[sentKey(0)].Value) != "a" || got[sentKey(1)].Old {
			t.Fatalf("memo round trip failed: %v %v", got, err)
		}
		if got, err := db.GetSent(ctx, other, []string{sentKey(0)}); err != nil || len(got) != 0 {
			t.Fatal("memo entry visible in another scope")
		}
		if got, err := db.GetSent(ctx, Scope{Tenant: "other-tenant", ID: s.ID}, []string{sentKey(0)}); err != nil || len(got) != 0 {
			t.Fatal("memo entry visible in another tenant")
		}
		if err := db.PutSent(ctx, s, map[string][]byte{sentKey(0): []byte("replaced")}); err != nil {
			t.Fatal(err)
		}
		if got, _ := db.GetSent(ctx, s, []string{sentKey(0)}); string(got[sentKey(0)].Value) != "replaced" {
			t.Fatal("memo entry was not replaced")
		}
	})
	t.Run("invalid-input", func(t *testing.T) {
		db := newStore(Options{})
		s := scopeFor(t)
		for _, bad := range []map[string][]byte{
			{"not-hex": []byte("x")},
			{sentKey(0): nil},
			{sentKey(0): make([]byte, MaxSentValue+1)},
		} {
			if err := db.PutSent(ctx, s, bad); err != ErrInvalid {
				t.Fatalf("invalid memo entry accepted: %v", err)
			}
		}
		if _, err := db.GetSent(ctx, s, []string{"#"}); err != ErrInvalid {
			t.Fatal("invalid memo key accepted")
		}
		if _, err := db.GetSent(ctx, Scope{Tenant: "t", ID: "short"}, nil); err != ErrInvalid {
			t.Fatal("invalid scope accepted")
		}
	})
	t.Run("bounded-generations", func(t *testing.T) {
		db := newStore(Options{Sent: SentOptions{MaxEntries: 8, MaxBytes: 1 << 20, TTL: time.Minute}})
		s := scopeFor(t)
		for i := range 4 {
			if err := db.PutSent(ctx, s, map[string][]byte{sentKey(i): []byte("v")}); err != nil {
				t.Fatal(err)
			}
		}
		// The fifth entry turns the current generation (4 entries) into the old one.
		if err := db.PutSent(ctx, s, map[string][]byte{sentKey(4): []byte("v")}); err != nil {
			t.Fatal(err)
		}
		got, _ := db.GetSent(ctx, s, []string{sentKey(0), sentKey(4)})
		if !got[sentKey(0)].Old || got[sentKey(4)].Old {
			t.Fatalf("generations did not turn over: %+v", got)
		}
		// Promoting an old entry keeps it past the next turnover.
		if err := db.PutSent(ctx, s, map[string][]byte{sentKey(0): got[sentKey(0)].Value}); err != nil {
			t.Fatal(err)
		}
		for i := 5; i < 20; i++ {
			if err := db.PutSent(ctx, s, map[string][]byte{sentKey(i): []byte("v")}); err != nil {
				t.Fatal(err)
			}
		}
		all := make([]string, 20)
		for i := range all {
			all[i] = sentKey(i)
		}
		got, _ = db.GetSent(ctx, s, all)
		if len(got) > 8 || len(got) == 0 {
			t.Fatalf("memo holds %d entries past its bound of 8", len(got))
		}
		if _, ok := got[sentKey(19)]; !ok {
			t.Fatal("newest entry missing")
		}
		if _, ok := got[sentKey(1)]; ok {
			t.Fatal("stale entry survived two turnovers")
		}
	})
	t.Run("byte-bound", func(t *testing.T) {
		db := newStore(Options{Sent: SentOptions{MaxEntries: 1000, MaxBytes: 2 * 3 * (SentKeyLen + 100), TTL: time.Minute}})
		s := scopeFor(t)
		value := bytes.Repeat([]byte{'x'}, 100)
		for i := range 10 {
			if err := db.PutSent(ctx, s, map[string][]byte{sentKey(i): value}); err != nil {
				t.Fatal(err)
			}
		}
		keysList := make([]string, 10)
		for i := range keysList {
			keysList[i] = sentKey(i)
		}
		got, _ := db.GetSent(ctx, s, keysList)
		if len(got) > 6 {
			t.Fatalf("memo holds %d entries past its byte bound", len(got))
		}
		huge := bytes.Repeat([]byte{'y'}, 4*(SentKeyLen+100))
		if err := db.PutSent(ctx, s, map[string][]byte{sentKey(50): huge}); err != nil {
			t.Fatal(err)
		}
		if got, _ := db.GetSent(ctx, s, []string{sentKey(50), sentKey(9)}); len(got) != 1 {
			t.Fatal("an entry larger than a generation was stored or displaced others")
		}
	})
	t.Run("ttl", func(t *testing.T) {
		db := newStore(Options{Sent: SentOptions{TTL: 400 * time.Millisecond}})
		s := scopeFor(t)
		if err := db.PutSent(ctx, s, map[string][]byte{sentKey(0): []byte("v")}); err != nil {
			t.Fatal(err)
		}
		// An empty write refreshes the TTL.
		time.Sleep(250 * time.Millisecond)
		if err := db.PutSent(ctx, s, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
		if got, _ := db.GetSent(ctx, s, []string{sentKey(0)}); len(got) != 1 {
			t.Fatal("TTL was not refreshed by a write")
		}
		waitUntil(t, func() bool {
			got, err := db.GetSent(ctx, s, []string{sentKey(0)})
			return err == nil && len(got) == 0
		})
	})
}

func TestMemorySentContract(t *testing.T) {
	sentContract(t, func(o Options) SentStore { return NewMemory(o) })
}

func TestRedisSentContract(t *testing.T) {
	client, _ := startRedis(t, t.TempDir())
	sentContract(t, func(o Options) SentStore { return NewRedis(client, o) })
}

func TestRedisSentFailureAndRawPrivacy(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, stop := startRedis(t, dir)
	db := NewRedis(client, Options{})
	s := scopeFor(t)
	k := keys.SentTextKey(keys.Key{9}, "primary", "content", seedPlain)
	if err := db.PutSent(ctx, s, map[string][]byte{k: []byte("opaque")}); err != nil {
		t.Fatal(err)
	}
	all, err := client.Keys(ctx, "rmask:sent:*").Result()
	if err != nil || len(all) != 1 || !strings.Contains(all[0], "{"+s.Tenant+":"+s.ID+"}") {
		t.Fatalf("memo key does not carry the scope hash tag: %v %v", all, err)
	}
	stop()
	if _, err := db.GetSent(ctx, s, []string{k}); err != ErrUnavailable {
		t.Fatalf("memo read on a stopped Redis: %v", err)
	}
	if err := db.PutSent(ctx, s, map[string][]byte{k: []byte("x")}); err != ErrUnavailable {
		t.Fatalf("memo write on a stopped Redis: %v", err)
	}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err == nil && bytes.Contains(raw, []byte(seedPlain)) {
			t.Error("memo persisted plaintext")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
