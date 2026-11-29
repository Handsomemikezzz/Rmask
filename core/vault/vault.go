// Package vault is Rmask's local mapping store: placeholder → original value,
// kept in one file encrypted with AES-256-GCM. The 32-byte key comes from a
// KeyProvider (the macOS app keeps it in the Keychain); the vault never
// writes the key, a value, or the text it came from anywhere else.
//
// There are no sessions: every placeholder is looked up globally, so any text
// holding a placeholder whose mapping still exists can be restored.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultLimit is the retention target: the vault keeps about this many
// mappings, dropping the least recently used first, but never one created or
// reused by the most recent mask. MaxLimit is the highest target it accepts.
const (
	DefaultLimit = 2000
	MaxLimit     = 200000
)

const (
	magic   = "RMV1"
	aadText = "rmask-vault-v1"
)

var (
	// ErrUndecryptable means the file exists but cannot be read with the key:
	// the key changed or the file is damaged. The file is left untouched.
	ErrUndecryptable = errors.New("vault: the mapping file cannot be decrypted with the current key")
	ErrBadKey        = errors.New("vault: the key must be 32 bytes")
)

// KeyProvider supplies the vault's 32-byte key.
type KeyProvider interface {
	Key() ([]byte, error)
}

// StaticKey is a KeyProvider for a key held elsewhere (tests, a server that
// gets its key from its own secret store).
type StaticKey []byte

func (k StaticKey) Key() ([]byte, error) { return []byte(k), nil }

// Entry is one mapping.
type Entry struct {
	Placeholder string    `json:"p"`
	Value       string    `json:"v"`
	Kind        string    `json:"k"`
	Field       string    `json:"f,omitempty"`
	Hint        string    `json:"h"`
	Batch       string    `json:"b"` // the mask that last created or reused it
	Created     time.Time `json:"c"`
	Used        time.Time `json:"u"`
}

// Summary is an Entry without its value: what may be shown in a list.
type Summary struct {
	Placeholder string    `json:"placeholder"`
	Kind        string    `json:"kind"`
	Field       string    `json:"field"`
	Hint        string    `json:"hint"`
	Batch       string    `json:"batch"`
	Created     time.Time `json:"created"`
	Used        time.Time `json:"used"`
	Latest      bool      `json:"latest"` // part of the most recent mask: never evicted
}

// New is a mapping to add.
type New struct {
	Placeholder, Value, Kind, Field, Hint string
}

// CommitResult says what a commit did.
type CommitResult struct {
	Batch   string    `json:"batch"`
	Added   int       `json:"added"`
	Reused  int       `json:"reused"`
	Evicted []Summary `json:"evicted"`
}

type file struct {
	Version   int      `json:"version"`
	Limit     int      `json:"limit"`
	LastBatch string   `json:"lastBatch"`
	Entries   []*Entry `json:"entries"`
}

// Vault is safe for concurrent use.
type Vault struct {
	mu        sync.RWMutex
	path      string
	aead      cipher.AEAD
	limit     int
	lastBatch string
	entries   map[string]*Entry // by placeholder
	byValue   map[string]string
	byID      map[string]string
	now       func() time.Time
}

// Open reads the vault at path, or starts an empty one if there is none.
func Open(path string, kp KeyProvider) (*Vault, error) {
	key, err := kp.Key()
	if err != nil {
		return nil, fmt.Errorf("vault: no key: %w", err)
	}
	if len(key) != 32 {
		return nil, ErrBadKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	v := &Vault{path: path, aead: aead, limit: DefaultLimit, now: time.Now}
	v.reset()
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return v, nil
	case err != nil:
		return nil, err
	}
	f, err := v.decrypt(raw)
	if err != nil {
		return nil, err
	}
	if f.Limit > 0 {
		v.limit = f.Limit
	}
	v.lastBatch = f.LastBatch
	for _, e := range f.Entries {
		v.index(e)
	}
	return v, nil
}

func (v *Vault) reset() {
	v.entries = map[string]*Entry{}
	v.byValue = map[string]string{}
	v.byID = map[string]string{}
	v.lastBatch = ""
}

