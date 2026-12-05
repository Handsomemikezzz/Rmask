package known

import (
	"context"
	"fmt"
	"testing"
	"time"

	"rmask/gateway/internal/store"
)

// A small change must reuse the base index (O(changes)), and only a large
// delta may trigger a rebuild. Reuse-only commits must not invalidate it.
func TestDeltaReusesBaseIndex(t *testing.T) {
	ctx := context.Background()
	db := store.NewMemory(store.Options{})
	s, ring := setup(t, "delta")
	for i := range 600 {
		save(t, db, s, ring, fmt.Sprintf("%07dz", i), fmt.Sprintf("Synthetic-Delta-%04d-x9", i))
	}
	c := New(db, Options{})
	first, meta, err := c.Load(ctx, s, ring, false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("reuse"), Epoch: meta.Epoch, LeaseTTL: time.Second,
		Reused: []string{"0000000z"}})
	if err != nil || res.Meta != meta {
		t.Fatalf("reuse-only commit changed the version: %v", err)
	}
	again, _, err := c.Load(ctx, s, ring, false)
	if err != nil || again.index != first.index {
		t.Fatal("a reuse-only commit invalidated the matcher")
	}
	save(t, db, s, ring, "1111111z", "Synthetic-Delta-new-value-x9")
	next, _, err := c.Load(ctx, s, ring, false)
	if err != nil {
		t.Fatal(err)
	}
	if next.index.index != first.index.index || len(next.index.delta.entries) != 1 {
		t.Fatal("a single new mapping rebuilt the base index")
	}
	matches, err := next.Match("x Synthetic-Delta-new-value-x9 and Synthetic-Delta-0007-x9 y")
	if err != nil || len(matches) != 2 {
		t.Fatalf("base and delta matches: %d %v", len(matches), err)
	}
}

// The rolling hash kept in memory is keyed per scope: the same value has
// unrelated resident hashes in two scopes.
func TestRollingHashIsScopeKeyed(t *testing.T) {
	ctx := context.Background()
	db := store.NewMemory(store.Options{})
	value := "Synthetic-Rolling-x9"
	var rolls []uint64
	for _, session := range []string{"one", "two"} {
		s, ring := setup(t, session)
		save(t, db, s, ring, "12ab34cd", value)
		c := New(db, Options{})
		m, _, err := c.Load(ctx, s, ring, false)
		if err != nil {
			t.Fatal(err)
		}
		rolls = append(rolls, m.index.entries["12ab34cd"].roll)
		if rollingBase(m.key) == 1099511628211 {
			t.Fatal("the rolling base is the public constant")
		}
	}
	if rolls[0] == rolls[1] {
		t.Fatal("resident rolling hashes are not scope keyed")
	}
}
