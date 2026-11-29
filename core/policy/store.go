package policy

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	magic   = "RMP1"
	aadText = "rmask-policy-v1"
	kdfInfo = "rmask policy v1"
	version = 1
)

// KeyProvider supplies the 32-byte key; vault.KeyProvider is the same
// interface (this package does not import vault, so engine can import this one
// while vault's tests import engine).
type KeyProvider interface {
	Key() ([]byte, error)
}

// ErrBadKey means the provider's key is not 32 bytes.
var ErrBadKey = errors.New("policy: the key must be 32 bytes")

// ErrUnreadable means the file exists but cannot be read with the key, or
// holds something that is not a valid policy. The file is left untouched: a
// lost list of "always mask" words would leak, so nothing starts over by itself.
var ErrUnreadable = errors.New("policy: the detection rules file cannot be read with the current key")

// Store keeps a Config in one encrypted file next to the vault. It is safe for
// concurrent use.
type Store struct {
	mu   sync.RWMutex
	path string
	aead cipher.AEAD
	cfg  Config
}

type envelope struct {
	Version int    `json:"version"`
	Config  Config `json:"config"`
}

// Open reads the policy at path, or starts with Default if there is no file.
// The encryption key is derived from the KeyProvider's key (HMAC-SHA256 with a
// fixed label), so it is never the vault's own key.
func Open(path string, kp KeyProvider) (*Store, error) {
	key, err := kp.Key()
	if err != nil {
		return nil, fmt.Errorf("policy: no key: %w", err)
	}
	if len(key) != 32 {
		return nil, ErrBadKey
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(kdfInfo))
	sub := mac.Sum(nil)
	defer wipe(sub)
	block, err := aes.NewCipher(sub)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	s := &Store{path: path, aead: aead, cfg: Default()}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, err
	}
	cfg, err := s.decrypt(raw)
	if err != nil {
		return nil, err
	}
	s.cfg = cfg
	return s, nil
}

// Get is a copy of the current policy.
func (s *Store) Get() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.Clone()
}

// Save validates c, writes it, and only then makes it the current policy. On
// any error the file and the current policy are unchanged. c is stored as
// given; callers Normalize first.
func (s *Store) Save(c Config) error {
	if err := c.Validate(); err != nil {
		return err
	}
	c = c.Clone()
	for _, k := range Kinds() { // a stored policy always lists every kind
		if c.Kinds[k] == "" {
			c.Kinds[k] = Mask
		}
	}
	plain, err := json.Marshal(envelope{Version: version, Config: c})
	if err != nil {
		return err
	}
	defer wipe(plain)
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	out := append([]byte(magic), nonce...)
	out = s.aead.Seal(out, nonce, plain, []byte(aadText))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeAtomic(s.path, out); err != nil {
		return err
	}
	s.cfg = c
	return nil
}

func (s *Store) decrypt(raw []byte) (Config, error) {
	ns := s.aead.NonceSize()
	if len(raw) < len(magic)+ns || string(raw[:len(magic)]) != magic {
		return Config{}, ErrUnreadable
	}
	nonce := raw[len(magic) : len(magic)+ns]
	plain, err := s.aead.Open(nil, nonce, raw[len(magic)+ns:], []byte(aadText))
	if err != nil {
		return Config{}, ErrUnreadable
	}
	defer wipe(plain)
	e := envelope{Config: Default()} // fields missing from the file take their defaults
	if err := json.Unmarshal(plain, &e); err != nil || e.Version != version {
		return Config{}, ErrUnreadable
	}
	c := e.Config.Normalize()
	if c.Validate() != nil {
		return Config{}, ErrUnreadable
	}
	return c, nil
}

// MoveAside renames an unreadable policy file so a new one can start, keeping
// the old one in case the key comes back. It returns the new name.
func MoveAside(path string) (string, error) {
	base := fmt.Sprintf("%s.unreadable-%s", path, time.Now().Format("20060102-150405"))
	// The timestamp is only second-resolution and rename replaces an existing
	// target, so pick a name that is free instead of overwriting an earlier
	// preserved file.
	to := base
	for n := 2; ; n++ {
		_, err := os.Lstat(to)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err
		}
		to = fmt.Sprintf("%s-%d", base, n)
	}
	return to, os.Rename(path, to)
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// writeAtomic writes data through a temporary file in the same directory,
// readable by the owner only, then renames it over path, so a crash leaves
// either the old file or the new one (the same recipe as the vault's).
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".policy-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}
