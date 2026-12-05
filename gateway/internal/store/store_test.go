package store

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"rmask/core/engine"
	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/keys"
)

const seedPlain = "synthetic-Fixtur3-credential"
const seedPrincipal = "synthetic-person@example.test"

func scopeFor(t *testing.T) Scope {
	t.Helper()
	s, err := authn.ComputeScopeID(keys.Key{42}, t.Name(), "")
	if err != nil {
		t.Fatal(err)
	}
	return Scope{Tenant: "test-tenant", ID: s}
}
func sample(t *testing.T, s Scope, id, value string) Record {
	t.Helper()
	ring, err := keys.NewTenantKeys(s.Tenant, keys.Key{24}, map[uint32]keys.Key{1: {77}})
	if err != nil {
		t.Fatal(err)
	}
	blind := keys.BlindIndex(ring.ScopeIndexHMACKey(s.ID), value)
	rec := Record{ID: id, Kind: "PASSWORD", BlindIndex: hex.EncodeToString(blind[:])}
	rec.Encrypted, err = ring.Encrypt(s.ID, rec.Placeholder(), rec.Kind, value)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}
func ownerFor(s Scope) (string, Owner) {
	k := keys.Key{12}
	return keys.ResponseIndex(k, "resp_synthetic"), Owner{PrincipalIndex: keys.PrincipalIndex(k, seedPrincipal),
		ScopeID: s.ID, UpstreamRoute: "primary"}
}

func create(t *testing.T, db Store, s Scope, id string, epoch uint64, lease time.Duration, new ...Record) CommitResult {
	t.Helper()
	out, err := db.Commit(context.Background(), s, CommitRequest{IdemKey: []byte(id), Epoch: epoch, LeaseTTL: lease, New: new})
	if err != nil {
		t.Fatalf("commit %s failed: %v", id, err)
	}
	return out
}

