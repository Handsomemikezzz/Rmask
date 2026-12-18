package filestore

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"rmask/llm/store"
	"rmask/llm/store/storetest"
)

var testKey = &[32]byte{9, 9, 9}

func open(t *testing.T, dir string, o Options) *Store {
	t.Helper()
	s, err := Open(dir, o)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestFileStoreContract(t *testing.T) {
	for name, compact := range map[string]int64{"default": 0, "compacting": 1} {
		t.Run(name, func(t *testing.T) {
			storetest.Contract(t, func(o store.Options) store.Store {
				return open(t, t.TempDir(), Options{Store: o, SentKey: testKey, CompactBytes: compact})
			})
		})
	}
}

func TestFileStoreSentContract(t *testing.T) {
	storetest.SentContract(t, func(o store.Options) store.SentStore {
		return open(t, t.TempDir(), Options{Store: o, SentKey: testKey})
	})
}

type fixture struct {
	scope      store.Scope
	ownerIndex string
	owner      store.Owner
	ids        []string
}

// populate commits, evicts, marks and binds an owner, so a reopened store
// has every kind of durable state to reproduce.
func populate(t *testing.T, db store.Store) fixture {
	t.Helper()
	ctx := context.Background()
	s := storetest.ScopeFor(t)
	a := storetest.Sample(t, s, "12ab34cd", "first-"+storetest.SeedPlain)
	b := storetest.Sample(t, s, "12ab34ce", "second-"+storetest.SeedPlain)
	c := storetest.Sample(t, s, "12ab34cf", "third-"+storetest.SeedPlain)
	first := storetest.Create(t, db, s, "one", 0, time.Millisecond, a, b)
	time.Sleep(5 * time.Millisecond)
	if _, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte("reuse"), Epoch: first.Meta.Epoch, Reused: []string{a.ID},
		LeaseTTL: time.Minute}); err != nil {
		t.Fatal(err)
	}
	storetest.Create(t, db, s, "evict", first.Meta.Epoch, time.Minute, c) // capacity 2: evicts b
	if err := db.MarkRestored(ctx, s, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	index, owner := storetest.OwnerFor(s)
	if err := db.PutResponseOwner(ctx, s.Tenant, index, owner, time.Minute); err != nil {
		t.Fatal(err)
	}
	return fixture{s, index, owner, []string{a.ID, b.ID, c.ID}}
}

func snapshot(t *testing.T, db store.Store, f fixture) (store.ScopeMeta, map[string]store.Record, store.Owner) {
	t.Helper()
	ctx := context.Background()
	meta, ok, err := db.Meta(ctx, f.scope)
	if err != nil || !ok {
		t.Fatal("scope missing")
	}
	records, err := db.Get(ctx, f.scope, f.ids)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := db.GetResponseOwner(ctx, f.scope.Tenant, f.ownerIndex)
	if err != nil {
		t.Fatal(err)
	}
	return meta, records, owner
}

var small = store.Options{Default: store.Retention{Capacity: 2}}

func TestReopenReproducesState(t *testing.T) {
	for name, compact := range map[string]int64{"journal": 0, "compacted": 1} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			db, err := Open(dir, Options{Store: small, CompactBytes: compact})
			if err != nil {
				t.Fatal(err)
			}
			f := populate(t, db)
			meta, records, owner := snapshot(t, db, f)
			if len(records) != 2 || records[f.ids[0]].RestoredAt == 0 || owner != f.owner {
				t.Fatal("unexpected fixture state")
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			again := open(t, dir, Options{Store: small})
			gotMeta, gotRecords, gotOwner := snapshot(t, again, f)
			if gotMeta != meta || !reflect.DeepEqual(gotRecords, records) || gotOwner != owner {
				t.Fatal("reopened store differs")
			}
			// The tombstone of the evicted mapping survived.
			other := storetest.Sample(t, f.scope, f.ids[1], "different-value")
			if _, err := again.Commit(context.Background(), f.scope, store.CommitRequest{IdemKey: []byte("x"), Epoch: meta.Epoch,
				New: []store.Record{other}, LeaseTTL: time.Second}); !errors.Is(err, store.ErrConflict) {
				t.Fatalf("evicted id was reissued after reopen: %v", err)
			}
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if e.Name() != JournalFile {
					t.Fatalf("unexpected file left behind: %s", e.Name())
				}
			}
		})
	}
}

