// Package store defines the encrypted mapping state behind a filter: the
// Store and SentStore contracts, their in-process reference implementation
// (MemoryStore), and the validation every implementation applies. A store
// never holds a plaintext value: only ciphertext, blind indices and digests.
// Durable backends (the gateway's Redis store) live outside this module and
// can run the shared contract tests in storetest.
package store

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"sort"
	"time"

	"rmask/core/engine"
	"rmask/llm/identity"
	"rmask/llm/keys"
)

var (
	ErrConflict     = errors.New("store: an id or value is already mapped differently")
	ErrMissing      = errors.New("store: a reused mapping or lease is gone")
	ErrEpoch        = errors.New("store: the scope snapshot changed")
	ErrCursorTooOld = errors.New("store: the change log no longer covers this version")
	ErrUnavailable  = errors.New("store: unavailable")
	ErrCapacity     = errors.New("store: scope capacity is leased or exceeded")
	ErrInvalid      = errors.New("store: invalid argument")
)

// MaxNew bounds the mappings one commit may add. MaxReused bounds the
// existing mappings one commit may pin; long conversations reuse many values,
// so this is deliberately much larger than MaxNew.
const (
	MaxNew    = 512
	MaxReused = 8192
	// MaxBatch bounds the ids one MarkRestored call may name; MaxPage bounds
	// the ids or indices one Get, GetByValueIndex or Snapshot call may use.
	MaxBatch = MaxNew
	MaxPage  = 1024
	// IdemRetention is how long a commit's compact idempotency record is kept
	// beyond its lease: long enough to resolve a lost acknowledgement, and
	// never longer than the scope TTL.
	IdemRetention = 5 * time.Minute
)

type Scope struct{ Tenant, ID string }

func (s Scope) Valid() bool { return identity.ValidLabel(s.Tenant) && ValidIndex(s.ID) }

type ScopeMeta struct {
	Epoch   uint64 `json:"epoch"`
	Version uint64 `json:"version"`
}
type Record struct {
	ID         string               `json:"id"`
	Kind       string               `json:"kind"`
	BlindIndex string               `json:"blind_index"`
	Encrypted  keys.EncryptedRecord `json:"encrypted"`
	RestoredAt int64                `json:"restored_at,omitempty"` // Unix milliseconds, zero if absent.
}

func (r Record) Placeholder() string { return engine.Format(r.Kind, r.ID) }

type SnapshotPage struct {
	Meta       ScopeMeta
	Records    []Record
	NextCursor string
}
type ChangeBatch struct {
	Meta    ScopeMeta         `json:"meta"`
	Upserts map[string]Record `json:"upserts"`
	Deleted map[string]bool   `json:"deleted"`
}
type CommitRequest struct {
	IdemKey  []byte
	Epoch    uint64
	Reused   []string
	New      []Record
	LeaseTTL time.Duration
}

// CommitResult is compact: it names the lease and a digest of every committed
// (id, kind, blind index) instead of copying ciphertext. Callers compare the
// digest with MappingDigest over the mappings they sent and read records with
// Get when they need them.
type CommitResult struct {
	Meta    ScopeMeta `json:"meta"`
	LeaseID string    `json:"lease_id"`
	Digest  string    `json:"digest"`
	Count   int       `json:"count"`
	// ConflictingIDs is populated only on ErrConflict. A value-index race
	// alone does not mark any candidate ID as unusable.
	ConflictingIDs []string `json:"-"`
}

// Owner is a continuation binding. PrincipalIndex must be a tenant-keyed
// pseudonym, never the principal's original identifier.
type Owner struct {
	PrincipalIndex string `json:"principal_index"`
	ScopeID        string `json:"scope_id"`
	UpstreamRoute  string `json:"upstream_route"`
}

type Store interface {
	Meta(context.Context, Scope) (ScopeMeta, bool, error)
	Snapshot(ctx context.Context, s Scope, atVersion uint64, cursor string, limit int) (SnapshotPage, error)
	Changes(ctx context.Context, s Scope, sinceVersion uint64, limit int) (ChangeBatch, error)
	Get(context.Context, Scope, []string) (map[string]Record, error)
	GetByValueIndex(context.Context, Scope, []string) (map[string]string, error)
	Commit(context.Context, Scope, CommitRequest) (CommitResult, error)
	// CheckCommit returns the recorded result for the life of its lease or
	// IdemRetention (bounded by the scope TTL), whichever is longer.
	CheckCommit(context.Context, Scope, []byte) (CommitResult, bool, error)
	RenewLease(context.Context, Scope, string, time.Duration) error
	MarkRestored(context.Context, Scope, []string) error
	PutResponseOwner(context.Context, string, string, Owner, time.Duration) error
	GetResponseOwner(context.Context, string, string) (Owner, bool, error)
}

// LeaseReleaser is implemented by stores that can drop a lease before it
// expires, unpinning its mappings as soon as the request is done.
type LeaseReleaser interface {
	ReleaseLease(context.Context, Scope, string) error
}

