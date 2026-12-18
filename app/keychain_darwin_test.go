//go:build darwin && !rmaskdev

package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"
)

// scratchKeychain points the Keychain code at a new keychain file under a
// test-only service name, so the login keychain and the real dev.rmask.vault
// item are never touched.
func scratchKeychain(t *testing.T) {
	t.Helper()
	svc, acc, kek := keychainService, keychainAccount, localKEKAccount
	keychainService, keychainAccount, localKEKAccount = "dev.rmask.vault.test", "vault-key-test", "local-kek-test"
	done, err := useTestKeychain(filepath.Join(t.TempDir(), "test.keychain-db"), "rmask-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		done()
		keychainService, keychainAccount, localKEKAccount = svc, acc, kek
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

// The local proxy's KEK is its own item: made only when asked to create,
// never in place of a missing one, opened up like the vault key, and apart
// from the vault key (ResetVault deletes that one only).
func TestLocalKEKItem(t *testing.T) {
	scratchKeychain(t)
	if _, err := (keychainKEK{}).KEK(false); !errors.Is(err, errKEKMissing) {
		t.Fatalf("missing KEK: %v", err)
	}
	if _, err := kekItem().get(); !errors.Is(err, errKEKMissing) {
		t.Fatal("a KEK was made without create")
	}
	k1, err := (keychainKEK{}).KEK(true)
	if err != nil || len(k1) != 32 {
		t.Fatalf("new KEK: %v", err)
	}
	if open, err := kekItem().isOpen(); err != nil || !open {
		t.Fatalf("the KEK item is not open to other builds: %v", err)
	}
	k2, err := (keychainKEK{}).KEK(true) // create with one there: the same key
	if err != nil || !bytes.Equal(k1, k2) {
		t.Fatalf("the KEK changed: %v", err)
	}
	if _, err := kcGet(); !errors.Is(err, errKeyMissing) {
		t.Fatal("the KEK is readable as the vault key")
	}
	if _, err := newKeyProvider("", true).Key(); err != nil {
		t.Fatal(err)
	}
	if err := resetKey(""); err != nil {
		t.Fatal(err)
	}
	if k3, err := (keychainKEK{}).KEK(false); err != nil || !bytes.Equal(k1, k3) {
		t.Fatalf("resetting the vault key touched the KEK: %v", err)
	}
}
