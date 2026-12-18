package keys

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"rmask/core/engine"
)

func TestScopeAADAndVersionRotation(t *testing.T) {
	ring, err := NewTenantKeys("tenant", Key{8}, map[uint32]Key{1: {10}})
	if err != nil {
		t.Fatal(err)
	}
	const placeholder = "RMASK_TOKEN_12ab34cd"
	old, err := ring.Encrypt("s1", placeholder, "TOKEN", "synthetic-fixture")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ring.Decrypt("s2", placeholder, old); !errors.Is(err, ErrUnwrap) {
		t.Fatalf("wrong scope: %v", err)
	}
	if _, _, err := ring.Decrypt("s1", "RMASK_TOKEN_12ab34ce", old); !errors.Is(err, ErrUnwrap) {
		t.Fatalf("wrong AAD: %v", err)
	}
	s2, err := ring.ScopeDEK("tenant", "s2", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := aead(s2).Open(nil, old.Nonce[:], old.Ciphertext, recordAAD("tenant", "s1", placeholder)); err == nil {
		t.Fatal("a second scope DEK decrypted correct AAD")
	}
	rotated, err := NewTenantKeys("tenant", Key{8}, map[uint32]Key{1: {10}, 2: {20}})
	if err != nil {
		t.Fatal(err)
	}
	kind, value, err := rotated.Decrypt("s1", placeholder, old)
	if err != nil || kind != "TOKEN" || value != "synthetic-fixture" {
		t.Fatal("old record was lost on rotation")
	}
	fresh, err := rotated.Encrypt("s1", placeholder, "TOKEN", value)
	if err != nil || fresh.KeyVersion != 2 || old.KeyVersion != 1 || fresh.Nonce == old.Nonce {
		t.Fatal("new write did not rotate or reused a nonce")
	}
	if ring.TenantScopeHMACKey() == ring.TenantRespHMACKey() || ring.ScopeIDHMACKey("s1") == ring.ScopeIndexHMACKey("s1") ||
		ring.ScopeIndexHMACKey("s1") == ring.ScopeIndexHMACKey("s2") {
		t.Fatal("key derivation lacks domain separation")
	}
}

func TestLocalProviderSourcesAndBinding(t *testing.T) {
	ctx := context.Background()
	raw := bytes.Repeat([]byte{27}, 32)
	b64 := base64.StdEncoding.EncodeToString(raw)
	t.Setenv("RMASK_TEST_KEK", b64)
	file := filepath.Join(t.TempDir(), "kek")
	if err := os.WriteFile(file, []byte(b64+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fileProvider, err := LoadLocalKeyProvider(file, "")
	if err != nil {
		t.Fatal(err)
	}
	envProvider, err := LoadLocalKeyProvider("", "RMASK_TEST_KEK")
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := fileProvider.Wrap(ctx, raw, RootAAD("one"))
	if err != nil {
		t.Fatal(err)
	}
	opened, err := envProvider.Unwrap(ctx, wrapped, RootAAD("one"))
	if err != nil || !bytes.Equal(opened, raw) {
		t.Fatal("local provider sources disagree")
	}
	if _, err := envProvider.Unwrap(ctx, wrapped, RootAAD("two")); err != ErrUnwrap {
		t.Fatalf("wrong tenant unwrapped: %v", err)
	}
	if _, err := envProvider.Unwrap(ctx, wrapped, DEKAAD("one", 1)); err != ErrUnwrap {
		t.Fatalf("wrong purpose unwrapped: %v", err)
	}
}
func TestDeriveIDAndLengthPrefix(t *testing.T) {
	if bytes.Equal(EncodeLengthPrefixed("a", "bc"), EncodeLengthPrefixed("ab", "c")) {
		t.Fatal("ambiguous length prefix")
	}
	if !bytes.Equal(EncodeLengthPrefixed("é"), []byte{0, 0, 0, 2, 0xc3, 0xa9}) {
		t.Fatal("length prefix must count UTF-8 bytes")
	}
	k := Key{19}
	found := 0
	for ctr := range uint32(128) {
		id, err := DeriveID(k, "TOKEN", "synthetic", ctr)
		if err == ErrInvalidID {
			continue
		}
		if err != nil || engine.CheckID(id) != nil {
			t.Fatalf("invalid derived ID: %v", err)
		}
		again, err := DeriveID(k, "TOKEN", "synthetic", ctr)
		if err != nil || again != id {
			t.Fatal("ID derivation is inconsistent")
		}
		found++
	}
	if found == 0 {
		t.Fatal("could not issue any deterministic IDs")
	}
}

func TestPurposeKeysAreSeparate(t *testing.T) {
	ring, err := NewTenantKeys("tenant", Key{1}, map[uint32]Key{1: {2}})
	if err != nil {
		t.Fatal(err)
	}
	other, _ := NewTenantKeys("other", Key{1}, map[uint32]Key{1: {2}})
	a, b := ring.PurposeKey("a"), ring.PurposeKey("b")
	if a == b || a != ring.PurposeKey("a") || a == other.PurposeKey("a") || a == ring.TenantScopeHMACKey() ||
		a == ring.TenantRespHMACKey() || a == (Key{}) {
		t.Fatal("purpose keys are not separate and stable")
	}
}
