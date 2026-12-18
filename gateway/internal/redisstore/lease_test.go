package redisstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"rmask/llm/store"
	"rmask/llm/store/storetest"
)

type releasingStore interface {
	store.Store
	ReleaseLease(context.Context, store.Scope, string) error
}

func TestReleaseLeaseKeepsOtherPins(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			limits := store.Options{Default: store.Retention{Capacity: 1}}
			var db releasingStore
			if backend == "redis" {
				client, _ := startRedis(t, t.TempDir())
				db = NewRedis(client, limits)
			} else {
				db = store.NewMemory(limits)
			}
			s := storetest.ScopeFor(t)
			a := storetest.Sample(t, s, "12ab34cd", "synthetic-lease-one")
			b := storetest.Sample(t, s, "12ab34ce", "synthetic-lease-two")
			first := storetest.Create(t, db, s, "lease-one", 0, time.Minute, a)
			second, err := db.Commit(ctx, s, store.CommitRequest{
				IdemKey: []byte("lease-two"), Epoch: first.Meta.Epoch, Reused: []string{a.ID}, LeaseTTL: time.Minute,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.ReleaseLease(ctx, s, first.LeaseID); err != nil {
				t.Fatal(err)
			}
			req := store.CommitRequest{IdemKey: []byte("next-record"), Epoch: first.Meta.Epoch, New: []store.Record{b}, LeaseTTL: time.Minute}
			if _, err := db.Commit(ctx, s, req); !errors.Is(err, store.ErrCapacity) {
				t.Fatal("releasing the first lease unpinned another active lease")
			}
			if err := db.ReleaseLease(ctx, s, second.LeaseID); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Commit(ctx, s, req); err != nil {
				t.Fatal("released lease still pinned the record")
			}
			conflict, err := db.Commit(ctx, s, store.CommitRequest{
				IdemKey: []byte("tombstone-collision"), Epoch: first.Meta.Epoch,
				New: []store.Record{storetest.Sample(t, s, a.ID, "synthetic-colliding-value")}, LeaseTTL: time.Minute,
			})
			if !errors.Is(err, store.ErrConflict) || len(conflict.ConflictingIDs) != 1 || conflict.ConflictingIDs[0] != a.ID {
				t.Fatal("tombstone collision did not identify the candidate to retry")
			}
		})
	}
}
