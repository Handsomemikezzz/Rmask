package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"rmask/llm/store"
	"rmask/llm/store/storetest"
)

// state is what a replayed store must reproduce: every record (with its
// restored mark), the value index, the scope meta, and the owner binding.
func state(t *testing.T, db *store.MemoryStore, s store.Scope, ownerIndex string) (store.ScopeMeta, []store.Record, store.Owner) {
	t.Helper()
	ctx := context.Background()
	meta, ok, err := db.Meta(ctx, s)
	if err != nil || !ok {
		t.Fatalf("scope missing: %v", err)
	}
	var records []store.Record
	cursor := ""
	for {
		page, err := db.Snapshot(ctx, s, meta.Version, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, page.Records...)
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	for _, r := range records {
		got, err := db.GetByValueIndex(ctx, s, []string{r.BlindIndex})
		if err != nil || got[r.BlindIndex] != r.ID {
			t.Fatal("value index was not rebuilt")
		}
	}
	owner, _, err := db.GetResponseOwner(ctx, s.Tenant, ownerIndex)
	if err != nil {
		t.Fatal(err)
	}
	return meta, records, owner
}

func TestMutationReplayAndDumpReproduceState(t *testing.T) {
	ctx := context.Background()
	s := storetest.ScopeFor(t)
	opts := store.Options{Default: store.Retention{Capacity: 3}}
	db := store.NewMemory(opts)
	var log [][]byte
	syncs := 0
	db.SetMutationHook(func(m store.Mutation) error {
		raw, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if m.Sync {
			syncs++
		}
		log = append(log, raw)
		return nil
	})
	a := storetest.Sample(t, s, "12ab34cd", "first-synthetic-value")
	b := storetest.Sample(t, s, "12ab34ce", "second-synthetic-value")
	c := storetest.Sample(t, s, "12ab34cf", "third-synthetic-value")
	d := storetest.Sample(t, s, "12ab34cg", "fourth-synthetic-value")
	first := storetest.Create(t, db, s, "one", 0, time.Millisecond, a, b, c)
	time.Sleep(5 * time.Millisecond) // let the lease lapse so the next commit may evict
	epoch := first.Meta.Epoch
	if _, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("reuse"), Epoch: epoch, Reused: []string{a.ID}, LeaseTTL: time.Second}); err != nil {
		t.Fatal(err)
	}
	storetest.Create(t, db, s, "evict", epoch, time.Second, d)
	if err := db.MarkRestored(ctx, s, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	index, owner := storetest.OwnerFor(s)
	if err := db.PutResponseOwner(ctx, s.Tenant, index, owner, time.Minute); err != nil {
		t.Fatal(err)
	}
	if syncs != 2 {
		t.Fatalf("expected the two commits that added mappings to require sync, got %d", syncs)
	}
	for _, raw := range log {
		if containsSeed(raw) {
			t.Fatal("a mutation holds a plaintext value")
		}
	}
	wantMeta, wantRecords, wantOwner := state(t, db, s, index)
	if len(wantRecords) != 3 || wantOwner != owner {
		t.Fatalf("unexpected fixture state: %d records", len(wantRecords))
	}

	replayed := store.NewMemory(opts)
	for _, raw := range log {
		var m store.Mutation
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if err := replayed.Apply(m); err != nil {
			t.Fatal(err)
		}
	}
	dumped := store.NewMemory(opts)
	if err := db.Dump(func(m store.Mutation) error { return dumped.Apply(m) }); err != nil {
		t.Fatal(err)
	}
	for name, other := range map[string]*store.MemoryStore{"replay": replayed, "dump": dumped} {
		meta, records, gotOwner := state(t, other, s, index)
		if meta != wantMeta || !reflect.DeepEqual(records, wantRecords) || gotOwner != owner {
			t.Fatalf("%s did not reproduce the state", name)
		}
		// The evicted id stays bound to its value through the tombstone.
		evicted := storetest.Sample(t, s, b.ID, "another-synthetic-value")
		if _, err := other.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("tomb"), Epoch: meta.Epoch, New: []store.Record{evicted},
			LeaseTTL: time.Second}); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("%s lost the tombstone: %v", name, err)
		}
	}
}

func containsSeed(raw []byte) bool {
	for _, v := range []string{"first-synthetic-value", "second-synthetic-value", "third-synthetic-value", "fourth-synthetic-value"} {
		if bytes.Contains(raw, []byte(v)) {
			return true
		}
	}
	return false
}

