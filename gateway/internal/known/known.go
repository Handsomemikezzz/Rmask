// Package known builds versioned, immutable matchers from encrypted mappings.
package known

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"maps"
	"sort"
	"unicode/utf8"

	"rmask/core/engine"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/store"
)

const bytesPerEntry int64 = 320

// entry holds only derived matching material and public mapping metadata.
type entry struct {
	id       string
	size     int
	roll     uint64
	blind    [32]byte
	normal   bool
	repeat   bool // repeatable: the ordinary residual rule applies too
	restored bool
}
type lengthGroup struct {
	size   int
	power  uint64
	hashes map[uint64][]entry
}

// index is immutable once built.
type index struct {
	entries map[string]entry
	groups  []lengthGroup
}

// view is an immutable base index plus a bounded delta. Applying a change
// copies only the delta and the hidden set (O(changes)); the base is rebuilt
// only when the delta grows past a fraction of it.
type view struct {
	*index
	delta  *index
	hidden map[string]bool // base IDs deleted or superseded by the delta
	roll   uint64          // the scope's keyed rolling-hash base
}

func (v *view) size() int { return len(v.entries) - len(v.hidden) + len(v.delta.entries) }

type Matcher struct {
	key   keys.Key
	index *view
	force bool
}

var _ engine.KnownMatcher = (*Matcher)(nil)

// rollingBase derives an odd multiplier from the scope's index key, so the
// resident rolling hashes cannot be inverted without that key.
func rollingBase(key keys.Key) uint64 {
	h := hmac.New(sha256.New, key[:])
	_, _ = h.Write([]byte("rmask-known-rolling-v1"))
	return binary.BigEndian.Uint64(h.Sum(nil)) | 1
}

func readEntry(r store.Record, scope store.Scope, ring *keys.TenantKeys, key keys.Key, maxValue int, roll uint64) (entry, error) {
	if len(r.Encrypted.Ciphertext) > maxValue+1024 {
		return entry{}, store.ErrUnavailable
	}
	kind, value, err := ring.Decrypt(scope.ID, r.Placeholder(), r.Encrypted)
	if err != nil || kind != r.Kind || len(value) > maxValue || !utf8.ValidString(value) {
		return entry{}, store.ErrUnavailable
	}
	blind := keys.BlindIndex(key, value)
	expected, err := hex.DecodeString(r.BlindIndex)
	if err != nil || !hmac.Equal(expected, blind[:]) {
		return entry{}, store.ErrUnavailable
	}
	return entry{id: r.ID, size: len(value), roll: rollingHash(value, roll), blind: blind,
		normal: len(value) >= 8 && engine.HasLeakedValue(value, value, false),
		repeat: engine.HasLeakedValue(value, value, false), restored: r.RestoredAt != 0}, nil
}
func makeIndex(entries map[string]entry, roll uint64) *index {
	groups := make(map[int]map[uint64][]entry)
	for _, v := range entries {
		if !v.normal && (!v.restored || v.size < 2) {
			continue
		}
		if groups[v.size] == nil {
			groups[v.size] = make(map[uint64][]entry)
		}
		groups[v.size][v.roll] = append(groups[v.size][v.roll], v)
	}
	idx := &index{entries: entries}
	for n, hashes := range groups {
		power := uint64(1)
		for range n - 1 {
			power *= roll
		}
		for _, entryList := range hashes {
			sort.Slice(entryList, func(i, j int) bool { return entryList[i].id < entryList[j].id })
		}
		idx.groups = append(idx.groups, lengthGroup{size: n, power: power, hashes: hashes})
	}
	sort.Slice(idx.groups, func(i, j int) bool { return idx.groups[i].size < idx.groups[j].size })
	return idx
}
func newView(entries map[string]entry, roll uint64) *view {
	return &view{index: makeIndex(entries, roll), delta: makeIndex(map[string]entry{}, roll), hidden: map[string]bool{}, roll: roll}
}

// apply returns a new view with the changes; the receiver is unchanged.
func (v *view) apply(upserts map[string]entry, deleted map[string]bool) *view {
	hidden := maps.Clone(v.hidden)
	delta := maps.Clone(v.delta.entries)
	for id := range deleted {
		delete(delta, id)
		if _, ok := v.entries[id]; ok {
			hidden[id] = true
		}
	}
	for id, e := range upserts {
		if _, ok := v.entries[id]; ok {
			hidden[id] = true
		}
		delta[id] = e
	}
	if len(delta)+len(hidden) > max(256, len(v.entries)/8) {
		all := make(map[string]entry, len(v.entries)-len(hidden)+len(delta))
		for id, e := range v.entries {
			if !hidden[id] {
				all[id] = e
			}
		}
		maps.Copy(all, delta)
		return newView(all, v.roll)
	}
	return &view{index: v.index, delta: makeIndex(delta, v.roll), hidden: hidden, roll: v.roll}
}

func rollingHash(text string, roll uint64) uint64 {
	var h uint64
	for i := range len(text) {
		h = h*roll + uint64(text[i])
	}
	return h
}
func alnum(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' }
func word(b byte) bool  { return alnum(b) || b == '_' }
func bounded(text string, a, b int, wordByte func(byte) bool) bool {
	return (a == 0 || !wordByte(text[a-1]) || !wordByte(text[a])) &&
		(b == len(text) || !wordByte(text[b]) || !wordByte(text[b-1]))
}
func (m Matcher) Match(text string) ([]engine.KnownMatch, error) {
	if m.index == nil {
		return nil, nil
	}
	out := m.match(text, m.index.index, m.index.hidden, nil)
	return m.match(text, m.index.delta, nil, out), nil
}

func (m Matcher) match(text string, idx *index, hidden map[string]bool, out []engine.KnownMatch) []engine.KnownMatch {
	roll := m.index.roll
	for _, g := range idx.groups {
		n := g.size
		if n > len(text) {
			break
		}
		h := rollingHash(text[:n], roll)
		for a := 0; ; a++ {
			b := a + n
			if candidates := g.hashes[h]; len(candidates) > 0 {
				var blind [32]byte
				calculated := false
				for _, e := range candidates {
					if hidden[e.id] {
						continue
					}
					force := !e.normal && e.restored && m.force
					if !e.normal && !force {
						continue
					}
					// Forced matches mirror engine.forcedAt: word boundaries,
					// or wherever the ordinary residual rule would apply.
					forcedOK := bounded(text, a, b, word) || e.repeat && (n >= 12 || bounded(text, a, b, alnum))
					if force && !forcedOK || !force && n < 12 && !bounded(text, a, b, alnum) {
						continue
					}
					if !calculated {
						blind = keys.BlindIndex(m.key, text[a:b])
						calculated = true
					}
					if hmac.Equal(blind[:], e.blind[:]) {
						out = append(out, engine.KnownMatch{Start: a, End: b, ID: e.id, Force: force})
					}
				}
			}
			if b == len(text) {
				break
			}
			h = (h-uint64(text[a])*g.power)*roll + uint64(text[b])
		}
	}
	return out
}
