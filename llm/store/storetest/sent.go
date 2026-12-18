package storetest

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"rmask/llm/identity"
	"rmask/llm/keys"
	"rmask/llm/store"
)

// SentKey returns a valid memo key for i.
func SentKey(i int) string { return fmt.Sprintf("%032x", i+1) }

// OtherScope returns a second scope unique to the running test.
func OtherScope(t *testing.T) store.Scope {
	t.Helper()
	id, err := identity.ComputeScopeID(keys.Key{42}, t.Name()+"/other", "")
	if err != nil {
		t.Fatal(err)
	}
	return store.Scope{Tenant: "test-tenant", ID: id}
}

// SentContract runs the SentStore contract against fresh stores from
// newStore.
func SentContract(t *testing.T, newStore func(store.Options) store.SentStore) {
	ctx := context.Background()
	t.Run("round-trip-and-isolation", func(t *testing.T) {
		db := newStore(store.Options{})
		s, other := ScopeFor(t), OtherScope(t)
		if err := db.PutSent(ctx, s, map[string][]byte{SentKey(0): []byte("a"), SentKey(1): []byte("bb")}); err != nil {
			t.Fatal(err)
		}
		got, err := db.GetSent(ctx, s, []string{SentKey(0), SentKey(1), SentKey(2)})
		if err != nil || len(got) != 2 || string(got[SentKey(0)].Value) != "a" || got[SentKey(1)].Old {
			t.Fatalf("memo round trip failed: %v %v", got, err)
		}
		if got, err := db.GetSent(ctx, other, []string{SentKey(0)}); err != nil || len(got) != 0 {
			t.Fatal("memo entry visible in another scope")
		}
		if got, err := db.GetSent(ctx, store.Scope{Tenant: "other-tenant", ID: s.ID}, []string{SentKey(0)}); err != nil || len(got) != 0 {
			t.Fatal("memo entry visible in another tenant")
		}
		if err := db.PutSent(ctx, s, map[string][]byte{SentKey(0): []byte("replaced")}); err != nil {
			t.Fatal(err)
		}
		if got, _ := db.GetSent(ctx, s, []string{SentKey(0)}); string(got[SentKey(0)].Value) != "replaced" {
			t.Fatal("memo entry was not replaced")
		}
	})
	t.Run("invalid-input", func(t *testing.T) {
		db := newStore(store.Options{})
		s := ScopeFor(t)
		for _, bad := range []map[string][]byte{
			{"not-hex": []byte("x")},
			{SentKey(0): nil},
			{SentKey(0): make([]byte, store.MaxSentValue+1)},
		} {
			if err := db.PutSent(ctx, s, bad); err != store.ErrInvalid {
				t.Fatalf("invalid memo entry accepted: %v", err)
			}
		}
		if _, err := db.GetSent(ctx, s, []string{"#"}); err != store.ErrInvalid {
			t.Fatal("invalid memo key accepted")
		}
		if _, err := db.GetSent(ctx, store.Scope{Tenant: "t", ID: "short"}, nil); err != store.ErrInvalid {
			t.Fatal("invalid scope accepted")
		}
	})
	t.Run("bounded-generations", func(t *testing.T) {
		db := newStore(store.Options{Sent: store.SentOptions{MaxEntries: 8, MaxBytes: 1 << 20, TTL: time.Minute}})
		s := ScopeFor(t)
		for i := range 4 {
			if err := db.PutSent(ctx, s, map[string][]byte{SentKey(i): []byte("v")}); err != nil {
				t.Fatal(err)
			}
		}
		// The fifth entry turns the current generation (4 entries) into the old one.
		if err := db.PutSent(ctx, s, map[string][]byte{SentKey(4): []byte("v")}); err != nil {
			t.Fatal(err)
		}
		got, _ := db.GetSent(ctx, s, []string{SentKey(0), SentKey(4)})
		if !got[SentKey(0)].Old || got[SentKey(4)].Old {
			t.Fatalf("generations did not turn over: %+v", got)
		}
		// Promoting an old entry keeps it past the next turnover.
		if err := db.PutSent(ctx, s, map[string][]byte{SentKey(0): got[SentKey(0)].Value}); err != nil {
			t.Fatal(err)
		}
		for i := 5; i < 20; i++ {
			if err := db.PutSent(ctx, s, map[string][]byte{SentKey(i): []byte("v")}); err != nil {
				t.Fatal(err)
			}
		}
		all := make([]string, 20)
		for i := range all {
			all[i] = SentKey(i)
		}
		got, _ = db.GetSent(ctx, s, all)
		if len(got) > 8 || len(got) == 0 {
			t.Fatalf("memo holds %d entries past its bound of 8", len(got))
		}
		if _, ok := got[SentKey(19)]; !ok {
			t.Fatal("newest entry missing")
		}
		if _, ok := got[SentKey(1)]; ok {
			t.Fatal("stale entry survived two turnovers")
		}
	})
	t.Run("byte-bound", func(t *testing.T) {
		db := newStore(store.Options{Sent: store.SentOptions{MaxEntries: 1000, MaxBytes: 2 * 3 * (store.SentKeyLen + 100), TTL: time.Minute}})
		s := ScopeFor(t)
		value := bytes.Repeat([]byte{'x'}, 100)
		for i := range 10 {
			if err := db.PutSent(ctx, s, map[string][]byte{SentKey(i): value}); err != nil {
				t.Fatal(err)
			}
		}
		keysList := make([]string, 10)
		for i := range keysList {
			keysList[i] = SentKey(i)
		}
		got, _ := db.GetSent(ctx, s, keysList)
		if len(got) > 6 {
			t.Fatalf("memo holds %d entries past its byte bound", len(got))
		}
		huge := bytes.Repeat([]byte{'y'}, 4*(store.SentKeyLen+100))
		if err := db.PutSent(ctx, s, map[string][]byte{SentKey(50): huge}); err != nil {
			t.Fatal(err)
		}
		if got, _ := db.GetSent(ctx, s, []string{SentKey(50), SentKey(9)}); len(got) != 1 {
			t.Fatal("an entry larger than a generation was stored or displaced others")
		}
	})
	t.Run("ttl", func(t *testing.T) {
		db := newStore(store.Options{Sent: store.SentOptions{TTL: 400 * time.Millisecond}})
		s := ScopeFor(t)
		if err := db.PutSent(ctx, s, map[string][]byte{SentKey(0): []byte("v")}); err != nil {
			t.Fatal(err)
		}
		// An empty write refreshes the TTL.
		time.Sleep(250 * time.Millisecond)
		if err := db.PutSent(ctx, s, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(250 * time.Millisecond)
		if got, _ := db.GetSent(ctx, s, []string{SentKey(0)}); len(got) != 1 {
			t.Fatal("TTL was not refreshed by a write")
		}
		WaitUntil(t, func() bool {
			got, err := db.GetSent(ctx, s, []string{SentKey(0)})
			return err == nil && len(got) == 0
		})
	})
}