type Retention struct {
	Capacity  int
	TTL       time.Duration
	ReplayTTL time.Duration
}
type Options struct {
	Default       Retention
	Tenants       map[string]Retention
	ChangeLimit   int
	MaxValueBytes int
	Sent          SentOptions
}

func DefaultRetention() Retention {
	return Retention{Capacity: 200000, TTL: 21 * 24 * time.Hour, ReplayTTL: 21 * 24 * time.Hour}
}

// Normalized fills unset options with their defaults.
func (o Options) Normalized() Options {
	o.Default = withDefaults(o.Default, DefaultRetention())
	o.Sent = o.Sent.Normalized()
	if o.ChangeLimit <= 0 {
		o.ChangeLimit = 1024
	}
	if o.MaxValueBytes <= 0 || o.MaxValueBytes > engine.MaxInput {
		o.MaxValueBytes = 64 << 10
	}
	tenants := make(map[string]Retention, len(o.Tenants))
	for tenant, v := range o.Tenants {
		tenants[tenant] = withDefaults(v, o.Default)
	}
	o.Tenants = tenants
	return o
}
func withDefaults(r, base Retention) Retention {
	if r.Capacity <= 0 {
		r.Capacity = base.Capacity
	}
	if r.TTL < time.Millisecond {
		r.TTL = base.TTL
	}
	if r.ReplayTTL < time.Millisecond {
		r.ReplayTTL = base.ReplayTTL
	}
	return r
}

// RetentionFor returns the retention that applies to a scope's tenant.
func (o Options) RetentionFor(s Scope) Retention {
	if r, ok := o.Tenants[s.Tenant]; ok {
		return r
	}
	return o.Default
}

// The functions below are the argument checks every Store implementation
// applies before touching state, so all backends accept and refuse the same
// input.

// ValidIndex reports whether s is a 32-byte lowercase hex index (scope id,
// blind index, lease id or owner index).
func ValidIndex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ValidateScope returns ErrUnavailable for a done context and ErrInvalid
// for a malformed scope.
func ValidateScope(ctx context.Context, s Scope) error {
	if ctx.Err() != nil {
		return ErrUnavailable
	}
	if !s.Valid() {
		return ErrInvalid
	}
	return nil
}

// ValidateIDs reports whether ids is one page of issuable placeholder ids.
func ValidateIDs(ids []string) bool {
	if len(ids) > MaxPage {
		return false
	}
	for _, id := range ids {
		if engine.CheckID(id) != nil {
			return false
		}
	}
	return true
}

// ValidateIndices reports whether indices is one page of valid indices.
func ValidateIndices(indices []string) bool {
	if len(indices) > MaxPage {
		return false
	}
	for _, i := range indices {
		if !ValidIndex(i) {
			return false
		}
	}
	return true
}

// ValidateCommit checks a commit request's bounds and record shapes.
func ValidateCommit(c CommitRequest, maxValueBytes int) error {
	if len(c.IdemKey) == 0 || len(c.IdemKey) > 256 || len(c.New) > MaxNew || len(c.Reused) > MaxReused ||
		c.LeaseTTL < time.Millisecond {
		return ErrInvalid
	}
	for _, id := range c.Reused {
		if engine.CheckID(id) != nil {
			return ErrInvalid
		}
	}
	for _, r := range c.New {
		// Two length prefixes, the Kind, and the GCM tag have fixed overhead.
		logicalBytes := len(r.Encrypted.Ciphertext) - 8 - len(r.Kind) - 16
		if engine.CheckID(r.ID) != nil || !engine.ValidKind(r.Kind) || !ValidIndex(r.BlindIndex) ||
			r.RestoredAt != 0 || r.Encrypted.KeyVersion == 0 || logicalBytes < 1 || logicalBytes > maxValueBytes {
			return ErrInvalid
		}
	}
	return nil
}

// ValidOwner checks the key of a continuation binding; ValidateOwner checks
// a whole binding and its TTL.
func ValidOwner(tenant, index string) bool { return identity.ValidLabel(tenant) && ValidIndex(index) }
func ValidateOwner(tenant, index string, o Owner, ttl time.Duration) bool {
	return ValidOwner(tenant, index) && ValidIndex(o.PrincipalIndex) && ValidIndex(o.ScopeID) && identity.ValidLabel(o.UpstreamRoute) && ttl >= time.Millisecond
}

// IdempotencyKey is the stored name of a commit's idempotency key.
func IdempotencyKey(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func cloneRecord(r Record) Record {
	r.Encrypted.Ciphertext = slices.Clone(r.Encrypted.Ciphertext)
	return r
}

// Mapped is the public identity of a committed mapping.
type Mapped struct{ ID, Kind, BlindIndex string }

// MappingDigest is the digest the store reports for a committed set. It is an
// integrity check against races and bugs, not against an adversarial store.
func MappingDigest(set []Mapped) string {
	sorted := slices.Clone(set)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	h := sha1.New()
	for _, m := range sorted {
		h.Write([]byte(m.ID + "\x00" + m.Kind + "\x00" + m.BlindIndex + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}
func idemUntil(now int64, lease time.Duration, r Retention) int64 {
	return now + max(lease.Milliseconds(), min(IdemRetention, r.TTL).Milliseconds())
}