func (v *Vault) index(e *Entry) {
	v.entries[e.Placeholder] = e
	v.byValue[e.Value] = e.Placeholder
	if i := strings.LastIndexByte(e.Placeholder, '_'); i >= 0 {
		v.byID[e.Placeholder[i+1:]] = e.Placeholder
	}
}

func (v *Vault) unindex(p string) {
	e, ok := v.entries[p]
	if !ok {
		return
	}
	delete(v.entries, p)
	if v.byValue[e.Value] == p {
		delete(v.byValue, e.Value)
	}
	if i := strings.LastIndexByte(p, '_'); i >= 0 {
		delete(v.byID, p[i+1:])
	}
}

// ---- lookups (engine.Mappings and engine.Source) --------------------------

func (v *Vault) PlaceholderFor(value string) (string, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	p, ok := v.byValue[value]
	return p, ok
}

func (v *Vault) ValueOf(p string) (string, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	e, ok := v.entries[p]
	if !ok {
		return "", false
	}
	return e.Value, true
}

func (v *Vault) PlaceholderByID(id string) (string, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	p, ok := v.byID[id]
	return p, ok
}

// KnownValue is a stored value with its placeholder and kind.
type KnownValue struct{ Value, Placeholder, Kind string }

// Known lists the stored values, for masking them again wherever they appear.
func (v *Vault) Known() []KnownValue {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]KnownValue, 0, len(v.entries))
	for _, e := range v.entries {
		out = append(out, KnownValue{e.Value, e.Placeholder, e.Kind})
	}
	return out
}

// ---- changes --------------------------------------------------------------

// Commit adds the new mappings and marks the reused placeholders as used, as
// one batch, then trims the vault to its limit. Nothing of the batch is ever
// evicted by its own commit. If writing fails, the vault is unchanged.
func (v *Vault) Commit(add []New, reuse []string) (CommitResult, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	batch, err := newBatchID()
	if err != nil {
		return CommitResult{}, err
	}
	snapshot := v.snapshot()
	now := v.now()
	res := CommitResult{Batch: batch}
	for _, n := range add {
		if n.Placeholder == "" || n.Value == "" {
			continue
		}
		if p, ok := v.byValue[n.Value]; ok && p != n.Placeholder {
			v.restore(snapshot)
			return CommitResult{}, fmt.Errorf("vault: a value already has placeholder %s", p)
		}
		if e, ok := v.entries[n.Placeholder]; ok {
			if e.Value != n.Value {
				v.restore(snapshot)
				return CommitResult{}, fmt.Errorf("vault: placeholder %s is already in use", n.Placeholder)
			}
			e.Used, e.Batch = now, batch
			res.Reused++
			continue
		}
		v.index(&Entry{Placeholder: n.Placeholder, Value: n.Value, Kind: n.Kind, Field: n.Field, Hint: n.Hint, Batch: batch, Created: now, Used: now})
		res.Added++
	}
	for _, p := range reuse {
		if e, ok := v.entries[p]; ok && e.Batch != batch {
			e.Used, e.Batch = now, batch
			res.Reused++
		}
	}
	v.lastBatch = batch
	res.Evicted = v.trim()
	if err := v.save(); err != nil {
		v.restore(snapshot)
		return CommitResult{}, err
	}
	return res, nil
}

// trim drops the least recently used mappings beyond the limit, sparing the
// latest batch; called with mu held.
func (v *Vault) trim() []Summary {
	if len(v.entries) <= v.limit {
		return nil
	}
	var old []*Entry
	for _, e := range v.entries {
		if e.Batch != v.lastBatch {
			old = append(old, e)
		}
	}
	sort.Slice(old, func(i, j int) bool {
		if !old[i].Used.Equal(old[j].Used) {
			return old[i].Used.Before(old[j].Used)
		}
		return old[i].Placeholder < old[j].Placeholder
	})
	var evicted []Summary
	for _, e := range old {
		if len(v.entries) <= v.limit {
			break
		}
		evicted = append(evicted, v.summary(e))
		v.unindex(e.Placeholder)
	}
	return evicted
}

