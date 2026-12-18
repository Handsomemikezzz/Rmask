package store

import (
	"slices"
	"sort"
	"time"

	"rmask/core/engine"
)

// A MemoryStore can back a durable store: SetMutationHook reports every
// change to its durable state as a Mutation, Apply replays mutations into an
// empty store, and Dump writes the current durable state as mutations (for
// compaction). Mutations carry only what the store already holds:
// ciphertext, blind indices, placeholder ids, owner bindings and times,
// never a value. Leases, idempotency records and the change log are not
// durable: they belong to requests in flight, and a new process has none.

// Mutation is one durable change. Exactly one of Scope and Owner is set.
type Mutation struct {
	// Sync is set when the change must be durable before the store call
	// returns: a commit that added or evicted mappings or started the scope
	// over (commit-before-forward). Other mutations may be written lazily.
	Sync  bool           `json:"-"`
	Scope *ScopeMutation `json:"scope,omitempty"`
	Owner *OwnerMutation `json:"owner,omitempty"`
}

// ScopeMutation is applied in field order: Reset, Tombs, Deleted, Records,
// Touched, Restored; then Meta, Expires and LRU replace the scope's values.
type ScopeMutation struct {
	Scope   Scope     `json:"scope"`
	Meta    ScopeMeta `json:"meta"`
	Expires int64     `json:"expires"`
	LRU     uint64    `json:"lru"`
	// Reset drops the scope's records and tombstones first.
	Reset   bool                 `json:"reset,omitempty"`
	Tombs   map[string]Tombstone `json:"tombs,omitempty"`
	Deleted []string             `json:"deleted,omitempty"`
	Records []DurableRecord      `json:"records,omitempty"`
	// Touched records take LRU as their last use.
	Touched    []string `json:"touched,omitempty"`
	Restored   []string `json:"restored,omitempty"`
	RestoredAt int64    `json:"restored_at,omitempty"`
}

// DurableRecord is a mapping with its last use and the epoch it joined.
type DurableRecord struct {
	Record
	Last  uint64 `json:"last"`
	Epoch uint64 `json:"epoch"`
}

// Tombstone keeps an evicted id bound to its blind index until Until (Unix
// milliseconds), so the id is never issued for another value meanwhile.
type Tombstone struct {
	Index string `json:"index"`
	Until int64  `json:"until"`
}

// OwnerMutation sets a continuation binding and its expiry.
type OwnerMutation struct {
	Tenant  string `json:"tenant"`
	Index   string `json:"index"`
	Owner   Owner  `json:"owner"`
	Expires int64  `json:"expires"`
}

// SetMutationHook makes the store report each durable change to hook, with
// the store locked, after the change is applied in memory and before the call
// returns. If hook returns an error, the call fails with ErrUnavailable and
// so does every later Commit, CheckCommit, MarkRestored and PutResponseOwner:
// the state in memory may then hold a change that is not durable, so nothing
// may be confirmed from it. Reads keep working for requests in flight. Set
// the hook before the store is used.
func (m *MemoryStore) SetMutationHook(hook func(Mutation) error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hook = hook
}

func (m *MemoryStore) emit(mutation Mutation) error {
	if m.failed {
		return ErrUnavailable
	}
	if err := m.hook(mutation); err != nil {
		m.failed = true
		return ErrUnavailable
	}
	return nil
}

func (sm *ScopeMutation) fill(active *memoryScope, fresh bool, victims []storedRecord, additions map[string]Record, refs map[string]bool) {
	sm.Meta, sm.Expires, sm.LRU = active.meta, active.expires, active.lru
	if fresh {
		for id, t := range active.tombs {
			sm.Tombs[id] = Tombstone(t)
		}
	}
	for _, v := range victims {
		sm.Deleted = append(sm.Deleted, v.ID)
		sm.Tombs[v.ID] = Tombstone(active.tombs[v.ID])
	}
	for _, id := range sortedKeys(additions) {
		sm.Records = append(sm.Records, durable(active.records[id]))
	}
	for _, id := range sortedKeys(refs) {
		if _, added := additions[id]; !added {
			sm.Touched = append(sm.Touched, id)
		}
	}
}

func durable(r storedRecord) DurableRecord {
	return DurableRecord{Record: cloneRecord(r.Record), Last: r.Last, Epoch: r.Epoch}
}

