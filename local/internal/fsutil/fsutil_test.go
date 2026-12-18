package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileNeverOverwritesWhenAsked(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	if err := WriteFile(path, []byte("one"), false); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("two"), false); !errors.Is(err, ErrExists) {
		t.Fatalf("existing file overwritten: %v", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "one" {
		t.Fatal("existing file changed")
	}
	if err := WriteFile(path, []byte("three"), true); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	raw, _ := os.ReadFile(path)
	if string(raw) != "three" || info.Mode().Perm() != 0o600 {
		t.Fatal("overwrite did not replace the file with mode 0600")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatal("temporary files were left behind")
	}
}

func TestLockIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	first, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock taken: %v", err)
	}
	_ = first.Close()
	again, err := Lock(path)
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	_ = again.Close()
}
