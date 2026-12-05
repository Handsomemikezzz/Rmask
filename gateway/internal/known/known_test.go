package known

import (
	"context"
	"encoding/hex"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rmask/core/engine"
	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/store"
)

type observed struct {
	store.Store
	snapshots atomic.Int64
	changes   atomic.Int64
	start     chan struct{}
	release   chan struct{}
	once      sync.Once
}

func (o *observed) Snapshot(ctx context.Context, s store.Scope, version uint64, cursor string, limit int) (store.SnapshotPage, error) {
	o.snapshots.Add(1)
	if o.start != nil {
		o.once.Do(func() { close(o.start) })
		select {
		case <-o.release:
		case <-ctx.Done():
			return store.SnapshotPage{}, store.ErrUnavailable
		}
	}
	return o.Store.Snapshot(ctx, s, version, cursor, limit)
}
func (o *observed) Changes(ctx context.Context, s store.Scope, since uint64, limit int) (store.ChangeBatch, error) {
	o.changes.Add(1)
	return o.Store.Changes(ctx, s, since, limit)
}
func setup(t *testing.T, session string) (store.Scope, *keys.TenantKeys) {
	t.Helper()
	const tenant = "fixture"
	ring, err := keys.NewTenantKeys(tenant, keys.Key{12}, map[uint32]keys.Key{1: {24}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := authn.ComputeScopeID(ring.TenantScopeHMACKey(), "synthetic-principal", session)
	if err != nil {
		t.Fatal(err)
	}
	return store.Scope{Tenant: tenant, ID: id}, ring
}
func save(t *testing.T, db store.Store, s store.Scope, ring *keys.TenantKeys, id, value string) store.ScopeMeta {
	t.Helper()
	ctx := context.Background()
	meta, _, err := db.Meta(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	blind := keys.BlindIndex(ring.ScopeIndexHMACKey(s.ID), value)
	r := store.Record{ID: id, Kind: "PASSWORD", BlindIndex: hex.EncodeToString(blind[:])}
	r.Encrypted, err = ring.Encrypt(s.ID, r.Placeholder(), r.Kind, value)
	if err != nil {
		t.Fatal(err)
	}
	result, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte(fmt.Sprintf("%s-%d", id, meta.Version)),
		Epoch: meta.Epoch, LeaseTTL: 20 * time.Millisecond, New: []store.Record{r}})
	if err != nil {
		t.Fatal(err)
	}
	return result.Meta
}
func TestSingleFlightAndEnginePlan(t *testing.T) {
	const secret = "SyntheticAb4Fixture"
	db := store.NewMemory(store.Options{})
	scope, ring := setup(t, "single")
	save(t, db, scope, ring, "12ab34cd", secret)
	watched := &observed{Store: db, start: make(chan struct{}), release: make(chan struct{})}
	c := New(watched, Options{})
	const n = 20
	results := make(chan error, n)
	for range n {
		go func() {
			matcher, _, err := c.Load(context.Background(), scope, ring, false)
			if err == nil {
				var p *engine.MaskPlan
				p, err = engine.Plan("a note with "+secret, engine.PlanOptions{KnownMatcher: matcher})
				if err == nil {
					spans := p.Spans()
					if len(spans) != 1 || spans[0].KnownID != "12ab34cd" || !spans[0].Selected {
						err = fmt.Errorf("engine plan did not consume the blind match")
					}
				}
			}
			results <- err
		}()
	}
	select {
	case <-watched.start:
	case <-time.After(5 * time.Second):
		t.Fatal("snapshot did not start")
	}
	close(watched.release)
	for range n {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if watched.snapshots.Load() != 1 {
		t.Fatalf("single flight issued %d snapshot loads", watched.snapshots.Load())
	}

	// Resident entries contain only the ID string. The value never lives in
	// a string, byte slice, pointer or interface inside the matching index.
	typ := reflect.TypeFor[entry]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		switch f.Type.Kind() {
		case reflect.String:
			if f.Name != "id" {
				t.Fatal("unexpected resident string field")
			}
		case reflect.Int, reflect.Uint64, reflect.Array, reflect.Bool:
		default:
			t.Fatalf("unexpected resident field type %s", f.Type)
		}
	}
	c.mu.Lock()
	resident := c.entries[scope].Value.(*cached).index.entries["12ab34cd"]
	c.mu.Unlock()
	if strings.Contains(fmt.Sprint(resident), secret) {
		t.Fatal("the matcher retained plaintext")
	}
}

func TestIncrementalRestoredShortValues(t *testing.T) {
	ctx := context.Background()
	db := store.NewMemory(store.Options{})
	s, ring := setup(t, "incremental")
	save(t, db, s, ring, "12ab34cd", "root")
	observed := &observed{Store: db}
	c := New(observed, Options{})
	before, _, err := c.Load(ctx, s, ring, true)
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := before.Match("root"); len(m) != 0 {
		t.Fatal("a never restored short value matched")
	}
	if err := db.MarkRestored(ctx, s, []string{"12ab34cd"}); err != nil {
		t.Fatal(err)
	}
	after, _, err := c.Load(ctx, s, ring, true)
	if err != nil {
		t.Fatal(err)
	}
	matches, _ := after.Match("root rootfs root_fs")
	if len(matches) != 1 || matches[0].Start != 0 || !matches[0].Force {
		t.Fatalf("short value boundaries: %+v", matches)
	}
	plain, _, err := c.Load(ctx, s, ring, false)
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := plain.Match("root"); len(m) != 0 {
		t.Fatal("disabled short value rule matched")
	}
	if m, _ := before.Match("root"); len(m) != 0 {
		t.Fatal("published matcher was mutated")
	}
	if observed.snapshots.Load() != 1 || observed.changes.Load() != 1 {
		t.Fatal("incremental build unexpectedly reloaded the snapshot")
	}
}

func TestColdCacheVersusExpiredScope(t *testing.T) {
	ctx := context.Background()
	db := store.NewMemory(store.Options{Default: store.Retention{TTL: 350 * time.Millisecond}})
	s, ring := setup(t, "expiry")
	save(t, db, s, ring, "12ab34cd", "SyntheticFixture42")
	tracker := &observed{Store: db}
	// A new cache on a different replica must load the active scope.
	for range 2 {
		m, _, err := New(tracker, Options{}).Load(ctx, s, ring, false)
		if err != nil {
			t.Fatal(err)
		}
		if matches, _ := m.Match("SyntheticFixture42"); len(matches) != 1 {
			t.Fatal("cold active scope was treated as empty")
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, live, err := db.Meta(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		if !live {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scope failed to expire")
		}
		time.Sleep(10 * time.Millisecond)
	}
	m, _, err := New(tracker, Options{}).Load(ctx, s, ring, false)
	if err != nil {
		t.Fatal(err)
	}
	if matches, _ := m.Match("SyntheticFixture42"); len(matches) != 0 || tracker.snapshots.Load() != 2 {
		t.Fatal("expired scope incorrectly loaded a snapshot")
	}
}
func TestOldCursorResyncRate(t *testing.T) {
	ctx := context.Background()
	s, ring := setup(t, "resync")
	db := store.NewMemory(store.Options{ChangeLimit: 1})
	watched := &observed{Store: db}
	c := New(watched, Options{ResyncInterval: time.Hour})
	save(t, db, s, ring, "12ab34cd", "SyntheticFixture42")
	if _, _, err := c.Load(ctx, s, ring, false); err != nil {
		t.Fatal(err)
	}
	for pass := range 2 {
		for i := range 2 {
			id := fmt.Sprintf("12ab3%d%dc", pass, i)
			save(t, db, s, ring, id, fmt.Sprintf("SyntheticFixture%d%d", pass, i))
		}
		_, _, err := c.Load(ctx, s, ring, false)
		if pass == 0 && err != nil {
			t.Fatalf("old cursor did not reload: %v", err)
		}
		if pass == 1 && err != store.ErrUnavailable {
			t.Fatalf("resync rate did not fail closed: %v", err)
		}
	}
	if watched.snapshots.Load() != 2 || watched.changes.Load() != 2 {
		t.Fatal("wrong resync attempt count")
	}
}
func TestQuotaEvictsLRUAndRejectsOversizedMatcher(t *testing.T) {
	ctx := context.Background()
	db := store.NewMemory(store.Options{})
	a, ring := setup(t, "a")
	b, _ := setup(t, "b")
	for _, s := range []store.Scope{a, b} {
		save(t, db, s, ring, "12ab34cd", "SyntheticFixture42")
	}
	watched := &observed{Store: db}
	c := New(watched, Options{TenantBytes: 600, TotalBytes: 600})
	for _, s := range []store.Scope{a, b, a} {
		if _, _, err := c.Load(ctx, s, ring, false); err != nil {
			t.Fatal(err)
		}
	}
	if watched.snapshots.Load() != 3 {
		t.Fatal("LRU did not reload an evicted active scope")
	}
	save(t, db, a, ring, "12ab34ce", "SyntheticFixture43")
	if _, _, err := c.Load(ctx, a, ring, false); err != store.ErrUnavailable {
		t.Fatalf("oversized matcher was not rejected: %v", err)
	}
}
