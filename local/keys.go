package local

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"rmask/llm/keys"
	"rmask/local/internal/fsutil"
)

// KeyProvider supplies the 32-byte key-encryption key (KEK) that wraps the
// local key material. create is true only on first run, when the data
// directory holds no key material and no mappings yet; otherwise a provider
// must return the existing KEK or fail, and never make a new one (a new KEK
// could not open the existing key material). The caller clears the returned
// slice after use.
type KeyProvider interface {
	KEK(create bool) ([]byte, error)
}

// KeyFile is the name FileKeyProvider uses in the data directory by default
// (rmask serve).
const KeyFile = "kek.key"

type fileKeyProvider struct{ path string }

// FileKeyProvider keeps the KEK as 32 raw bytes in a 0600 file. On first
// run it creates the file with a random KEK (atomically, never overwriting
// one that exists). Anyone who can read the file and the data directory can
// decrypt the mappings; the macOS app supplies a Keychain-backed provider
// instead.
func FileKeyProvider(path string) KeyProvider { return fileKeyProvider{path} }

func (p fileKeyProvider) KEK(create bool) ([]byte, error) {
	if create && !fsutil.Exists(p.path) {
		kek := make([]byte, 32)
		defer clear(kek)
		if _, err := rand.Read(kek); err != nil {
			return nil, err
		}
		if err := fsutil.WriteFile(p.path, kek, false); err != nil && !errors.Is(err, fsutil.ErrExists) {
			return nil, err
		}
	}
	info, err := os.Lstat(p.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 32 {
		return nil, ErrKeyMaterial
	}
	kek, err := os.ReadFile(p.path)
	if err != nil || len(kek) != 32 {
		clear(kek)
		return nil, ErrKeyMaterial
	}
	return kek, nil
}

// The key material file: the same structure the gateway keeps per tenant
// (a wrapped HMAC root and versioned wrapped DEKs, AAD-bound to the tenant),
// wrapped under the KEK.
const (
	keysFile   = "keys.json"
	keysFormat = "rmask-local-keys-v1"
	maxKeys    = 64 << 10
)

type keyFile struct {
	Format string            `json:"format"`
	Tenant string            `json:"tenant"`
	Root   string            `json:"wrapped_hmac_root"`
	DEKs   map[string]string `json:"wrapped_deks"`
}

// openKeys opens the key material in dir, creating it on first run. It
// never overwrites key material and fails closed when it cannot be opened.
func openKeys(ctx context.Context, dir string, kp KeyProvider) (*keys.TenantKeys, error) {
	path := filepath.Join(dir, keysFile)
	if !fsutil.Exists(path) {
		for _, name := range []string{journalName, sentName} {
			if fsutil.Exists(filepath.Join(dir, name)) {
				return nil, ErrKeyMissing
			}
		}
		return createKeys(ctx, path, kp)
	}
	raw, err := readSmall(path, maxKeys)
	if err != nil {
		return nil, ErrKeyMaterial
	}
	var f keyFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&f) != nil || f.Format != keysFormat || f.Tenant != tenant || len(f.DEKs) == 0 {
		return nil, ErrKeyMaterial
	}
	root, err := base64.StdEncoding.DecodeString(f.Root)
	if err != nil {
		return nil, ErrKeyMaterial
	}
	deks := make(map[uint32][]byte, len(f.DEKs))
	for version, text := range f.DEKs {
		v, verr := strconv.ParseUint(version, 10, 32)
		wrapped, err := base64.StdEncoding.DecodeString(text)
		if err != nil || verr != nil || v == 0 || strconv.FormatUint(v, 10) != version {
			return nil, ErrKeyMaterial
		}
		deks[uint32(v)] = wrapped
	}
	provider, err := provider(kp, false)
	if err != nil {
		return nil, err
	}
	ring, err := keys.OpenTenantKeys(ctx, provider, tenant, root, deks)
	if err != nil {
		return nil, ErrKeyMaterial
	}
	return ring, nil
}

func provider(kp KeyProvider, create bool) (*keys.LocalKeyProvider, error) {
	kek, err := kp.KEK(create)
	defer clear(kek)
	if err != nil {
		return nil, ErrKeyMaterial
	}
	p, err := keys.NewLocalKeyProvider(kek)
	if err != nil {
		return nil, ErrKeyMaterial
	}
	return p, nil
}

func createKeys(ctx context.Context, path string, kp KeyProvider) (*keys.TenantKeys, error) {
	p, err := provider(kp, true)
	if err != nil {
		return nil, err
	}
	var root, dek keys.Key
	defer clear(root[:])
	defer clear(dek[:])
	if _, err := rand.Read(root[:]); err != nil {
		return nil, err
	}
	if _, err := rand.Read(dek[:]); err != nil {
		return nil, err
	}
	wrappedRoot, err := p.Wrap(ctx, root[:], keys.RootAAD(tenant))
	if err != nil {
		return nil, ErrKeyMaterial
	}
	wrappedDEK, err := p.Wrap(ctx, dek[:], keys.DEKAAD(tenant, 1))
	if err != nil {
		return nil, ErrKeyMaterial
	}
	out, err := json.MarshalIndent(keyFile{Format: keysFormat, Tenant: tenant, Root: base64.StdEncoding.EncodeToString(wrappedRoot),
		DEKs: map[string]string{"1": base64.StdEncoding.EncodeToString(wrappedDEK)}}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := fsutil.WriteFile(path, append(out, '\n'), false); err != nil {
		return nil, err
	}
	return keys.NewTenantKeys(tenant, root, map[uint32]keys.Key{1: dek})
}

func readSmall(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, ErrKeyMaterial
	}
	return os.ReadFile(path)
}
