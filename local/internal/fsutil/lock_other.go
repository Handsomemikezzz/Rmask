//go:build !(darwin || linux)

package fsutil

import (
	"errors"
	"os"
)

// Lock is only implemented on darwin and linux; elsewhere the service does
// not start rather than run without single-instance protection.
func Lock(string) (*os.File, error) {
	return nil, errors.New("fsutil: locking is not supported on this platform")
}
