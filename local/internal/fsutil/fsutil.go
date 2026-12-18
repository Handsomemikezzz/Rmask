// Package fsutil holds the file primitives of the local service's data
// directory: atomic writes that never leave a partial file, directory
// syncs, and the single-instance lock.
package fsutil

import (
	"errors"
	"os"
	"path/filepath"
)

var (
	// ErrLocked means another process holds the data directory.
	ErrLocked = errors.New("fsutil: locked by another process")
	// ErrExists means a file that must never be overwritten already exists.
	ErrExists = errors.New("fsutil: file exists")
)

// WriteFile writes data to path with mode 0600 through a temporary file in
// the same directory: write, fsync, then rename (overwrite) or hard-link
// (create only, failing with ErrExists if path exists), then fsync the
// directory. A crash leaves either the old file or the new one, never a
// partial file at path.
func WriteFile(path string, data []byte, overwrite bool) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if overwrite {
		err = os.Rename(tmp, path)
	} else if err = os.Link(tmp, path); errors.Is(err, os.ErrExist) {
		return ErrExists
	}
	if err != nil {
		return err
	}
	return SyncDir(dir)
}

// SyncDir makes renames and creations in dir durable.
func SyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Exists reports whether path exists; any error other than "not found"
// counts as existing, so callers never treat an unreadable file as absent.
func Exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, os.ErrNotExist)
}
