//go:build rmaskdev

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDevKeyCreatedWithOwnerOnlyFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Rmask-dev")
	k, err := newKeyProvider(dir, true).Key()
	if err != nil || len(k) != 32 {
		t.Fatalf("Key() = %d bytes, %v", len(k), err)
	}
	fi, err := os.Stat(filepath.Join(dir, devKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("dev.key mode = %v, want 0600", fi.Mode().Perm())
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
		t.Fatalf("data folder mode = %v, want 0700", di.Mode().Perm())
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("temporary files left behind: %v", ents)
	}
}

func TestDevKeySurvivesNewProvider(t *testing.T) {
	dir := t.TempDir()
	p := newKeyProvider(dir, true)
	k1, err := p.Key()
	if err != nil {
		t.Fatal(err)
	}
	if k2, _ := p.Key(); !bytes.Equal(k1, k2) {
		t.Fatal("the same provider returned two keys")
	}
	k3, err := newKeyProvider(dir, false).Key() // a restarted process
	if err != nil || !bytes.Equal(k1, k3) {
		t.Fatalf("a new provider got a different key: %v", err)
	}
}

func TestDevKeyBadFileIsAnErrorAndLeftAlone(t *testing.T) {
	for name, content := range map[string][]byte{"short": []byte("not a key"), "long": bytes.Repeat([]byte{7}, 33), "empty": {}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, devKeyFile)
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := newKeyProvider(dir, true).Key(); err == nil {
				t.Fatal("a key file of the wrong size was accepted")
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, content) {
				t.Fatalf("dev.key was changed: %q, %v", got, err)
			}
		})
	}
}

func TestDevKeyResetChangesKey(t *testing.T) {
	dir := t.TempDir()
	k1, err := newKeyProvider(dir, true).Key()
	if err != nil {
		t.Fatal(err)
	}
	if err := resetKey(dir); err != nil {
		t.Fatal(err)
	}
	k2, err := newKeyProvider(dir, true).Key()
	if err != nil || len(k2) != 32 {
		t.Fatalf("after reset: %d bytes, %v", len(k2), err)
	}
	if bytes.Equal(k1, k2) {
		t.Fatal("the key did not change")
	}
}

// Development builds keep the proxy's KEK in a file in the proxy's own data
// folder (Rmask-dev/local/kek.key), made only on first run.
func TestDevProxyKEKFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "local")
	if err := os.MkdirAll(dir, 0o700); err != nil { // local.New makes it before asking for the KEK
		t.Fatal(err)
	}
	if _, err := proxyKeyProvider(dir).KEK(false); err == nil {
		t.Fatal("a KEK was read before one was made")
	}
	k1, err := proxyKeyProvider(dir).KEK(true)
	if err != nil || len(k1) != 32 {
		t.Fatalf("KEK: %v", err)
	}
	k2, err := proxyKeyProvider(dir).KEK(false)
	if err != nil || !bytes.Equal(k1, k2) {
		t.Fatalf("KEK changed: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "kek.key")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("kek.key: %v", err)
	}
}
