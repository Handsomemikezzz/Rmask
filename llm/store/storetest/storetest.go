// Package storetest is the shared contract for rmask/llm/store
// implementations: every Store and SentStore backend (the in-process
// reference, the gateway's Redis store, a future file-backed store) runs the
// same checks. Helpers are exported for backend-specific tests.
package storetest

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"rmask/core/engine"
	"rmask/llm/identity"
	"rmask/llm/keys"
	"rmask/llm/store"
)

// SeedPlain and SeedPrincipal are synthetic values a backend must never
// persist in plaintext.
const SeedPlain = "synthetic-Fixtur3-credential"
const SeedPrincipal = "synthetic-person@example.test"

// ScopeFor returns a scope unique to the running test.
func ScopeFor(t *testing.T) store.Scope {
	t.Helper()
	s, err := identity.ComputeScopeID(keys.Key{42}, t.Name(), "")
	if err != nil {
		t.Fatal(err)
	}
	return store.Scope{Tenant: "test-tenant", ID: s}
}

// Sample encrypts value as a PASSWORD mapping with id in scope s, under
// fixed synthetic keys.
func Sample(t *testing.T, s store.Scope, id, value string) store.Record {
	t.Helper()
	ring, err := keys.NewTenantKeys(s.Tenant, keys.Key{24}, map[uint32]keys.Key{1: {77}})
	if err != nil {
		t.Fatal(err)
	}
	blind := keys.BlindIndex(ring.ScopeIndexHMACKey(s.ID), value)
	rec := store.Record{ID: id, Kind: "PASSWORD", BlindIndex: hex.EncodeToString(blind[:])}
	rec.Encrypted, err = ring.Encrypt(s.ID, rec.Placeholder(), rec.Kind, value)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// OwnerFor returns a synthetic continuation binding into scope s.
func OwnerFor(s store.Scope) (string, store.Owner) {
	k := keys.Key{12}
	return keys.ResponseIndex(k, "resp_synthetic"), store.Owner{PrincipalIndex: keys.PrincipalIndex(k, SeedPrincipal),
		ScopeID: s.ID, UpstreamRoute: "primary"}
}

// Create commits new mappings under idempotency key id and fails the test
// on error.
func Create(t *testing.T, db store.Store, s store.Scope, id string, epoch uint64, lease time.Duration, new ...store.Record) store.CommitResult {
	t.Helper()
	out, err := db.Commit(context.Background(), s, store.CommitRequest{IdemKey: []byte(id), Epoch: epoch, LeaseTTL: lease, New: new})
	if err != nil {
		t.Fatalf("commit %s failed: %v", id, err)
	}
	return out
}

// WaitUntil polls check for up to five seconds.
func WaitUntil(t *testing.T, check func() bool) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(end) {
			t.Fatal("condition did not settle before deadline")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Contract runs the Store contract against fresh stores from newStore.
func Contract(t *testing.T, newStore func(store.Options) store.Store) {
	ctx := context.Background()
	t.Run("concurrent-unique-and-idempotent", func(t *testing.T) {
		s := ScopeFor(t)
		db := newStore(store.Options{})
		first := Create(t, db, s, "setup", 0, time.Second)
		a := Sample(t, s, "12ab34cd", SeedPlain)
		b := Sample(t, s, "12ab34ce", SeedPlain)
		const n = 12
		got := make(chan error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := a
				if i%2 != 0 {
					r = b
				}
				_, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte(fmt.Sprint(i)), Epoch: first.Meta.Epoch,
					New: []store.Record{r}, LeaseTTL: time.Second})
				got <- err
			}()
		}
		wg.Wait()
		close(got)
		var success, conflict int
		for err := range got {
			switch {
			case err == nil:
				success++
			case errors.Is(err, store.ErrConflict):
				conflict++
			default:
				t.Fatal(err)
			}
		}
		if success != n/2 || conflict != n/2 {
			t.Fatalf("success=%d conflict=%d", success, conflict)
		}
		matches, err := db.GetByValueIndex(ctx, s, []string{a.BlindIndex})
		if err != nil || len(matches) != 1 || engine.CheckID(matches[a.BlindIndex]) != nil {
			t.Fatal("blind index did not converge")
		}
		candidate, err := db.Get(ctx, s, []string{a.ID, b.ID})
		if err != nil || len(candidate) != 1 {
			t.Fatal("both conflicting mappings became visible")
		}
		epoch := first.Meta.Epoch
		req := store.CommitRequest{IdemKey: []byte("ack-lost"), Epoch: epoch, LeaseTTL: time.Second, Reused: []string{matches[a.BlindIndex]}}
		sent, err := db.Commit(ctx, s, req)
		if err != nil {
			t.Fatal(err)
		}
		checked, ok, err := db.CheckCommit(ctx, s, req.IdemKey)
		if err != nil || !ok || !reflect.DeepEqual(checked, sent) {
			t.Fatal("idempotency lookup lost the result")
		}
		again, err := db.Commit(ctx, s, req)
		if err != nil || !reflect.DeepEqual(again, sent) {
			t.Fatal("retry changed the committed result")
		}
	})
	t.Run("prevalidation-is-atomic", func(t *testing.T) {
		s := ScopeFor(t)
		db := newStore(store.Options{})
		base := Create(t, db, s, "base", 0, time.Second)
		a := Sample(t, s, "12ab34cd", SeedPlain)
		b := Sample(t, s, "12ab34ce", SeedPlain)
		for _, c := range []store.CommitRequest{
			{IdemKey: []byte("missing"), Epoch: base.Meta.Epoch, LeaseTTL: time.Second, Reused: []string{"12ab3ccd"}, New: []store.Record{a}},
			{IdemKey: []byte("collision"), Epoch: base.Meta.Epoch, LeaseTTL: time.Second, New: []store.Record{a, b}},
			{IdemKey: []byte("epoch"), Epoch: base.Meta.Epoch + 1, LeaseTTL: time.Second, New: []store.Record{a}},
		} {
			if _, err := db.Commit(ctx, s, c); err != store.ErrMissing && err != store.ErrConflict && err != store.ErrEpoch {
				t.Fatalf("unexpected prevalidation error: %v", err)
			}
			m, ok, err := db.Meta(ctx, s)
			if err != nil || !ok || m != base.Meta {
				t.Fatal("failed commit changed the scope version")
			}
			rec, err := db.Get(ctx, s, []string{a.ID, b.ID})
			if err != nil || len(rec) != 0 {
				t.Fatal("failed commit exposed a partial mapping")
			}
			if _, ok, err := db.CheckCommit(ctx, s, c.IdemKey); err != nil || ok {
				t.Fatal("failed commit was remembered")
			}
		}
	})
	t.Run("lease-capacity-and-tombstones", func(t *testing.T) {
		db := newStore(store.Options{Default: store.Retention{Capacity: 2}})
		s := ScopeFor(t)
		a := Sample(t, s, "12ab34cd", SeedPlain)
		b := Sample(t, s, "12ab34ce", "fixture-B")
		c := Sample(t, s, "12ab34cf", "fixture-C")
		x := Create(t, db, s, "a", 0, 20*time.Second, a)
		y := Create(t, db, s, "b", x.Meta.Epoch, 200*time.Millisecond, b)
		if err := db.RenewLease(ctx, s, x.LeaseID, 25*time.Second); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("full"), Epoch: x.Meta.Epoch, LeaseTTL: time.Second, New: []store.Record{c}}); err != store.ErrCapacity {
			t.Fatalf("leased capacity should reject new writes: %v", err)
		}
		time.Sleep(250 * time.Millisecond)
		if err := db.RenewLease(ctx, s, y.LeaseID, time.Second); err != store.ErrMissing {
			t.Fatalf("expired lease renewal: %v", err)
		}
		Create(t, db, s, "c", x.Meta.Epoch, 80*time.Millisecond, c)
		rec, err := db.Get(ctx, s, []string{a.ID, b.ID, c.ID})
		if err != nil || len(rec) != 2 || rec[a.ID].ID != a.ID || rec[c.ID].ID != c.ID {
			t.Fatal("eviction did not protect the lease")
		}
		wrong := Sample(t, s, b.ID, "another-value")
		if _, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("wrong"), Epoch: x.Meta.Epoch, LeaseTTL: time.Second, New: []store.Record{wrong}}); err != store.ErrConflict {
			t.Fatalf("tombstone accepted another value: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
		Create(t, db, s, "correct", x.Meta.Epoch, time.Second, b)
	})
	t.Run("markers-pagination-changes-and-owner", func(t *testing.T) {
		s := ScopeFor(t)
		db := newStore(store.Options{ChangeLimit: 1})
		a := Sample(t, s, "12ab34cd", SeedPlain)
		b := Sample(t, s, "12ab34ce", "fixture-B")
		res := Create(t, db, s, "one", 0, time.Second, a, b)
		page, err := db.Snapshot(ctx, s, res.Meta.Version, "", 1)
		if err != nil || len(page.Records) != 1 || page.Records[0].ID != a.ID || page.NextCursor != a.ID {
			t.Fatalf("first page: %v %+v", err, page.Meta)
		}
		page, err = db.Snapshot(ctx, s, res.Meta.Version, page.NextCursor, 1)
		if err != nil || len(page.Records) != 1 || page.Records[0].ID != b.ID || page.NextCursor != "" {
			t.Fatal("second page is incorrect")
		}
		if err := db.MarkRestored(ctx, s, []string{a.ID, "12ab34cf"}); err != store.ErrMissing {
			t.Fatalf("marker prevalidation: %v", err)
		}
		if err := db.MarkRestored(ctx, s, []string{a.ID}); err != nil {
			t.Fatal(err)
		}
		change, err := db.Changes(ctx, s, res.Meta.Version, 4)
		if err != nil || len(change.Upserts) != 1 || change.Upserts[a.ID].RestoredAt == 0 {
			t.Fatalf("restore marker not in the journal: %v", err)
		}
		if _, err := db.Snapshot(ctx, s, res.Meta.Version, "", 1); err != store.ErrEpoch {
			t.Fatalf("stale snapshot: %v", err)
		}
		if err := db.MarkRestored(ctx, s, []string{b.ID}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Changes(ctx, s, res.Meta.Version, 4); err != store.ErrCursorTooOld {
			t.Fatalf("old cursor: %v", err)
		}
		index, owner := OwnerFor(s)
		if err := db.PutResponseOwner(ctx, s.Tenant, index, owner, time.Minute); err != nil {
			t.Fatal(err)
		}
		got, ok, err := db.GetResponseOwner(ctx, s.Tenant, index)
		if err != nil || !ok || got != owner {
			t.Fatal("owner lookup failed")
		}
		if _, ok, err = db.GetResponseOwner(ctx, "other-tenant", index); err != nil || ok {
			t.Fatal("cross-tenant owner became visible")
		}
		owner.UpstreamRoute = "changed"
		if err := db.PutResponseOwner(ctx, s.Tenant, index, owner, time.Minute); err != store.ErrConflict {
			t.Fatalf("owner overwrite: %v", err)
		}
	})
	t.Run("expiry-and-epoch-recreation", func(t *testing.T) {
		s := ScopeFor(t)
		db := newStore(store.Options{Default: store.Retention{Capacity: 2, TTL: 150 * time.Millisecond, ReplayTTL: time.Second}})
		a := Sample(t, s, "12ab34cd", SeedPlain)
		x := Create(t, db, s, "before", 0, 20*time.Millisecond, a)
		WaitUntil(t, func() bool {
			_, ok, err := db.Meta(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			return !ok
		})
		wrong := Sample(t, s, a.ID, "another-value")
		if _, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("different"), LeaseTTL: time.Second, New: []store.Record{wrong}}); err != store.ErrConflict {
			t.Fatalf("expiry lost the replay tombstone: %v", err)
		}
		fresh := Create(t, db, s, "same", 0, time.Second, a)
		if fresh.Meta.Epoch <= x.Meta.Epoch {
			t.Fatal("scope recreation did not advance epoch")
		}
	})
	t.Run("idempotency-expires-in-a-hot-scope", func(t *testing.T) {
		s := ScopeFor(t)
		db := newStore(store.Options{Default: store.Retention{TTL: 150 * time.Millisecond}})
		original := Create(t, db, s, "short", 0, 20*time.Millisecond)
		keep := Create(t, db, s, "keep-live", original.Meta.Epoch, 5*time.Second)
		WaitUntil(t, func() bool {
			_, ok, err := db.CheckCommit(ctx, s, []byte("short"))
			if err != nil {
				t.Fatal(err)
			}
			return !ok
		})
		if got, ok, err := db.CheckCommit(ctx, s, []byte("keep-live")); err != nil || !ok || got.LeaseID != keep.LeaseID {
			t.Fatal("short result expiry removed a still-active result")
		}
	})
	t.Run("cancelled-is-unavailable", func(t *testing.T) {
		s := ScopeFor(t)
		db := newStore(store.Options{})
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := db.Meta(c, s); err != store.ErrUnavailable {
			t.Fatalf("cancelled store operation: %v", err)
		}
	})
}
