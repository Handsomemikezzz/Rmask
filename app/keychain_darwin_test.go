//go:build darwin && !rmaskdev

package main

import (
	"bytes"
	"path/filepath"
	"testing"
)

// scratchKeychain points the Keychain code at a new keychain file under a
// test-only service name, so the login keychain and the real dev.rmask.vault
// item are never touched.
func scratchKeychain(t *testing.T) {
	t.Helper()
	svc, acc := keychainService, keychainAccount
	keychainService, keychainAccount = "dev.rmask.vault.test", "vault-key-test"
	done, err := useTestKeychain(filepath.Join(t.TempDir(), "test.keychain-db"), "rmask-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		done()
		keychainService, keychainAccount = svc, acc
	})
}

func isOpen(t *testing.T) bool {
	t.Helper()
	open, err := kcIsOpen()
	if err != nil {
		t.Fatal(err)
	}
	return open
}

// A key stored by an earlier version is readable only by the build that wrote
// it, so every update asked for the login password. Opening it must keep the
// key and let any app read it.
func TestKeychainItemOpensUpForOtherBuilds(t *testing.T) {
	scratchKeychain(t)
	key := bytes.Repeat([]byte{7}, 32)
	if err := kcAdd(key, false); err != nil { // as earlier versions stored it
		t.Fatal(err)
	}
	if isOpen(t) {
		t.Fatal("a build-only item reports open")
	}
	got, err := newKeyProvider("", false).Key()
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("key changed: %v", err)
	}
	if !isOpen(t) {
		t.Fatal("the item still trusts only the build that wrote it")
	}
	if got, err := kcGet(); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("key changed in the Keychain: %v", err)
	}
}

func TestNewKeyIsOpen(t *testing.T) {
	scratchKeychain(t)
	k, err := newKeyProvider("", true).Key()
	if err != nil || len(k) != 32 || !isOpen(t) {
		t.Fatalf("new key: %v, open %v", err, isOpen(t))
	}
}
