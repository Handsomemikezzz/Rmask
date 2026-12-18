//go:build rmaskdev

package main

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"

	"rmask/local"
)

// Development builds (wails dev -tags rmaskdev) never touch the Keychain: a
// rebuilt binary has a new code signature and macOS would ask for Keychain
// access on every rebuild. They keep a random key in <dataDir>/dev.key and use
// a separate data folder (Rmask-dev), so they can never read or overwrite the
// real vault. The key sits next to the vault it protects, so a development
// vault is not encrypted in any meaningful way. Release builds do not contain
// this file.

const devMode = true

const devKeyFile = "dev.key"

var (
	errDevKeyInvalid = errors.New("the development key file is invalid")
	errDevKeyRead    = errors.New("couldn't read the development key file")
	errDevKeyWrite   = errors.New("couldn't write the development key file")
)

// fileKey reads the key from dev.key, making the file when it does not exist.
// A file that cannot be read or has the wrong size is an error and is never
// overwritten. The key is kept for the life of the provider.
type fileKey struct {
	dir string
	key []byte
}

func (k *fileKey) Key() ([]byte, error) {
	if k.key != nil {
		return k.key, nil
	}
	path := filepath.Join(k.dir, devKeyFile)
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if len(b) != 32 {
			return nil, errDevKeyInvalid
		}
		k.key = b
		return b, nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, errDevKeyRead
	}
	key, err := writeDevKey(k.dir)
	if err != nil {
		return nil, err
	}
	k.key = key
	return key, nil
}

// writeDevKey makes a new key and puts it in dev.key with an atomic replace:
// a same-folder temporary file, fsync, rename.
func writeDevKey(dir string) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, errDevKeyWrite
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errDevKeyWrite
	}
	tmp, err := os.CreateTemp(dir, devKeyFile+".tmp-*") // 0600
	if err != nil {
		return nil, errDevKeyWrite
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(name)
		}
	}()
	if _, err := tmp.Write(key); err != nil {
		return nil, errDevKeyWrite
	}
	if err := tmp.Sync(); err != nil {
		return nil, errDevKeyWrite
	}
	if err := tmp.Close(); err != nil {
		return nil, errDevKeyWrite
	}
	if err := os.Rename(name, filepath.Join(dir, devKeyFile)); err != nil {
		return nil, errDevKeyWrite
	}
	ok = true
	if d, err := os.Open(dir); err == nil { // make the rename itself durable
		_ = d.Sync()
		d.Close()
	}
	return key, nil
}

func newKeyProvider(dataDir string, create bool) keyProvider { return &fileKey{dir: dataDir} }

// resetKey replaces dev.key with a new key. ResetVault calls it only after the
// old vault and rules have been moved aside.
func resetKey(dataDir string) error {
	_, err := writeDevKey(dataDir)
	return err
}

func isKeyMissing(error) bool { return false }

func keyStorageName() string { return "file (development build)" }

// proxyKeyProvider keeps the local proxy's KEK in <dataDir>/local/kek.key,
// like the rmask CLI does, so development builds never touch the Keychain.
func proxyKeyProvider(proxyDir string) local.KeyProvider {
	return local.FileKeyProvider(filepath.Join(proxyDir, local.KeyFile))
}
