package vault

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"rmask/core/engine"
)

var testKey = StaticKey(bytes.Repeat([]byte{7}, 32))

func open(t *testing.T, path string) *Vault {
	t.Helper()
	v, err := Open(path, testKey)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return v
}

func entries(n int, tag string) []New {
	out := make([]New, n)
	for i := range out {
		out[i] = New{Placeholder: fmt.Sprintf("RMASK_SECRET_%s%04d", tag, i), Value: fmt.Sprintf("value-%s-%d", tag, i), Kind: "SECRET"}
	}
	return out
}

// clock makes each commit a moment later than the one before.
func clock(v *Vault) {
	t0 := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	n := 0
	v.now = func() time.Time { n++; return t0.Add(time.Duration(n) * time.Second) }
}

func TestRestartRestores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.bin")
	v := open(t, path)
	m := v
	a, err := engine.Analyze("DB_PASSWORD=Sup3rS3cret!\nOPENAI_API_KEY=sk-proj-Qm7vT2xLk9RbW4nZpE6sJc8YhD3fGa5uKiN1oVr0", engine.Options{}, m)
	if err != nil {
		t.Fatal(err)
	}
	var add []New
	for _, it := range a.Selected() {
		add = append(add, New{Placeholder: it.Placeholder, Value: it.Value, Kind: it.Kind, Field: it.Field, Hint: it.Hint})
	}
	if _, err := v.Commit(add, nil); err != nil {
		t.Fatal(err)
	}

	// a new process: a new Vault over the same file and key
	w := open(t, path)
	r := engine.Restore(a.Output, w)
	if r.Output != "DB_PASSWORD=Sup3rS3cret!\nOPENAI_API_KEY=sk-proj-Qm7vT2xLk9RbW4nZpE6sJc8YhD3fGa5uKiN1oVr0" || len(r.Problems) != 0 {
		t.Fatalf("restore after reopen: %+v", r)
	}
}

func TestFileHoldsNoPlaintext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.bin")
	v := open(t, path)
	if _, err := v.Commit([]New{{Placeholder: "RMASK_PASSWORD_abcdefgh", Value: "Sup3rS3cret!", Kind: "PASSWORD", Field: "DB_PASSWORD"}}, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Sup3rS3cret!", "DB_PASSWORD", "RMASK_PASSWORD"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Errorf("vault file contains %q in the clear", s)
		}
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("vault file mode %v, want 0600", st.Mode().Perm())
	}
}

func TestWrongKeyLeavesFileAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.bin")
	v := open(t, path)
	v.Commit(entries(3, "a"), nil)
	before, _ := os.ReadFile(path)
	if _, err := Open(path, StaticKey(bytes.Repeat([]byte{8}, 32))); !errors.Is(err, ErrUndecryptable) {
		t.Fatalf("want ErrUndecryptable, got %v", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("an undecryptable vault was modified")
	}
	if _, err := Open(path, StaticKey([]byte("short"))); !errors.Is(err, ErrBadKey) {
		t.Fatalf("want ErrBadKey, got %v", err)
	}
}

func TestRetentionSparesLatestBatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.bin")
	v := open(t, path)
	clock(v)
	if _, err := v.SetLimit(30); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Commit(entries(25, "a"), nil); err != nil {
		t.Fatal(err)
	}
	res, err := v.Commit(entries(10, "b"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Len() != 30 || len(res.Evicted) != 5 {
		t.Fatalf("len %d evicted %d", v.Len(), len(res.Evicted))
	}
	// one mask larger than the limit is kept whole
	res, err = v.Commit(entries(40, "c"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Len() != 40 || res.Added != 40 {
		t.Fatalf("a batch over the limit lost entries: len %d", v.Len())
	}
	for _, n := range entries(40, "c") {
		if _, ok := v.ValueOf(n.Placeholder); !ok {
			t.Fatalf("latest batch entry %s evicted", n.Placeholder)
		}
	}
	// and survives a reopen as the latest batch
	w := open(t, path)
	for _, s := range w.List() {
		if !s.Latest {
			t.Fatalf("%s should be in the latest batch", s.Placeholder)
		}
	}
}

func TestReuseRefreshes(t *testing.T) {
	v := open(t, filepath.Join(t.TempDir(), "vault.bin"))
	clock(v)
	if _, err := v.SetLimit(30); err != nil {
		t.Fatal(err)
	}
	v.Commit(entries(30, "a"), nil)
	// the oldest is used again by a later mask, so it is not the one evicted
	oldest := entries(30, "a")[0].Placeholder
	res, err := v.Commit(entries(1, "b"), []string{oldest})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reused != 1 || len(res.Evicted) != 1 || res.Evicted[0].Placeholder == oldest {
		t.Fatalf("res %+v", res)
	}
	if _, ok := v.ValueOf(oldest); !ok {
		t.Fatal("reused entry was evicted")
	}
}

func TestDeleteAndClearPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.bin")
	v := open(t, path)
	v.Commit(entries(3, "a"), nil)
	if n, err := v.Delete(entries(3, "a")[0].Placeholder); err != nil || n != 1 {
		t.Fatalf("Delete: %d %v", n, err)
	}
	if open(t, path).Len() != 2 {
		t.Fatal("delete not persisted")
	}
	if err := v.Clear(); err != nil {
		t.Fatal(err)
	}
	w := open(t, path)
	if w.Len() != 0 {
		t.Fatal("clear not persisted")
	}
	if _, ok := w.PlaceholderFor("value-a-1"); ok {
		t.Fatal("cleared value still indexed")
	}
}

func TestFailedWriteChangesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.bin")
	v := open(t, path)
	v.Commit(entries(2, "a"), nil)
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	if _, err := v.Commit(entries(2, "b"), nil); err == nil {
		t.Skip("directory is still writable (running as root?)")
	}
	if v.Len() != 2 {
		t.Fatalf("a failed commit changed the vault: %d", v.Len())
	}
	if _, ok := v.ValueOf(entries(2, "b")[0].Placeholder); ok {
		t.Fatal("a failed commit left an entry")
	}
}

func TestConflictsRefused(t *testing.T) {
	v := open(t, filepath.Join(t.TempDir(), "vault.bin"))
	v.Commit([]New{{Placeholder: "RMASK_SECRET_aaaaaaaa", Value: "one"}}, nil)
	if _, err := v.Commit([]New{{Placeholder: "RMASK_SECRET_aaaaaaaa", Value: "two"}}, nil); err == nil {
		t.Fatal("a placeholder was given a second value")
	}
	if _, err := v.Commit([]New{{Placeholder: "RMASK_SECRET_bbbbbbbb", Value: "one"}}, nil); err == nil {
		t.Fatal("a value was given a second placeholder")
	}
	if val, _ := v.ValueOf("RMASK_SECRET_aaaaaaaa"); val != "one" {
		t.Fatal("conflict changed the mapping")
	}
}

func TestSetLimit(t *testing.T) {
	v := open(t, filepath.Join(t.TempDir(), "vault.bin"))
	clock(v)
	v.Commit(entries(10, "a"), nil)
	v.Commit(entries(5, "b"), nil)
	ev, err := v.SetLimit(8)
	if err != nil || len(ev) != 7 || v.Len() != 8 {
		t.Fatalf("SetLimit: %v evicted %d len %d", err, len(ev), v.Len())
	}
	if _, err := v.SetLimit(0); err == nil {
		t.Fatal("limit 0 accepted")
	}
}

func TestMoveAsideDoesNotOverwriteEarlierCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.bin")
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Occupy the name a same-second call would pick, so the collision is certain.
	taken := fmt.Sprintf("%s.unreadable-%s", path, time.Now().Format("20060102-150405"))
	if err := os.WriteFile(taken, []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	to1, err := MoveAside(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	to2, err := MoveAside(path)
	if err != nil {
		t.Fatal(err)
	}
	if to1 == to2 || to1 == taken || to2 == taken {
		t.Fatalf("names collide: %q %q %q", taken, to1, to2)
	}
	for p, want := range map[string]string{taken: "earlier", to1: "first", to2: "second"} {
		if b, err := os.ReadFile(p); err != nil || string(b) != want {
			t.Fatalf("%s = %q, %v; want %q", p, b, err, want)
		}
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("original path still present: %v", err)
	}
}