func waitUntil(t *testing.T, check func() bool) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(end) {
			t.Fatal("condition did not settle before deadline")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func contract(t *testing.T, newStore func(Options) Store) {
	ctx := context.Background()
	t.Run("concurrent-unique-and-idempotent", func(t *testing.T) {
		s := scopeFor(t)
		db := newStore(Options{})
		first := create(t, db, s, "setup", 0, time.Second)
		a := sample(t, s, "12ab34cd", seedPlain)
		b := sample(t, s, "12ab34ce", seedPlain)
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
				_, err := db.Commit(ctx, s, CommitRequest{IdemKey: []byte(fmt.Sprint(i)), Epoch: first.Meta.Epoch,
					New: []Record{r}, LeaseTTL: time.Second})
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
			case errors.Is(err, ErrConflict):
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
		req := CommitRequest{IdemKey: []byte("ack-lost"), Epoch: epoch, LeaseTTL: time.Second, Reused: []string{matches[a.BlindIndex]}}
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
		s := scopeFor(t)
		db := newStore(Options{})
		base := create(t, db, s, "base", 0, time.Second)
		a := sample(t, s, "12ab34cd", seedPlain)
		b := sample(t, s, "12ab34ce", seedPlain)
		for _, c := range []CommitRequest{
			{IdemKey: []byte("missing"), Epoch: base.Meta.Epoch, LeaseTTL: time.Second, Reused: []string{"12ab3ccd"}, New: []Record{a}},
			{IdemKey: []byte("collision"), Epoch: base.Meta.Epoch, LeaseTTL: time.Second, New: []Record{a, b}},
			{IdemKey: []byte("epoch"), Epoch: base.Meta.Epoch + 1, LeaseTTL: time.Second, New: []Record{a}},
		} {
			if _, err := db.Commit(ctx, s, c); err != ErrMissing && err != ErrConflict && err != ErrEpoch {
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
		db := newStore(Options{Default: Retention{Capacity: 2}})
		s := scopeFor(t)
		a := sample(t, s, "12ab34cd", seedPlain)
		b := sample(t, s, "12ab34ce", "fixture-B")
		c := sample(t, s, "12ab34cf", "fixture-C")
		x := create(t, db, s, "a", 0, 20*time.Second, a)
		y := create(t, db, s, "b", x.Meta.Epoch, 200*time.Millisecond, b)
		if err := db.RenewLease(ctx, s, x.LeaseID, 25*time.Second); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Commit(ctx, s, CommitRequest{IdemKey: []byte("full"), Epoch: x.Meta.Epoch, LeaseTTL: time.Second, New: []Record{c}}); err != ErrCapacity {
			t.Fatalf("leased capacity should reject new writes: %v", err)
		}
		time.Sleep(250 * time.Millisecond)
		if err := db.RenewLease(ctx, s, y.LeaseID, time.Second); err != ErrMissing {
			t.Fatalf("expired lease renewal: %v", err)
		}
		create(t, db, s, "c", x.Meta.Epoch, 80*time.Millisecond, c)
		rec, err := db.Get(ctx, s, []string{a.ID, b.ID, c.ID})
		if err != nil || len(rec) != 2 || rec[a.ID].ID != a.ID || rec[c.ID].ID != c.ID {
			t.Fatal("eviction did not protect the lease")
		}
		wrong := sample(t, s, b.ID, "another-value")
		if _, err := db.Commit(ctx, s, CommitRequest{IdemKey: []byte("wrong"), Epoch: x.Meta.Epoch, LeaseTTL: time.Second, New: []Record{wrong}}); err != ErrConflict {
			t.Fatalf("tombstone accepted another value: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
		create(t, db, s, "correct", x.Meta.Epoch, time.Second, b)
	})
	t.Run("markers-pagination-changes-and-owner", func(t *testing.T) {
		s := scopeFor(t)
		db := newStore(Options{ChangeLimit: 1})
		a := sample(t, s, "12ab34cd", seedPlain)
		b := sample(t, s, "12ab34ce", "fixture-B")
		res := create(t, db, s, "one", 0, time.Second, a, b)
		page, err := db.Snapshot(ctx, s, res.Meta.Version, "", 1)
		if err != nil || len(page.Records) != 1 || page.Records[0].ID != a.ID || page.NextCursor != a.ID {
			t.Fatalf("first page: %v %+v", err, page.Meta)
		}
		page, err = db.Snapshot(ctx, s, res.Meta.Version, page.NextCursor, 1)
		if err != nil || len(page.Records) != 1 || page.Records[0].ID != b.ID || page.NextCursor != "" {
			t.Fatal("second page is incorrect")
		}
		if err := db.MarkRestored(ctx, s, []string{a.ID, "12ab34cf"}); err != ErrMissing {
			t.Fatalf("marker prevalidation: %v", err)
		}
		if err := db.MarkRestored(ctx, s, []string{a.ID}); err != nil {
			t.Fatal(err)
		}
		change, err := db.Changes(ctx, s, res.Meta.Version, 4)
		if err != nil || len(change.Upserts) != 1 || change.Upserts[a.ID].RestoredAt == 0 {
			t.Fatalf("restore marker not in the journal: %v", err)
		}
		if _, err := db.Snapshot(ctx, s, res.Meta.Version, "", 1); err != ErrEpoch {
			t.Fatalf("stale snapshot: %v", err)
		}
		if err := db.MarkRestored(ctx, s, []string{b.ID}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Changes(ctx, s, res.Meta.Version, 4); err != ErrCursorTooOld {
			t.Fatalf("old cursor: %v", err)
		}
		index, owner := ownerFor(s)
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
		if err := db.PutResponseOwner(ctx, s.Tenant, index, owner, time.Minute); err != ErrConflict {
			t.Fatalf("owner overwrite: %v", err)
		}
	})
	t.Run("expiry-and-epoch-recreation", func(t *testing.T) {
		s := scopeFor(t)
		db := newStore(Options{Default: Retention{Capacity: 2, TTL: 150 * time.Millisecond, ReplayTTL: time.Second}})
		a := sample(t, s, "12ab34cd", seedPlain)
		x := create(t, db, s, "before", 0, 20*time.Millisecond, a)
		waitUntil(t, func() bool {
			_, ok, err := db.Meta(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			return !ok
		})
		wrong := sample(t, s, a.ID, "another-value")
		if _, err := db.Commit(ctx, s, CommitRequest{IdemKey: []byte("different"), LeaseTTL: time.Second, New: []Record{wrong}}); err != ErrConflict {
			t.Fatalf("expiry lost the replay tombstone: %v", err)
		}
		fresh := create(t, db, s, "same", 0, time.Second, a)
		if fresh.Meta.Epoch <= x.Meta.Epoch {
			t.Fatal("scope recreation did not advance epoch")
		}
	})
	t.Run("idempotency-expires-in-a-hot-scope", func(t *testing.T) {
		s := scopeFor(t)
		db := newStore(Options{Default: Retention{TTL: 150 * time.Millisecond}})
		original := create(t, db, s, "short", 0, 20*time.Millisecond)
		keep := create(t, db, s, "keep-live", original.Meta.Epoch, 5*time.Second)
		waitUntil(t, func() bool {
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
		s := scopeFor(t)
		db := newStore(Options{})
		c, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := db.Meta(c, s); err != ErrUnavailable {
			t.Fatalf("cancelled store operation: %v", err)
		}
	})
}

func TestMemoryContract(t *testing.T) {
	contract(t, func(o Options) Store { return NewMemory(o) })
}

func startRedis(t *testing.T, dir string) (*redis.Client, func()) {
	t.Helper()
	bin := "/opt/homebrew/bin/redis-server"
	if _, err := os.Stat(bin); err != nil {
		bin, err = exec.LookPath("redis-server")
		if err != nil {
			t.Skip("redis-server executable is required for the Redis contract")
		}
	}
	socket := filepath.Join(dir, "r")
	cmd := exec.Command(bin, "--port", "0", "--bind", "127.0.0.1", "--dir", dir, "--save", "", "--appendonly", "yes", "--maxmemory-policy", "noeviction",
		"--appendfsync", "always", "--unixsocket", socket, "--unixsocketperm", "700")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	client := redis.NewClient(&redis.Options{Network: "unix", Addr: socket, DialTimeout: 100 * time.Millisecond,
		ReadTimeout: time.Second, WriteTimeout: time.Second, MaxRetries: -1})
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Redis process exited: %v", err)
				}
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-done
				t.Error("Redis did not exit after SIGTERM")
			}
		})
	}
	t.Cleanup(func() { stop(); _ = client.Close() })
	waitUntil(t, func() bool { return client.Ping(context.Background()).Err() == nil })
	return client, stop
}
func TestRedisContract(t *testing.T) {
	client, _ := startRedis(t, t.TempDir())
	contract(t, func(o Options) Store { return NewRedis(client, o) })
}

func TestRedisAuxiliaryRecovery(t *testing.T) {
	ctx := context.Background()
	client, _ := startRedis(t, t.TempDir())
	db := NewRedis(client, Options{})
	s := scopeFor(t)
	a := sample(t, s, "12ab34cd", seedPlain)
	first := create(t, db, s, "first", 0, time.Second, a)
	aux := scopeKeys(s)[1:]
	if err := client.Del(ctx, aux...).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Changes(ctx, s, 0, 5); err != ErrCursorTooOld {
		t.Fatalf("missing journal did not request a reload: %v", err)
	}
	page, err := db.Snapshot(ctx, s, first.Meta.Version, "", 1)
	if err != nil || len(page.Records) != 1 || page.Records[0].ID != a.ID {
		t.Fatal("authority could not serve a snapshot after losing auxiliary keys")
	}
	b := sample(t, s, "12ab34ce", "fixture-next")
	next := create(t, db, s, "after-repair", first.Meta.Epoch, time.Second, b)
	changes, err := db.Changes(ctx, s, first.Meta.Version, 5)
	if err != nil || changes.Meta != next.Meta || changes.Upserts[b.ID].ID != b.ID {
		t.Fatalf("changes did not resume after rebuild: %v", err)
	}
	if n, err := client.ZCard(ctx, scopeKeys(s)[1]).Result(); err != nil || n != 2 {
		t.Fatalf("LRU was not rebuilt: count %d, %v", n, err)
	}
}

func TestRedisRestartAndRawPrivacy(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, stop := startRedis(t, dir)
	db := NewRedis(client, Options{})
	s := scopeFor(t)
	a := sample(t, s, "12ab34cd", seedPlain)
	first := create(t, db, s, "write-before-restart", 0, 5*time.Second, a)
	index, owner := ownerFor(s)
	if err := db.PutResponseOwner(ctx, s.Tenant, index, owner, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkRestored(ctx, s, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	stop()
	if _, _, err := db.Meta(ctx, s); err != ErrUnavailable {
		t.Fatalf("failed backend should return unavailable: %v", err)
	}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte(seedPlain)) || bytes.Contains(raw, []byte(seedPrincipal)) {
			return errors.New("plaintext persisted in Redis AOF")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	client, _ = startRedis(t, dir)
	db = NewRedis(client, Options{})
	persisted, err := db.Get(ctx, s, []string{a.ID})
	if err != nil || persisted[a.ID].RestoredAt == 0 || !bytes.Equal(persisted[a.ID].Encrypted.Ciphertext, a.Encrypted.Ciphertext) {
		t.Fatal("mapping or marker did not survive AOF recovery")
	}
	if got, ok, err := db.GetResponseOwner(ctx, s.Tenant, index); err != nil || !ok || got != owner {
		t.Fatal("owner did not survive AOF recovery")
	}
	if got, ok, err := db.CheckCommit(ctx, s, []byte("write-before-restart")); err != nil || !ok || !reflect.DeepEqual(got, first) {
		t.Fatal("idempotent result did not survive AOF recovery")
	}
	all, err := client.Keys(ctx, "*").Result()
	if err != nil {
		t.Fatal(err)
	}
	check := func(raw string) {
		t.Helper()
		if strings.Contains(raw, seedPlain) || strings.Contains(raw, seedPrincipal) {
			t.Fatal("plaintext found in Redis key or raw value")
		}
	}
	for _, k := range all {
		check(k)
		typ, err := client.Type(ctx, k).Result()
		if err != nil {
			t.Fatal(err)
		}
		switch typ {
		case "hash":
			m, err := client.HGetAll(ctx, k).Result()
			if err != nil {
				t.Fatal(err)
			}
			for f, v := range m {
				check(f)
				check(v)
			}
		case "string":
			v, err := client.Get(ctx, k).Result()
			if err != nil {
				t.Fatal(err)
			}
			check(v)
		case "zset":
			vals, err := client.ZRange(ctx, k, 0, -1).Result()
			if err != nil {
				t.Fatal(err)
			}
			for _, v := range vals {
				check(v)
			}
		default:
			t.Fatalf("unexpected Redis key type %q", typ)
		}
	}
}
