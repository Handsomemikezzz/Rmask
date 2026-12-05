package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

type releasingStore interface {
	Store
	ReleaseLease(context.Context, Scope, string) error
}

func TestReleaseLeaseKeepsOtherPins(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			limits := Options{Default: Retention{Capacity: 1}}
			var db releasingStore
			if backend == "redis" {
				client, _ := startRedis(t, t.TempDir())
				db = NewRedis(client, limits)
			} else {
				db = NewMemory(limits)
			}
			s := scopeFor(t)
			a := sample(t, s, "12ab34cd", "synthetic-lease-one")
			b := sample(t, s, "12ab34ce", "synthetic-lease-two")
			first := create(t, db, s, "lease-one", 0, time.Minute, a)
			second, err := db.Commit(ctx, s, CommitRequest{
				IdemKey: []byte("lease-two"), Epoch: first.Meta.Epoch, Reused: []string{a.ID}, LeaseTTL: time.Minute,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := db.ReleaseLease(ctx, s, first.LeaseID); err != nil {
				t.Fatal(err)
			}
			req := CommitRequest{IdemKey: []byte("next-record"), Epoch: first.Meta.Epoch, New: []Record{b}, LeaseTTL: time.Minute}
			if _, err := db.Commit(ctx, s, req); !errors.Is(err, ErrCapacity) {
				t.Fatal("releasing the first lease unpinned another active lease")
			}
			if err := db.ReleaseLease(ctx, s, second.LeaseID); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Commit(ctx, s, req); err != nil {
				t.Fatal("released lease still pinned the record")
			}
			conflict, err := db.Commit(ctx, s, CommitRequest{
				IdemKey: []byte("tombstone-collision"), Epoch: first.Meta.Epoch,
				New: []Record{sample(t, s, a.ID, "synthetic-colliding-value")}, LeaseTTL: time.Minute,
			})
			if !errors.Is(err, ErrConflict) || len(conflict.ConflictingIDs) != 1 || conflict.ConflictingIDs[0] != a.ID {
				t.Fatal("tombstone collision did not identify the candidate to retry")
			}
		})
	}
}
