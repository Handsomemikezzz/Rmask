//go:build darwin || linux

package fsutil

import (
	"errors"
	"os"
	"syscall"
)

// Lock takes an exclusive, non-blocking flock on path (created 0600 if
// missing) and returns the open file that holds it; close it to unlock. A
// lock held by another process, or by another open file in this one, fails
// with ErrLocked. The kernel drops the lock when the process exits.
func Lock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return f, nil
}
