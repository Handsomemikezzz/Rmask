package redisstore

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"rmask/llm/store"
	"rmask/llm/store/storetest"
)

func TestValidateRedisDeployment(t *testing.T) {
	client, _ := startRedis(t, t.TempDir())
	if err := ValidateRedis(context.Background(), client); err != nil {
		t.Fatalf("a compliant Redis was rejected: %v", err)
	}
	good := "# Server\r\nredis_version:8.0.1\r\n# Memory\r\nmaxmemory_policy:noeviction\r\n# Persistence\r\naof_enabled:1\r\n"
	if err := checkRedisInfo(good); err != nil {
		t.Fatal(err)
	}
	for name, info := range map[string]string{
		"old version":    strings.Replace(good, "8.0.1", "7.2.4", 1),
		"eviction":       strings.Replace(good, "noeviction", "allkeys-lru", 1),
		"no aof":         strings.Replace(good, "aof_enabled:1", "aof_enabled:0", 1),
		"missing fields": "redis_version:8.0.1\r\n",
		"bad version":    strings.Replace(good, "8.0.1", "eight", 1),
	} {
		if err := checkRedisInfo(info); err != ErrRedisDeployment {
			t.Errorf("%s: accepted (%v)", name, err)
		}
		if strings.Contains(ErrRedisDeployment.Error(), "127.0.0.1") {
			t.Fatal("deployment error names a host")
		}
	}
}

// Reuse-only commits must not advance the version or the change log, and
// idempotency records must be compact and short-lived.
func TestReuseCommitsAreCompact(t *testing.T) {
	ctx := context.Background()
	client, _ := startRedis(t, t.TempDir())
	backends := map[string]store.Store{"memory": store.NewMemory(store.Options{}), "redis": NewRedis(client, store.Options{})}
	for name, db := range backends {
		t.Run(name, func(t *testing.T) {
			s := storetest.ScopeFor(t)
			var recs []store.Record
			var ids []string
			for i := range 200 {
				r := storetest.Sample(t, s, fmt.Sprintf("%07dz", i), fmt.Sprintf("Synthetic-Value-%04d-x9", i))
				recs, ids = append(recs, r), append(ids, r.ID)
			}
			first := storetest.Create(t, db, s, "seed", 0, time.Second, recs...)
			set := make([]store.Mapped, len(recs))
			for i, r := range recs {
				set[i] = store.Mapped{ID: r.ID, Kind: r.Kind, BlindIndex: r.BlindIndex}
			}
			if first.Digest != store.MappingDigest(set) || first.Count != len(recs) {
				t.Fatal("commit digest does not match the committed set")
			}
			for i := range 50 {
				res, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte(fmt.Sprint("reuse-", i)), Epoch: first.Meta.Epoch,
					LeaseTTL: time.Second, Reused: ids})
				if err != nil || res.Meta != first.Meta || res.Digest != first.Digest {
					t.Fatalf("reuse-only commit changed the version or digest: %v %+v", err, res.Meta)
				}
			}
			if _, err := db.Changes(ctx, s, first.Meta.Version, 1); err != nil {
				t.Fatalf("reuse traffic filled the change log: %v", err)
			}
			if name != "redis" {
				return
			}
			authority := scopeKeys(s)[0]
			raw, err := client.HGet(ctx, authority, "o:"+store.IdempotencyKey([]byte("reuse-7"))).Result()
			if err != nil || len(raw) > 512 || strings.Contains(raw, "ciphertext") {
				t.Fatalf("idempotency record is not compact (%d bytes): %v", len(raw), err)
			}
			ttl, err := client.Do(ctx, "HPTTL", authority, "FIELDS", 1, "o:"+store.IdempotencyKey([]byte("reuse-7"))).Int64Slice()
			if err != nil || len(ttl) != 1 || ttl[0] <= 0 || ttl[0] > store.IdemRetention.Milliseconds() {
				t.Fatalf("idempotency record outlives IdemRetention: %v %v", ttl, err)
			}
			journal, err := client.HLen(ctx, scopeKeys(s)[4]).Result()
			if err != nil || journal != 1 {
				t.Fatalf("reuse traffic wrote journal entries: %d %v", journal, err)
			}
		})
	}
}