func validMutation(mutation Mutation) bool {
	if (mutation.Scope == nil) == (mutation.Owner == nil) {
		return false
	}
	if o := mutation.Owner; o != nil {
		return ValidateOwner(o.Tenant, o.Index, o.Owner, time.Millisecond)
	}
	sm := mutation.Scope
	if !sm.Scope.Valid() || sm.Meta.Epoch == 0 {
		return false
	}
	for id, t := range sm.Tombs {
		if engine.CheckID(id) != nil || !ValidIndex(t.Index) {
			return false
		}
	}
	for _, list := range [][]string{sm.Deleted, sm.Touched, sm.Restored} {
		for _, id := range list {
			if engine.CheckID(id) != nil {
				return false
			}
		}
	}
	for _, r := range sm.Records {
		if engine.CheckID(r.ID) != nil || !engine.ValidKind(r.Kind) || !ValidIndex(r.BlindIndex) ||
			r.Encrypted.KeyVersion == 0 || len(r.Encrypted.Ciphertext) == 0 {
			return false
		}
	}
	return true
}

// Apply replays one mutation, as reported by the hook or written by Dump,
// without reporting it. A malformed mutation returns ErrInvalid and changes
// nothing.
func (m *MemoryStore) Apply(mutation Mutation) error {
	if !validMutation(mutation) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if o := mutation.Owner; o != nil {
		m.owners[[2]string{o.Tenant, o.Index}] = memoryOwner{o.Owner, o.Expires}
		return nil
	}
	sm := mutation.Scope
	active := m.scopes[sm.Scope]
	if active == nil || sm.Reset {
		active = &memoryScope{records: make(map[string]storedRecord), indices: make(map[string]string),
			tombs: make(map[string]tombstone), leases: make(map[string]lease),
			commits: make(map[string]rememberedCommit), journal: make(map[uint64]journalEntry)}
		m.scopes[sm.Scope] = active
	}
	for id, t := range sm.Tombs {
		active.tombs[id] = tombstone(t)
	}
	for _, id := range sm.Deleted {
		if r, ok := active.records[id]; ok {
			delete(active.indices, r.BlindIndex)
			delete(active.records, id)
		}
	}
	for _, r := range sm.Records {
		if old, ok := active.records[r.ID]; ok && active.indices[old.BlindIndex] == r.ID {
			delete(active.indices, old.BlindIndex)
		}
		active.records[r.ID] = storedRecord{Record: cloneRecord(r.Record), Last: r.Last, Epoch: r.Epoch}
		active.indices[r.BlindIndex] = r.ID
	}
	for _, id := range sm.Touched {
		if r, ok := active.records[id]; ok {
			r.Last = sm.LRU
			active.records[id] = r
		}
	}
	for _, id := range sm.Restored {
		if r, ok := active.records[id]; ok && r.RestoredAt == 0 {
			r.RestoredAt = sm.RestoredAt
			active.records[id] = r
		}
	}
	active.meta, active.expires, active.lru = sm.Meta, sm.Expires, sm.LRU
	active.sortedValid = false
	return nil
}

// dumpChunk bounds the records or tombstones in one dumped mutation.
const dumpChunk = 512