// Delete removes mappings. Text holding their placeholders can no longer be restored.
func (v *Vault) Delete(placeholders ...string) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	snapshot := v.snapshot()
	n := 0
	for _, p := range placeholders {
		if _, ok := v.entries[p]; ok {
			v.unindex(p)
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	if err := v.save(); err != nil {
		v.restore(snapshot)
		return 0, err
	}
	return n, nil
}

// Clear removes every mapping.
func (v *Vault) Clear() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	snapshot := v.snapshot()
	limit := v.limit
	v.reset()
	v.limit = limit
	if err := v.save(); err != nil {
		v.restore(snapshot)
		return err
	}
	return nil
}

// SetLimit changes the retention target and trims to it (sparing the latest batch).
func (v *Vault) SetLimit(n int) ([]Summary, error) {
	if n < 1 || n > MaxLimit {
		return nil, fmt.Errorf("vault: the limit must be between 1 and %d", MaxLimit)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	snapshot := v.snapshot()
	v.limit = n
	evicted := v.trim()
	if err := v.save(); err != nil {
		v.restore(snapshot)
		return nil, err
	}
	return evicted, nil
}

func (v *Vault) Limit() int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.limit
}

func (v *Vault) Len() int {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return len(v.entries)
}

// List returns every mapping without its value, most recently used first.
func (v *Vault) List() []Summary {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]Summary, 0, len(v.entries))
	for _, e := range v.entries {
		out = append(out, v.summary(e))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Used.Equal(out[j].Used) {
			return out[i].Used.After(out[j].Used)
		}
		return out[i].Placeholder < out[j].Placeholder
	})
	return out
}

func (v *Vault) summary(e *Entry) Summary {
	return Summary{Placeholder: e.Placeholder, Kind: e.Kind, Field: e.Field, Hint: e.Hint, Batch: e.Batch,
		Created: e.Created, Used: e.Used, Latest: e.Batch == v.lastBatch && v.lastBatch != ""}
}

// ---- persistence ----------------------------------------------------------

type snap struct {
	entries   []Entry
	lastBatch string
	limit     int
}

func (v *Vault) snapshot() snap {
	s := snap{lastBatch: v.lastBatch, limit: v.limit}
	for _, e := range v.entries {
		s.entries = append(s.entries, *e)
	}
	return s
}

func (v *Vault) restore(s snap) {
	v.reset()
	v.lastBatch, v.limit = s.lastBatch, s.limit
	for i := range s.entries {
		e := s.entries[i]
		v.index(&e)
	}
}

func (v *Vault) save() error {
	f := file{Version: 1, Limit: v.limit, LastBatch: v.lastBatch}
	for _, e := range v.entries {
		f.Entries = append(f.Entries, e)
	}
	sort.Slice(f.Entries, func(i, j int) bool { return f.Entries[i].Placeholder < f.Entries[j].Placeholder })
	plain, err := json.Marshal(f)
	if err != nil {
		return err
	}
	defer wipe(plain)
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	out := append([]byte(magic), nonce...)
	out = v.aead.Seal(out, nonce, plain, []byte(aadText))
	return writeAtomic(v.path, out)
}

func (v *Vault) decrypt(raw []byte) (*file, error) {
	ns := v.aead.NonceSize()
	if len(raw) < len(magic)+ns || string(raw[:len(magic)]) != magic {
		return nil, ErrUndecryptable
	}
	nonce := raw[len(magic) : len(magic)+ns]
	plain, err := v.aead.Open(nil, nonce, raw[len(magic)+ns:], []byte(aadText))
	if err != nil {
		return nil, ErrUndecryptable
	}
	defer wipe(plain)
	var f file
	if err := json.Unmarshal(plain, &f); err != nil {
		return nil, ErrUndecryptable
	}
	return &f, nil
}

// writeAtomic writes data to path through a temporary file in the same
// directory, readable by the owner only, so a crash never leaves half a vault.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".vault-*")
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

// MoveAside renames an undecryptable vault file so a new one can start,
// keeping the old one in case the key comes back. It returns the new name.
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

func newBatchID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", b), nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