func TestCommitAcceptsManyReusedMappings(t *testing.T) {
	ctx := context.Background()
	client, _ := startRedis(t, t.TempDir())
	for name, db := range map[string]store.Store{"memory": store.NewMemory(store.Options{}), "redis": NewRedis(client, store.Options{})} {
		t.Run(name, func(t *testing.T) {
			s := storetest.ScopeFor(t)
			var ids []string
			var meta store.ScopeMeta
			for b := range 4 {
				var batch []store.Record
				for i := range store.MaxNew {
					r := storetest.Sample(t, s, fmt.Sprintf("%02d%05dz", b, i), fmt.Sprintf("Synthetic-Long-%d-%05d-q7", b, i))
					batch = append(batch, r)
					ids = append(ids, r.ID)
				}
				meta = storetest.Create(t, db, s, fmt.Sprint("batch-", b), meta.Epoch, time.Second, batch...).Meta
			}
			res, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("long"), Epoch: meta.Epoch, LeaseTTL: time.Second, Reused: ids})
			if err != nil || res.Count != len(ids) {
				t.Fatalf("a commit reusing %d mappings failed: %v", len(ids), err)
			}
			if _, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("too-many"), Epoch: meta.Epoch, LeaseTTL: time.Second,
				New: make([]store.Record, store.MaxNew+1)}); err != store.ErrInvalid {
				t.Fatalf("new mappings above MaxNew: %v", err)
			}
		})
	}
}

// Marking an already marked mapping is a no-op: no version, no change-log
// entry, and the original restored_at is kept.
func TestMarkRestoredIsIdempotent(t *testing.T) {
	ctx := context.Background()
	client, _ := startRedis(t, t.TempDir())
	for name, db := range map[string]store.Store{"memory": store.NewMemory(store.Options{}), "redis": NewRedis(client, store.Options{})} {
		t.Run(name, func(t *testing.T) {
			s := storetest.ScopeFor(t)
			a := storetest.Sample(t, s, "12ab34cd", "Synthetic-Mark-Once-9x")
			base := storetest.Create(t, db, s, "mark-seed", 0, time.Second, a).Meta
			if err := db.MarkRestored(ctx, s, []string{a.ID}); err != nil {
				t.Fatal(err)
			}
			first, _, err := db.Meta(ctx, s)
			if err != nil || first.Version != base.Version+1 {
				t.Fatalf("first mark did not advance the version: %+v -> %+v (%v)", base, first, err)
			}
			change, err := db.Changes(ctx, s, base.Version, 4)
			if err != nil || len(change.Upserts) != 1 || change.Upserts[a.ID].RestoredAt == 0 {
				t.Fatalf("first mark not in the change log: %v", err)
			}
			marked := change.Upserts[a.ID].RestoredAt
			time.Sleep(5 * time.Millisecond)
			for range 3 {
				if err := db.MarkRestored(ctx, s, []string{a.ID, a.ID}); err != nil {
					t.Fatal(err)
				}
			}
			again, _, err := db.Meta(ctx, s)
			if err != nil || again != first {
				t.Fatalf("repeated marks changed the version: %+v -> %+v", first, again)
			}
			rows, err := db.Get(ctx, s, []string{a.ID})
			if err != nil || rows[a.ID].RestoredAt != marked {
				t.Fatal("repeated marks rewrote restored_at")
			}
			if _, err := db.Changes(ctx, s, first.Version, 4); err != nil {
				t.Fatalf("repeated marks wrote change-log entries: %v", err)
			}
			if name == "redis" {
				if n, err := client.HLen(ctx, scopeKeys(s)[4]).Result(); err != nil || n != 2 {
					t.Fatalf("journal holds %d entries, want 2 (commit + first mark): %v", n, err)
				}
			}
			if err := db.MarkRestored(ctx, s, []string{a.ID, "12ab34ce"}); err != store.ErrMissing {
				t.Fatalf("an unknown id must still fail the whole call: %v", err)
			}
		})
	}
}