// Dump writes the durable state as mutations that Apply turns back into the
// same state: every scope whose mappings or tombstones still matter (live,
// or expired within its replay window) and every live owner binding. The
// store is locked while it runs.
func (m *MemoryStore) Dump(write func(Mutation) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UnixMilli()
	scopes := make([]Scope, 0, len(m.scopes))
	for s := range m.scopes {
		scopes = append(scopes, s)
	}
	sort.Slice(scopes, func(i, j int) bool {
		if scopes[i].Tenant != scopes[j].Tenant {
			return scopes[i].Tenant < scopes[j].Tenant
		}
		return scopes[i].ID < scopes[j].ID
	})
	for _, s := range scopes {
		active := m.scopes[s]
		tombs := make(map[string]Tombstone)
		for id, t := range active.tombs {
			if t.Until > now {
				tombs[id] = Tombstone(t)
			}
		}
		keepRecords := active.expires+m.opts.RetentionFor(s).ReplayTTL.Milliseconds() > now
		if !keepRecords && len(tombs) == 0 {
			continue
		}
		head := ScopeMutation{Scope: s, Meta: active.meta, Expires: active.expires, LRU: active.lru, Reset: true}
		if err := write(Mutation{Scope: &head}); err != nil {
			return err
		}
		next := func() *ScopeMutation {
			return &ScopeMutation{Scope: s, Meta: active.meta, Expires: active.expires, LRU: active.lru}
		}
		if keepRecords {
			chunk := next()
			for _, id := range sortedKeys(active.records) {
				chunk.Records = append(chunk.Records, durable(active.records[id]))
				if len(chunk.Records) == dumpChunk {
					if err := write(Mutation{Scope: chunk}); err != nil {
						return err
					}
					chunk = next()
				}
			}
			if len(chunk.Records) != 0 {
				if err := write(Mutation{Scope: chunk}); err != nil {
					return err
				}
			}
		}
		chunk := next()
		chunk.Tombs = make(map[string]Tombstone)
		for _, id := range sortedKeys(tombs) {
			chunk.Tombs[id] = tombs[id]
			if len(chunk.Tombs) == dumpChunk {
				if err := write(Mutation{Scope: chunk}); err != nil {
					return err
				}
				chunk = next()
				chunk.Tombs = make(map[string]Tombstone)
			}
		}
		if len(chunk.Tombs) != 0 {
			if err := write(Mutation{Scope: chunk}); err != nil {
				return err
			}
		}
	}
	owners := make([][2]string, 0, len(m.owners))
	for key, o := range m.owners {
		if o.expires > now {
			owners = append(owners, key)
		}
	}
	sort.Slice(owners, func(i, j int) bool {
		if owners[i][0] != owners[j][0] {
			return owners[i][0] < owners[j][0]
		}
		return owners[i][1] < owners[j][1]
	})
	for _, key := range owners {
		o := m.owners[key]
		if err := write(Mutation{Owner: &OwnerMutation{Tenant: key[0], Index: key[1], Owner: o.owner, Expires: o.expires}}); err != nil {
			return err
		}
	}
	return nil
}

// SentState is one memo container: both generations and the expiry. Keys
// are keyed hashes and values the filter's encoding of masked places; the
// memo is not authoritative, so a durable store may save it lazily.
type SentState struct {
	Scope   Scope             `json:"scope"`
	Current map[string][]byte `json:"current"`
	Old     map[string][]byte `json:"old"`
	Expires int64             `json:"expires"`
}

// ExportSent copies every live memo container.
func (m *MemoryStore) ExportSent() []SentState {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UnixMilli()
	var out []SentState
	for s, memo := range m.sent {
		if memo.expires <= now {
			continue
		}
		state := SentState{Scope: s, Current: make(map[string][]byte), Old: make(map[string][]byte), Expires: memo.expires}
		for k, v := range memo.cur.entries {
			state.Current[k] = slices.Clone(v)
		}
		for k, v := range memo.old.entries {
			state.Old[k] = slices.Clone(v)
		}
		out = append(out, state)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope.Tenant != out[j].Scope.Tenant {
			return out[i].Scope.Tenant < out[j].Scope.Tenant
		}
		return out[i].Scope.ID < out[j].Scope.ID
	})
	return out
}

// ImportSent replaces the memo with states (expired ones are skipped). A
// malformed state returns ErrInvalid and changes nothing.
func (m *MemoryStore) ImportSent(states []SentState) error {
	for _, state := range states {
		if !state.Scope.Valid() {
			return ErrInvalid
		}
		for _, gen := range []map[string][]byte{state.Current, state.Old} {
			for k, v := range gen {
				if !validSentKey(k) || len(v) == 0 || len(v) > MaxSentValue {
					return ErrInvalid
				}
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UnixMilli()
	sent := make(map[Scope]*memorySent)
	for _, state := range states {
		if state.Expires <= now {
			continue
		}
		memo := &memorySent{expires: state.Expires}
		for _, pair := range []struct {
			gen *memorySentGen
			in  map[string][]byte
		}{{&memo.cur, state.Current}, {&memo.old, state.Old}} {
			pair.gen.entries = make(map[string][]byte, len(pair.in))
			for k, v := range pair.in {
				pair.gen.entries[k] = slices.Clone(v)
				pair.gen.bytes += int64(len(k) + len(v))
			}
		}
		sent[state.Scope] = memo
	}
	m.sent = sent
	return nil
}
