// Package keys owns gateway key derivation and authenticated encryption.
package keys

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync/atomic"

	"rmask/core/engine"
)

type Key [32]byte

var (
	ErrKey       = errors.New("keys: invalid key material")
	ErrUnwrap    = errors.New("keys: decryption failed")
	ErrInvalidID = errors.New("keys: derived id is not issuable")
)

// KeyProvider wraps tenant roots and DEKs, binding them to the provided AAD.
type KeyProvider interface {
	Wrap(context.Context, []byte, []byte) ([]byte, error)
	Unwrap(context.Context, []byte, []byte) ([]byte, error)
}

type LocalKeyProvider struct{ kek Key }

// NewLocalKeyProvider accepts a raw 32-byte KEK.
func NewLocalKeyProvider(raw []byte) (*LocalKeyProvider, error) {
	if len(raw) != 32 {
		return nil, ErrKey
	}
	return &LocalKeyProvider{kek: Key(raw)}, nil
}

// LoadLocalKeyProvider requires exactly one local KEK source.
func LoadLocalKeyProvider(file, env string) (*LocalKeyProvider, error) {
	if (file == "") == (env == "") {
		return nil, ErrKey
	}
	var raw []byte
	if file != "" {
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			return nil, ErrKey
		}
		raw, err = os.ReadFile(file)
		if err != nil {
			return nil, ErrKey
		}
	} else {
		v, ok := os.LookupEnv(env)
		if !ok {
			return nil, ErrKey
		}
		raw = []byte(v)
	}
	defer clear(raw)
	if len(raw) == 32 {
		return NewLocalKeyProvider(raw)
	}
	for _, decode := range []func(string) ([]byte, error){hex.DecodeString, base64.StdEncoding.DecodeString, base64.RawStdEncoding.DecodeString} {
		decoded, err := decode(strings.TrimSpace(string(raw)))
		if err == nil && len(decoded) == 32 {
			p, e := NewLocalKeyProvider(decoded)
			clear(decoded)
			return p, e
		}
		clear(decoded)
	}
	return nil, ErrKey
}

func aead(k Key) cipher.AEAD {
	block, err := aes.NewCipher(k[:])
	if err != nil {
		panic("keys: invalid AES key size")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic("keys: invalid GCM block size")
	}
	return gcm
}

func (p *LocalKeyProvider) Wrap(ctx context.Context, plaintext, aad []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	gcm := aead(p.kek)
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, ErrKey
	}
	return gcm.Seal(nonce, nonce, plaintext, aad), nil
}

func (p *LocalKeyProvider) Unwrap(ctx context.Context, envelope, aad []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	gcm := aead(p.kek)
	if len(envelope) < gcm.NonceSize()+gcm.Overhead() {
		return nil, ErrUnwrap
	}
	plain, err := gcm.Open(nil, envelope[:gcm.NonceSize()], envelope[gcm.NonceSize():], aad)
	if err != nil {
		return nil, ErrUnwrap
	}
	return plain, nil
}

// EncodeLengthPrefixed appends a uint32 big-endian byte length to the front of each part.
// Gateway callers bound all inputs well below the uint32 wire limit.
func EncodeLengthPrefixed(parts ...string) []byte {
	var out []byte
	for _, part := range parts {
		out = binary.BigEndian.AppendUint32(out, uint32(len(part)))
		out = append(out, part...)
	}
	return out
}

type TenantKeys struct {
	tenant string
	root   Key
	deks   map[uint32]Key
	latest uint32
}

// NewTenantKeys copies the supplied key material into an immutable ring.
func NewTenantKeys(tenant string, root Key, deks map[uint32]Key) (*TenantKeys, error) {
	if tenant == "" || len(deks) == 0 {
		return nil, ErrKey
	}
	t := &TenantKeys{tenant: tenant, root: root, deks: make(map[uint32]Key, len(deks))}
	for v, k := range deks {
		if v == 0 {
			return nil, ErrKey
		}
		t.deks[v] = k
		t.latest = max(t.latest, v)
	}
	return t, nil
}