// A commit is in the journal when Commit returns, before Close: another
// replay of the directory (as after a crash) sees it.
func TestCommitIsWrittenBeforeReturn(t *testing.T) {
	dir := t.TempDir()
	db := open(t, dir, Options{})
	s := storetest.ScopeFor(t)
	a := storetest.Sample(t, s, "12ab34cd", storetest.SeedPlain)
	storetest.Create(t, db, s, "one", 0, time.Minute, a)
	crashed := open(t, dir, Options{})
	if got, err := crashed.Get(context.Background(), s, []string{a.ID}); err != nil || len(got) != 1 {
		t.Fatal("a returned commit was not in the journal")
	}
}

func journalBytes(t *testing.T, dir string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestTornTailIsTruncated(t *testing.T) {
	header := func(length uint32) []byte {
		return binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, length), 7)
	}
	tails := map[string][]byte{
		"cut-header":        {0, 0, 0},
		"cut-payload":       append(header(200), []byte(`{"scope":`)...),
		"bad-checksum-last": append(header(4), []byte(`{"a"`)...),
		"zero-filled":       append(append(header(4), []byte(`{"a"`)...), make([]byte, 4096)...),
		"zeros-only":        make([]byte, 512),
		"huge-length":       header(1 << 31),
	}
	for name, tail := range tails {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			db, err := Open(dir, Options{Store: small})
			if err != nil {
				t.Fatal(err)
			}
			f := populate(t, db)
			meta, records, _ := snapshot(t, db, f)
			_ = db.Close()
			good := journalBytes(t, dir)
			if err := os.WriteFile(filepath.Join(dir, JournalFile), append(bytes.Clone(good), tail...), 0o600); err != nil {
				t.Fatal(err)
			}
			again, err := Open(dir, Options{Store: small})
			if err != nil {
				t.Fatalf("torn tail refused: %v", err)
			}
			gotMeta, gotRecords, _ := snapshot(t, again, f)
			if gotMeta != meta || !reflect.DeepEqual(gotRecords, records) {
				t.Fatal("state lost with the torn tail")
			}
			if !bytes.Equal(journalBytes(t, dir), good) {
				t.Fatal("torn tail was not truncated to the last good record")
			}
			// New writes append after the good records and replay again.
			d := storetest.Sample(t, f.scope, "12ab34cg", "fourth-value")
			storetest.Create(t, again, f.scope, "after", meta.Epoch, time.Minute, d)
			_ = again.Close()
			third := open(t, dir, Options{Store: small})
			if got, _ := third.Get(context.Background(), f.scope, []string{d.ID}); len(got) != 1 {
				t.Fatal("write after truncation was lost")
			}
		})
	}
}

func TestDamageRefusesAndLeavesFile(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir, Options{Store: small})
	if err != nil {
		t.Fatal(err)
	}
	populate(t, db)
	_ = db.Close()
	good := journalBytes(t, dir)
	cases := map[string][]byte{
		"magic":       append([]byte("XXXXXXX\n"), good[8:]...),
		"middle-byte": func() []byte { b := bytes.Clone(good); b[len(journalMagic)+20] ^= 0x55; return b }(),
	}
	// A record that checks out but does not apply is damage, not a torn tail.
	bogus, err := encodeRecord(store.Mutation{Scope: &store.ScopeMutation{Scope: store.Scope{Tenant: "t", ID: "bad"}}})
	if err != nil {
		t.Fatal(err)
	}
	cases["unappliable"] = append(bytes.Clone(good), bogus...)
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, JournalFile)
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(dir, Options{Store: small}); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("damaged journal opened: %v", err)
			}
			if !bytes.Equal(journalBytes(t, dir), content) {
				t.Fatal("damaged journal was modified")
			}
		})
	}
}

