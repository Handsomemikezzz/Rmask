package redisstore

import (
	"bytes"
	"context"
	"errors"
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

	"rmask/llm/store"
	"rmask/llm/store/storetest"
)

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
	storetest.WaitUntil(t, func() bool { return client.Ping(context.Background()).Err() == nil })
	return client, stop
}
func TestRedisContract(t *testing.T) {
	client, _ := startRedis(t, t.TempDir())
	storetest.Contract(t, func(o store.Options) store.Store { return NewRedis(client, o) })
}

func TestRedisAuxiliaryRecovery(t *testing.T) {
	ctx := context.Background()
	client, _ := startRedis(t, t.TempDir())
	db := NewRedis(client, store.Options{})
	s := storetest.ScopeFor(t)
	a := storetest.Sample(t, s, "12ab34cd", storetest.SeedPlain)
	first := storetest.Create(t, db, s, "first", 0, time.Second, a)
	aux := scopeKeys(s)[1:]
	if err := client.Del(ctx, aux...).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Changes(ctx, s, 0, 5); err != store.ErrCursorTooOld {
		t.Fatalf("missing journal did not request a reload: %v", err)
	}
	page, err := db.Snapshot(ctx, s, first.Meta.Version, "", 1)
	if err != nil || len(page.Records) != 1 || page.Records[0].ID != a.ID {
		t.Fatal("authority could not serve a snapshot after losing auxiliary keys")
	}
	b := storetest.Sample(t, s, "12ab34ce", "fixture-next")
	next := storetest.Create(t, db, s, "after-repair", first.Meta.Epoch, time.Second, b)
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
	db := NewRedis(client, store.Options{})
	s := storetest.ScopeFor(t)
	a := storetest.Sample(t, s, "12ab34cd", storetest.SeedPlain)
	first := storetest.Create(t, db, s, "write-before-restart", 0, 5*time.Second, a)
	index, owner := storetest.OwnerFor(s)
	if err := db.PutResponseOwner(ctx, s.Tenant, index, owner, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkRestored(ctx, s, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	stop()
	if _, _, err := db.Meta(ctx, s); err != store.ErrUnavailable {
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
		if bytes.Contains(raw, []byte(storetest.SeedPlain)) || bytes.Contains(raw, []byte(storetest.SeedPrincipal)) {
			return errors.New("plaintext persisted in Redis AOF")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	client, _ = startRedis(t, dir)
	db = NewRedis(client, store.Options{})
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
		if strings.Contains(raw, storetest.SeedPlain) || strings.Contains(raw, storetest.SeedPrincipal) {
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
