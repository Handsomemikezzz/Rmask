package store

import (
	"context"
	"slices"
	"time"
)

type memorySentGen struct {
	entries map[string][]byte
	bytes   int64
}

type memorySent struct {
	cur, old memorySentGen
	expires  int64
}

func (m *MemoryStore) GetSent(ctx context.Context, s Scope, keys []string) (map[string]SentEntry, error) {
	if err := ValidateSentKeys(ctx, s, keys); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]SentEntry)
	memo := m.sent[s]
	if memo == nil || memo.expires <= time.Now().UnixMilli() {
		return out, nil
	}
	for _, k := range keys {
		if v, ok := memo.cur.entries[k]; ok {
			out[k] = SentEntry{Value: slices.Clone(v)}
		} else if v, ok := memo.old.entries[k]; ok {
			out[k] = SentEntry{Value: slices.Clone(v), Old: true}
		}
	}
	return out, nil
}

func (m *MemoryStore) PutSent(ctx context.Context, s Scope, entries map[string][]byte) error {
	if err := ValidateSentEntries(ctx, s, entries); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UnixMilli()
	memo := m.sent[s]
	if memo == nil || memo.expires <= now {
		memo = &memorySent{}
		m.sent[s] = memo
	}
	maxEntries, maxBytes := m.opts.Sent.GenerationLimits()
	for _, k := range sortedKeys(entries) {
		v := entries[k]
		size := int64(len(k) + len(v))
		if maxEntries < 1 || size > maxBytes {
			continue
		}
		prev, exists := memo.cur.entries[k]
		if exists && slices.Equal(prev, v) {
			continue
		}
		delta, add := size, 1
		if exists {
			delta, add = int64(len(v)-len(prev)), 0
		}
		if len(memo.cur.entries)+add > maxEntries || memo.cur.bytes+delta > maxBytes {
			memo.old, memo.cur = memo.cur, memorySentGen{}
			delta = size
		}
		if memo.cur.entries == nil {
			memo.cur.entries = make(map[string][]byte)
		}
		memo.cur.entries[k] = slices.Clone(v)
		memo.cur.bytes += delta
	}
	memo.expires = now + m.opts.Sent.TTL.Milliseconds()
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