func TestRefusedMutationFailsLaterWrites(t *testing.T) {
	ctx := context.Background()
	s := storetest.ScopeFor(t)
	db := store.NewMemory(store.Options{})
	refuse := false
	db.SetMutationHook(func(store.Mutation) error {
		if refuse {
			return errors.New("disk full")
		}
		return nil
	})
	a := storetest.Sample(t, s, "12ab34cd", "first-synthetic-value")
	first := storetest.Create(t, db, s, "one", 0, time.Minute, a)
	refuse = true
	b := storetest.Sample(t, s, "12ab34ce", "second-synthetic-value")
	req := store.CommitRequest{IdemKey: []byte("two"), Epoch: first.Meta.Epoch, New: []store.Record{b}, LeaseTTL: time.Minute}
	if _, err := db.Commit(ctx, s, req); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("refused commit returned %v", err)
	}
	refuse = false
	// The commit is in memory but not durable: it must never be confirmed.
	if _, _, err := db.CheckCommit(ctx, s, req.IdemKey); !errors.Is(err, store.ErrUnavailable) {
		t.Fatal("a refused commit was confirmed")
	}
	if _, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("three"), Epoch: first.Meta.Epoch, Reused: []string{a.ID},
		LeaseTTL: time.Minute}); !errors.Is(err, store.ErrUnavailable) {
		t.Fatal("a later commit succeeded after a refused write")
	}
	if err := db.MarkRestored(ctx, s, []string{a.ID}); !errors.Is(err, store.ErrUnavailable) {
		t.Fatal("a later mark succeeded after a refused write")
	}
	index, owner := storetest.OwnerFor(s)
	if err := db.PutResponseOwner(ctx, s.Tenant, index, owner, time.Minute); !errors.Is(err, store.ErrUnavailable) {
		t.Fatal("a later owner binding succeeded after a refused write")
	}
	if got, err := db.Get(ctx, s, []string{a.ID}); err != nil || len(got) != 1 {
		t.Fatal("reads stopped working for requests in flight")
	}
	if err := db.RenewLease(ctx, s, first.LeaseID, time.Minute); err != nil {
		t.Fatal("a refused write cancelled a lease in flight")
	}
}

func TestApplyRejectsMalformedMutations(t *testing.T) {
	db := store.NewMemory(store.Options{})
	s := storetest.ScopeFor(t)
	for _, m := range []store.Mutation{
		{},
		{Scope: &store.ScopeMutation{Scope: store.Scope{Tenant: "x", ID: "short"}, Meta: store.ScopeMeta{Epoch: 1}}},
		{Scope: &store.ScopeMutation{Scope: s}},
		{Scope: &store.ScopeMutation{Scope: s, Meta: store.ScopeMeta{Epoch: 1}, Deleted: []string{"not-an-id"}}},
		{Scope: &store.ScopeMutation{Scope: s, Meta: store.ScopeMeta{Epoch: 1}, Records: []store.DurableRecord{{Record: store.Record{ID: "12ab34cd", Kind: "PASSWORD"}}}}},
		{Owner: &store.OwnerMutation{Tenant: s.Tenant, Index: "bad"}},
	} {
		if err := db.Apply(m); !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("malformed mutation applied: %v", err)
		}
	}
}

func TestSentExportImport(t *testing.T) {
	ctx := context.Background()
	s := storetest.ScopeFor(t)
	db := store.NewMemory(store.Options{})
	entries := map[string][]byte{storetest.SentKey(0): []byte("a"), storetest.SentKey(1): []byte("bb")}
	if err := db.PutSent(ctx, s, entries); err != nil {
		t.Fatal(err)
	}
	states := db.ExportSent()
	other := store.NewMemory(store.Options{})
	if err := other.ImportSent(states); err != nil {
		t.Fatal(err)
	}
	got, err := other.GetSent(ctx, s, []string{storetest.SentKey(0), storetest.SentKey(1)})
	if err != nil || len(got) != 2 || string(got[storetest.SentKey(1)].Value) != "bb" {
		t.Fatal("memo did not survive export and import")
	}
	bad := []store.SentState{{Scope: s, Current: map[string][]byte{"zz": []byte("a")}, Expires: time.Now().Add(time.Hour).UnixMilli()}}
	if err := other.ImportSent(bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatal("malformed memo imported")
	}
	if got, _ := other.GetSent(ctx, s, []string{storetest.SentKey(0)}); len(got) != 1 {
		t.Fatal("a refused import changed the memo")
	}
}