func TestCompactionBoundsJournal(t *testing.T) {
	dir := t.TempDir()
	db := open(t, dir, Options{CompactBytes: 4 << 10})
	s := storetest.ScopeFor(t)
	a := storetest.Sample(t, s, "12ab34cd", storetest.SeedPlain)
	first := storetest.Create(t, db, s, "one", 0, time.Minute, a)
	ctx := context.Background()
	for i := range 400 {
		if _, err := db.Commit(ctx, s, store.CommitRequest{IdemKey: []byte{byte(i), byte(i >> 8), 1}, Epoch: first.Meta.Epoch,
			Reused: []string{a.ID}, LeaseTTL: time.Minute}); err != nil {
			t.Fatal(err)
		}
		if err := db.RenewLease(ctx, s, first.LeaseID, time.Duration(i+2)*time.Hour*24*30); err != nil {
			t.Fatal(err)
		}
	}
	if size := int64(len(journalBytes(t, dir))); size > 16<<10 {
		t.Fatalf("journal grew to %d bytes despite compaction", size)
	}
	meta, _, _ := db.Meta(ctx, s)
	_ = db.Close()
	again := open(t, dir, Options{})
	if got, _, _ := again.Meta(ctx, s); got != meta {
		t.Fatal("compacted journal lost the scope meta")
	}
	if got, _ := again.Get(ctx, s, []string{a.ID}); len(got) != 1 {
		t.Fatal("compacted journal lost a mapping")
	}
}

func TestSentMemoPersistsEncrypted(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s := storetest.ScopeFor(t)
	value := []byte("memo-entry-" + storetest.SeedPlain)
	db, err := Open(dir, Options{SentKey: testKey})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PutSent(ctx, s, map[string][]byte{storetest.SentKey(0): value}); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	raw, err := os.ReadFile(filepath.Join(dir, SentFile))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, value) || bytes.Contains(raw, []byte(storetest.SentKey(0))) || !bytes.HasPrefix(raw, []byte(sentMagic)) {
		t.Fatal("memo file is not encrypted")
	}
	again := open(t, dir, Options{SentKey: testKey})
	if got, _ := again.GetSent(ctx, s, []string{storetest.SentKey(0)}); !bytes.Equal(got[storetest.SentKey(0)].Value, value) {
		t.Fatal("memo was not restored")
	}
	_ = again.Close()
	wrong := open(t, dir, Options{SentKey: &[32]byte{1}})
	if got, _ := wrong.GetSent(ctx, s, []string{storetest.SentKey(0)}); len(got) != 0 {
		t.Fatal("memo opened with the wrong key")
	}
}

func TestWriteFailureFailsClosed(t *testing.T) {
	ctx := context.Background()
	db := open(t, t.TempDir(), Options{})
	s := storetest.ScopeFor(t)
	a := storetest.Sample(t, s, "12ab34cd", storetest.SeedPlain)
	first := storetest.Create(t, db, s, "one", 0, time.Minute, a)
	db.mu.Lock()
	_ = db.file.Close() // the next write fails
	db.mu.Unlock()
	b := storetest.Sample(t, s, "12ab34ce", "second")
	req := store.CommitRequest{IdemKey: []byte("two"), Epoch: first.Meta.Epoch, New: []store.Record{b}, LeaseTTL: time.Minute}
	if _, err := db.Commit(ctx, s, req); !errors.Is(err, store.ErrUnavailable) {
		t.Fatalf("commit after a failed write returned %v", err)
	}
	if _, _, err := db.CheckCommit(ctx, s, req.IdemKey); err == nil {
		t.Fatal("an unwritten commit could be confirmed")
	}
	if got, err := db.Get(ctx, s, []string{a.ID}); err != nil || len(got) != 1 {
		t.Fatal("reads stopped for requests in flight")
	}
}

func TestJournalHoldsNoPlaintext(t *testing.T) {
	dir := t.TempDir()
	db := open(t, dir, Options{Store: small, SentKey: testKey})
	populate(t, db)
	_ = db.Close()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		raw, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if strings.Contains(string(raw), storetest.SeedPlain) || strings.Contains(string(raw), storetest.SeedPrincipal) {
			t.Fatalf("%s holds a plaintext value", e.Name())
		}
	}
}