func (t *TenantKeys) Tenant() string { return t.tenant }

func RootAAD(tenant string) []byte {
	return append([]byte("rmask-gw-wrap-root-v1"), EncodeLengthPrefixed(tenant)...)
}
func DEKAAD(tenant string, version uint32) []byte {
	return binary.BigEndian.AppendUint32(append([]byte("rmask-gw-wrap-dek-v1"), EncodeLengthPrefixed(tenant)...), version)
}

// OpenTenantKeys unwraps versioned tenant key material using the matching tenant and purpose.
func OpenTenantKeys(ctx context.Context, p KeyProvider, tenant string, wrappedRoot []byte, wrappedDEKs map[uint32][]byte) (*TenantKeys, error) {
	open := func(envelope, aad []byte) (Key, error) {
		raw, err := p.Unwrap(ctx, envelope, aad)
		defer clear(raw)
		if err != nil || len(raw) != 32 {
			return Key{}, ErrUnwrap
		}
		return Key(raw), nil
	}
	root, err := open(wrappedRoot, RootAAD(tenant))
	if err != nil {
		return nil, err
	}
	deks := make(map[uint32]Key, len(wrappedDEKs))
	for v, envelope := range wrappedDEKs {
		k, err := open(envelope, DEKAAD(tenant, v))
		if err != nil {
			return nil, err
		}
		deks[v] = k
	}
	return NewTenantKeys(tenant, root, deks)
}

func derive(root Key, label string, parts ...string) Key {
	raw, err := hkdf.Key(sha256.New, root[:], nil, label+string(EncodeLengthPrefixed(parts...)), 32)
	if err != nil {
		panic("keys: invalid HKDF output size")
	}
	key := Key(raw)
	clear(raw)
	return key
}

func (t *TenantKeys) ScopeDEK(tenant, scopeID string, version uint32) (Key, error) {
	k, ok := t.deks[version]
	if tenant != t.tenant || scopeID == "" || !ok {
		return Key{}, ErrKey
	}
	return derive(k, "rmask-gw-scope-dek-v1", tenant, scopeID), nil
}
func (t *TenantKeys) TenantScopeHMACKey() Key {
	return derive(t.root, "rmask-gw-tenant-scope-v1", t.tenant)
}
func (t *TenantKeys) ScopeIDHMACKey(scope string) Key {
	return derive(t.root, "rmask-gw-id-v1", t.tenant, scope)
}
func (t *TenantKeys) ScopeIndexHMACKey(scope string) Key {
	return derive(t.root, "rmask-gw-index-v1", t.tenant, scope)
}
func (t *TenantKeys) TenantRespHMACKey() Key { return derive(t.root, "rmask-gw-response-v1", t.tenant) }

// PurposeKey derives a tenant key for a caller's own purpose, named by label
// (for example a local service's file encryption). It is separate from every
// key the filter derives.
func (t *TenantKeys) PurposeKey(label string) Key {
	return derive(t.root, "rmask-purpose-v1", t.tenant, label)
}

// ScopeSentHMACKey keys the sent-text memo of one scope (gateway-plan §8.2).
// It is separate from the blind-index key so a memo key can never be compared
// with a mapping's index.
func (t *TenantKeys) ScopeSentHMACKey(scope string) Key {
	return derive(t.root, "rmask-gw-sent-v1", t.tenant, scope)
}

// SentTextKey names one text in the sent-text memo: the upstream route, the
// node's key name and its decoded logical value, under the scope's sent key.
// Only the first 16 bytes are kept; they separate texts as well as 32 do.
func SentTextKey(k Key, route, keyName, value string) string {
	h := digest(k, EncodeLengthPrefixed("sent-text", route, keyName, value))
	return hex.EncodeToString(h[:16])
}

// SentOutputDigest is the keyed digest of the masked text sent for one node,
// so a replay can prove it sends the same text again.
func SentOutputDigest(k Key, output string) [16]byte {
	h := digest(k, EncodeLengthPrefixed("sent-output", output))
	return [16]byte(h[:16])
}

