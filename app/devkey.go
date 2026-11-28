//go:build rmaskdev

package main

import (
	"crypto/rand"
	"sync"
)

// Development builds (wails dev -tags rmaskdev) never touch the Keychain: a
// rebuilt binary has a new code signature and macOS would ask for Keychain
// access on every rebuild. They use a random key that lives only as long as
// the process and a separate data folder (Rmask-dev), so they can never read
// or overwrite the real vault. Release builds do not contain this file.

const devMode = true

var (
	devOnce sync.Once
	devKey  []byte
)

type memKey struct{}

func (memKey) Key() ([]byte, error) {
	devOnce.Do(func() {
		devKey = make([]byte, 32)
		_, _ = rand.Read(devKey)
	})
	return devKey, nil
}

func newKeyProvider(bool) keyProvider { return memKey{} }

func resetKey() error {
	devOnce = sync.Once{}
	return nil
}

func isKeyMissing(error) bool { return false }

func keyStorageName() string { return "memory (development build)" }
