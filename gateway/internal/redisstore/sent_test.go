package redisstore

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"rmask/llm/keys"
	"rmask/llm/store"
	"rmask/llm/store/storetest"
)

func TestRedisSentContract(t *testing.T) {
	client, _ := startRedis(t, t.TempDir())
	storetest.SentContract(t, func(o store.Options) store.SentStore { return NewRedis(client, o) })
}

func TestRedisSentFailureAndRawPrivacy(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, stop := startRedis(t, dir)
	db := NewRedis(client, store.Options{})
	s := storetest.ScopeFor(t)
	k := keys.SentTextKey(keys.Key{9}, "primary", "content", storetest.SeedPlain)
	if err := db.PutSent(ctx, s, map[string][]byte{k: []byte("opaque")}); err != nil {
		t.Fatal(err)
	}
	all, err := client.Keys(ctx, "rmask:sent:*").Result()
	if err != nil || len(all) != 1 || !strings.Contains(all[0], "{"+s.Tenant+":"+s.ID+"}") {
		t.Fatalf("memo key does not carry the scope hash tag: %v %v", all, err)
	}
	stop()
	if _, err := db.GetSent(ctx, s, []string{k}); err != store.ErrUnavailable {
		t.Fatalf("memo read on a stopped Redis: %v", err)
	}
	if err := db.PutSent(ctx, s, map[string][]byte{k: []byte("x")}); err != store.ErrUnavailable {
		t.Fatalf("memo write on a stopped Redis: %v", err)
	}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err == nil && bytes.Contains(raw, []byte(storetest.SeedPlain)) {
			t.Error("memo persisted plaintext")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