func digest(k Key, value []byte) [32]byte {
	h := hmac.New(sha256.New, k[:])
	_, _ = h.Write(value)
	return [32]byte(h.Sum(nil))
}

// BlindIndex is the binary index of the decoded logical value.
func BlindIndex(k Key, value string) [32]byte {
	h := hmac.New(sha256.New, k[:])
	_, _ = h.Write([]byte(value))
	return [32]byte(h.Sum(nil))
}

func ResponseIndex(k Key, responseID string) string {
	h := digest(k, EncodeLengthPrefixed("response-id", responseID))
	return hex.EncodeToString(h[:])
}
func PrincipalIndex(k Key, principal string) string {
	h := digest(k, EncodeLengthPrefixed("principal-id", principal))
	return hex.EncodeToString(h[:])
}
func MetadataPseudonym(k Key, principal, value string) string {
	h := digest(k, EncodeLengthPrefixed("metadata", principal, value))
	return hex.EncodeToString(h[:])
}

func DeriveID(kScope Key, kind, value string, ctr uint32) (string, error) {
	h := digest(kScope, binary.BigEndian.AppendUint32(EncodeLengthPrefixed(kind, value), ctr))
	id := engine.EncodeID(h[:])
	if engine.CheckID(id) != nil {
		return "", ErrInvalidID
	}
	return id, nil
}

// IDAllocator adapts digitless candidates to the engine's retry contract.
func IDAllocator(kScope Key) engine.AssignFunc {
	return func(kind, value string, attempt int) (string, error) {
		id, err := DeriveID(kScope, kind, value, uint32(attempt))
		if err == ErrInvalidID {
			return "", nil
		}
		return id, err
	}
}

type EncryptedRecord struct {
	KeyVersion uint32   `json:"key_version"`
	Nonce      [12]byte `json:"nonce"`
	Ciphertext []byte   `json:"ciphertext"`
}

func recordAAD(tenant, scope, placeholder string) []byte {
	return append([]byte("rmask-gw-v1"), EncodeLengthPrefixed(tenant, scope, placeholder)...)
}
func (t *TenantKeys) Encrypt(scope, placeholder, kind, value string) (EncryptedRecord, error) {
	key, err := t.ScopeDEK(t.tenant, scope, t.latest)
	if err != nil {
		return EncryptedRecord{}, err
	}
	gcm := aead(key)
	rec := EncryptedRecord{KeyVersion: t.latest}
	if _, err := rand.Read(rec.Nonce[:]); err != nil {
		return EncryptedRecord{}, ErrKey
	}
	plain := EncodeLengthPrefixed(kind, value)
	defer clear(plain)
	rec.Ciphertext = gcm.Seal(nil, rec.Nonce[:], plain, recordAAD(t.tenant, scope, placeholder))
	return rec, nil
}

// decryptions counts record decryptions for capacity measurements.
var decryptions atomic.Int64

// Decryptions returns the number of record decryptions in this process.
func Decryptions() int64 { return decryptions.Load() }

func (t *TenantKeys) Decrypt(scope, placeholder string, rec EncryptedRecord) (kind, value string, err error) {
	decryptions.Add(1)
	key, e := t.ScopeDEK(t.tenant, scope, rec.KeyVersion)
	if e != nil {
		return "", "", e
	}
	plain, e := aead(key).Open(nil, rec.Nonce[:], rec.Ciphertext, recordAAD(t.tenant, scope, placeholder))
	if e != nil {
		return "", "", ErrUnwrap
	}
	defer clear(plain)
	if len(plain) < 8 {
		return "", "", ErrUnwrap
	}
	n := int(binary.BigEndian.Uint32(plain))
	if n > len(plain)-8 {
		return "", "", ErrUnwrap
	}
	tail := plain[4+n:]
	if int(binary.BigEndian.Uint32(tail)) != len(tail)-4 {
		return "", "", ErrUnwrap
	}
	return string(plain[4 : 4+n]), string(tail[4:]), nil
}
