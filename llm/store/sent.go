package store

import (
	"context"
	"time"
)

// The sent-text memo remembers how each text node was masked the last time an
// upstream accepted it, so history is resent byte for byte and the upstream
// prompt cache keeps its prefix (gateway-plan §8.6). The Scope passed here is
// the memo's container: the filter uses one per tenant + principal, never one
// per client-chosen session, so the total size is bounded by configuration. The idea follows
// Magpie's sent memo (internal/redact/known.go, sent_file.go; MIT); the code
// here is written for the gateway's store.
//
// The store treats entries as opaque: a key is a keyed HMAC (hex) of the
// upstream identity, key name and logical text under the session-narrowed
// scope's sent key, and a value is
// the filter's encoding of masked places (offsets and placeholder ids) plus a
// keyed digest of the output. Neither holds or reveals a value.
//
// Entries live in two generations. Writes go to the current one; when it
// reaches half of the container's entry or byte budget, it becomes the old one and
// the previous old one is dropped. Reads look in both, and the filter writes an
// entry found only in the old generation again, so texts still in use survive
// the turnover. Both generations expire together after TTL without a write.

// SentKeyLen is the length of a memo key: 16 bytes in hex.
const (
	SentKeyLen      = 32
	MaxSentValue    = 64 << 10
	MaxSentBatch    = 1024
	sentGenerations = 2
)

type SentOptions struct {
	// Disabled turns the memo off: every text is masked with what is known now.
	Disabled bool
	// MaxEntries and MaxBytes bound one memo container across both
	// generations. The filter keeps one container per tenant + principal
	// (never per session, which clients choose), so Redis holds at most
	// principals x MaxBytes of counted memo bytes.
	MaxEntries int
	MaxBytes   int64
	// TTL is how long a scope's memo lives after its last write.
	TTL time.Duration
}

func DefaultSentOptions() SentOptions {
	return SentOptions{MaxEntries: 32768, MaxBytes: 4 << 20, TTL: 7 * 24 * time.Hour}
}

// Normalized fills unset memo options with their defaults.
func (o SentOptions) Normalized() SentOptions {
	d := DefaultSentOptions()
	if o.MaxEntries <= 0 {
		o.MaxEntries = d.MaxEntries
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = d.MaxBytes
	}
	if o.TTL < time.Millisecond {
		o.TTL = d.TTL
	}
	return o
}

// GenerationLimits are the bounds of one generation.
func (o SentOptions) GenerationLimits() (int, int64) {
	return o.MaxEntries / sentGenerations, o.MaxBytes / sentGenerations
}

// SentEntry is a remembered text. Old means it was found only in the older
// generation; the caller writes it again to keep it.
type SentEntry struct {
	Value []byte
	Old   bool
}

// SentStore holds the sent-text memo. Failures are never fatal to a request:
// the filter masks the text as if nothing were remembered.
type SentStore interface {
	GetSent(ctx context.Context, s Scope, keys []string) (map[string]SentEntry, error)
	// PutSent writes entries and refreshes the memo's TTL, also when entries
	// is empty.
	PutSent(ctx context.Context, s Scope, entries map[string][]byte) error
}

func validSentKey(k string) bool {
	if len(k) != SentKeyLen {
		return false
	}
	for _, c := range k {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ValidateSentKeys and ValidateSentEntries are the memo argument checks
// every SentStore implementation applies.
func ValidateSentKeys(ctx context.Context, s Scope, keys []string) error {
	if err := ValidateScope(ctx, s); err != nil {
		return err
	}
	if len(keys) > MaxSentBatch {
		return ErrInvalid
	}
	for _, k := range keys {
		if !validSentKey(k) {
			return ErrInvalid
		}
	}
	return nil
}

func ValidateSentEntries(ctx context.Context, s Scope, entries map[string][]byte) error {
	if err := ValidateScope(ctx, s); err != nil {
		return err
	}
	if len(entries) > MaxSentBatch {
		return ErrInvalid
	}
	for k, v := range entries {
		if !validSentKey(k) || len(v) == 0 || len(v) > MaxSentValue {
			return ErrInvalid
		}
	}
	return nil
}
