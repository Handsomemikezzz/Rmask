package store

import (
	"context"
	"sort"
	"sync"
	"time"
)

type storedRecord struct {
	Record
	Last  uint64 `json:"last"`
	Epoch uint64 `json:"epoch"`
}
type tombstone struct {
	Index string `json:"index"`
	Until int64  `json:"until"`
}
type lease struct {
	IDs   map[string]bool `json:"ids"`
	Until int64           `json:"until"`
}
type journalEntry struct {
	Upserts map[string]bool `json:"upserts"`
	Deleted map[string]bool `json:"deleted"`
}
type rememberedCommit struct {
	result CommitResult
	until  int64
}
type memoryScope struct {
	meta    ScopeMeta
	expires int64
	records map[string]storedRecord
	indices map[string]string
	tombs   map[string]tombstone
	leases  map[string]lease
	commits map[string]rememberedCommit
	journal map[uint64]journalEntry
	lru     uint64
	// sorted caches record IDs in order for one version, so paging a large
	// snapshot does not sort every ID for every page.
	sorted        []string
	sortedVersion uint64
	sortedValid   bool
}
type memoryOwner struct {
	owner   Owner
	expires int64
}

// MemoryStore is a concurrent in-process reference store.
type MemoryStore struct {
	mu     sync.Mutex
	opts   Options
	scopes map[Scope]*memoryScope
	owners map[[2]string]memoryOwner
	sent   map[Scope]*memorySent
	// hook receives every durable mutation (durable.go); failed is set once
	// it has refused one, and then every write fails.
	hook   func(Mutation) error
	failed bool
}

var (
	_ Store     = (*MemoryStore)(nil)
	_ SentStore = (*MemoryStore)(nil)
)

func NewMemory(o Options) *MemoryStore {
	return &MemoryStore{opts: o.Normalized(), scopes: make(map[Scope]*memoryScope), owners: make(map[[2]string]memoryOwner),
		sent: make(map[Scope]*memorySent)}
}
func (s *memoryScope) live(now int64) bool { return s != nil && s.expires > now }

func (m *MemoryStore) Meta(ctx context.Context, s Scope) (ScopeMeta, bool, error) {
	if err := ValidateScope(ctx, s); err != nil {
		return ScopeMeta{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	active := m.scopes[s]
	if !active.live(time.Now().UnixMilli()) {
		return ScopeMeta{}, false, nil
	}
	return active.meta, true, nil
}

func (m *MemoryStore) Snapshot(ctx context.Context, s Scope, version uint64, cursor string, limit int) (SnapshotPage, error) {
	if err := ValidateScope(ctx, s); err != nil {
		return SnapshotPage{}, err
	}
	if limit < 1 || limit > MaxPage || (cursor != "" && !ValidateIDs([]string{cursor})) {
		return SnapshotPage{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	active := m.scopes[s]
	if !active.live(time.Now().UnixMilli()) || active.meta.Version != version {
		return SnapshotPage{}, ErrEpoch
	}
	if !active.sortedValid || active.sortedVersion != version {
		all := make([]string, 0, len(active.records))
		for id := range active.records {
			all = append(all, id)
		}
		sort.Strings(all)
		active.sorted, active.sortedVersion, active.sortedValid = all, version, true
	}
	start := sort.SearchStrings(active.sorted, cursor)
	for start < len(active.sorted) && active.sorted[start] <= cursor {
		start++
	}
	ids := active.sorted[start:]
	page := SnapshotPage{Meta: active.meta}
	if len(ids) > limit {
		ids = ids[:limit:limit]
		page.NextCursor = ids[limit-1]
	}
	for _, id := range ids {
		page.Records = append(page.Records, cloneRecord(active.records[id].Record))
	}
	return page, nil
}

func (m *MemoryStore) Changes(ctx context.Context, s Scope, since uint64, limit int) (ChangeBatch, error) {
	if err := ValidateScope(ctx, s); err != nil {
		return ChangeBatch{}, err
	}
	if limit < 1 || limit > MaxPage {
		return ChangeBatch{}, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	active := m.scopes[s]
	if !active.live(time.Now().UnixMilli()) || since > active.meta.Version {
		return ChangeBatch{}, ErrEpoch
	}
	if active.meta.Version-since > uint64(limit) {
		return ChangeBatch{}, ErrCursorTooOld
	}
	change := ChangeBatch{Meta: active.meta, Upserts: make(map[string]Record), Deleted: make(map[string]bool)}
	touched := make(map[string]bool)
	for v := since; v < active.meta.Version; {
		v++
		e, ok := active.journal[v]
		if !ok {
			return ChangeBatch{}, ErrCursorTooOld
		}
		for id := range e.Upserts {
			touched[id] = true
		}
		for id := range e.Deleted {
			touched[id] = true
		}
		if len(touched) > limit {
			return ChangeBatch{}, ErrCursorTooOld
		}
	}
	for id := range touched {
		if r, ok := active.records[id]; ok {
			change.Upserts[id] = cloneRecord(r.Record)
		} else {
			change.Deleted[id] = true
		}
	}
	return change, nil
}

func (m *MemoryStore) Get(ctx context.Context, s Scope, ids []string) (map[string]Record, error) {
	if err := ValidateScope(ctx, s); err != nil {
		return nil, err
	}
	if !ValidateIDs(ids) {
		return nil, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	active := m.scopes[s]
	out := make(map[string]Record)
	if active.live(time.Now().UnixMilli()) {
		for _, id := range ids {
			if r, ok := active.records[id]; ok {
				out[id] = cloneRecord(r.Record)
			}
		}
	}
	return out, nil
}
func (m *MemoryStore) GetByValueIndex(ctx context.Context, s Scope, indices []string) (map[string]string, error) {
	if err := ValidateScope(ctx, s); err != nil {
		return nil, err
	}
	if !ValidateIndices(indices) {
		return nil, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	active := m.scopes[s]
	out := make(map[string]string)
	if active.live(time.Now().UnixMilli()) {
		for _, idx := range indices {
			if id, ok := active.indices[idx]; ok {
				out[idx] = id
			}
		}
	}
	return out, nil
}

func (m *MemoryStore) Commit(ctx context.Context, s Scope, c CommitRequest) (CommitResult, error) {
	if err := ValidateScope(ctx, s); err != nil {
		return CommitResult{}, err
	}
	if err := ValidateCommit(c, m.opts.MaxValueBytes); err != nil {
		return CommitResult{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed {
		return CommitResult{}, ErrUnavailable
	}

	now := time.Now().UnixMilli()
	active := m.scopes[s]
	r := m.opts.RetentionFor(s)
	idem := IdempotencyKey(c.IdemKey)
	fresh := !active.live(now)
	if fresh {
		if c.Epoch != 0 {
			return CommitResult{}, ErrEpoch
		}
		epoch := uint64(now)
		tombs := make(map[string]tombstone)
		if active != nil {
			epoch = max(epoch, active.meta.Epoch+1)
			for id, t := range active.tombs {
				if t.Until > now {
					tombs[id] = t
				}
			}
			if until := active.expires + r.ReplayTTL.Milliseconds(); until > now {
				for id, record := range active.records {
					tombs[id] = tombstone{record.BlindIndex, until}
				}
			}
		}
		active = &memoryScope{meta: ScopeMeta{Epoch: epoch}, records: make(map[string]storedRecord),
			indices: make(map[string]string), tombs: tombs, leases: make(map[string]lease),
			commits: make(map[string]rememberedCommit), journal: make(map[uint64]journalEntry)}
	} else {
		if saved := active.commits[idem]; saved.until > now {
			return saved.result, nil
		}
		if c.Epoch != active.meta.Epoch {
			return CommitResult{}, ErrEpoch
		}
	}
	refs := make(map[string]bool)
	for _, id := range c.Reused {
		if _, ok := active.records[id]; !ok {
			return CommitResult{}, ErrMissing
		}
		refs[id] = true
	}
	additions := make(map[string]Record)
	stagedIndex := make(map[string]string)
	var conflicting []string
	indexConflict := false
	for _, rec := range c.New {
		if old, ok := active.records[rec.ID]; ok && (old.BlindIndex != rec.BlindIndex || old.Kind != rec.Kind) {
			conflicting = append(conflicting, rec.ID)
		}
		if id := active.indices[rec.BlindIndex]; id != "" && id != rec.ID {
			indexConflict = true
		}
		if t := active.tombs[rec.ID]; t.Until > now && t.Index != rec.BlindIndex {
			conflicting = append(conflicting, rec.ID)
		}
		if other, ok := additions[rec.ID]; ok && (other.BlindIndex != rec.BlindIndex || other.Kind != rec.Kind) {
			conflicting = append(conflicting, rec.ID)
		}
		if id := stagedIndex[rec.BlindIndex]; id != "" && id != rec.ID {
			indexConflict = true
		}
		if _, ok := active.records[rec.ID]; !ok {
			additions[rec.ID] = rec
		}
		stagedIndex[rec.BlindIndex] = rec.ID
		refs[rec.ID] = true
	}
	if indexConflict || len(conflicting) != 0 {
		return CommitResult{ConflictingIDs: conflicting}, ErrConflict
	}
	evict := len(active.records) + len(additions) - r.Capacity
	var victims []storedRecord
	if evict > 0 {
		pinned := make(map[string]bool)
		for _, l := range active.leases {
			if l.Until > now {
				for id := range l.IDs {
					pinned[id] = true
				}
			}
		}
		for id, rec := range active.records {
			if !refs[id] && !pinned[id] {
				victims = append(victims, rec)
			}
		}
		if len(victims) < evict {
			return CommitResult{}, ErrCapacity
		}
		sort.Slice(victims, func(i, j int) bool {
			if victims[i].Last == victims[j].Last {
				return victims[i].ID < victims[j].ID
			}
			return victims[i].Last < victims[j].Last
		})
		victims = victims[:evict]
	}

	for id, l := range active.leases {
		if l.Until <= now {
			delete(active.leases, id)
		}
	}
	for id, t := range active.tombs {
		if t.Until <= now {
			delete(active.tombs, id)
		}
	}
	for id, saved := range active.commits {
		if saved.until <= now {
			delete(active.commits, id)
		}
	}
	changed := fresh || len(additions) != 0 || len(victims) != 0
	if changed {
		active.meta.Version++
		active.sortedValid = false
	}
	active.lru++
	event := journalEntry{Upserts: make(map[string]bool), Deleted: make(map[string]bool)}
	var mutation *ScopeMutation
	if m.hook != nil {
		mutation = &ScopeMutation{Scope: s, Reset: fresh, Tombs: make(map[string]Tombstone)}
	}
	for _, rec := range victims {
		active.tombs[rec.ID] = tombstone{rec.BlindIndex, now + r.ReplayTTL.Milliseconds()}
		delete(active.indices, rec.BlindIndex)
		delete(active.records, rec.ID)
		event.Deleted[rec.ID] = true
	}
	for id, rec := range additions {
		active.records[id] = storedRecord{Record: cloneRecord(rec), Epoch: active.meta.Epoch}
		active.indices[rec.BlindIndex] = id
		event.Upserts[id] = true
	}
	until := now + c.LeaseTTL.Milliseconds()
	set := make([]Mapped, 0, len(refs))
	for id := range refs {
		rec := active.records[id]
		rec.Last = active.lru
		active.records[id] = rec
		set = append(set, Mapped{id, rec.Kind, rec.BlindIndex})
	}
	result := CommitResult{Meta: active.meta, LeaseID: idem, Digest: MappingDigest(set), Count: len(set)}
	active.leases[idem] = lease{IDs: refs, Until: until}
	active.expires = max(active.expires, max(until, now+r.TTL.Milliseconds()))
	active.commits[idem] = rememberedCommit{result: result, until: idemUntil(now, c.LeaseTTL, r)}
	if changed {
		m.publish(active, event)
	}
	m.scopes[s] = active
	if mutation != nil {
		mutation.fill(active, fresh, victims, additions, refs)
		if err := m.emit(Mutation{Sync: changed, Scope: mutation}); err != nil {
			return CommitResult{}, err
		}
	}
	return result, nil
}
func (m *MemoryStore) publish(s *memoryScope, e journalEntry) {
	v := s.meta.Version
	s.journal[v] = e
	if v > uint64(m.opts.ChangeLimit) {
		delete(s.journal, v-uint64(m.opts.ChangeLimit))
	}
}
func (m *MemoryStore) CheckCommit(ctx context.Context, s Scope, key []byte) (CommitResult, bool, error) {
	if err := ValidateScope(ctx, s); err != nil {
		return CommitResult{}, false, err
	}
	if len(key) == 0 || len(key) > 256 {
		return CommitResult{}, false, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed {
		// A commit the hook refused is in memory but not durable.
		return CommitResult{}, false, ErrUnavailable
	}
	state := m.scopes[s]
	now := time.Now().UnixMilli()
	if !state.live(now) {
		return CommitResult{}, false, nil
	}
	r := state.commits[IdempotencyKey(key)]
	if r.until <= now {
		return CommitResult{}, false, nil
	}
	return r.result, true, nil
}
func (m *MemoryStore) RenewLease(ctx context.Context, s Scope, id string, ttl time.Duration) error {
	if err := ValidateScope(ctx, s); err != nil {
		return err
	}
	if !ValidIndex(id) || ttl < time.Millisecond {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UnixMilli()
	active := m.scopes[s]
	if !active.live(now) {
		return ErrMissing
	}
	l, ok := active.leases[id]
	if !ok || l.Until <= now {
		return ErrMissing
	}
	l.Until = max(l.Until, now+ttl.Milliseconds())
	active.leases[id] = l
	if recorded := active.commits[id]; recorded.until > now && recorded.until < l.Until {
		recorded.until = l.Until
		active.commits[id] = recorded
	}
	expires := active.expires
	active.expires = max(active.expires, l.Until, now+m.opts.RetentionFor(s).TTL.Milliseconds())
	if active.expires != expires && m.hook != nil {
		// Only the sliding TTL is durable here; a refused write fails later
		// writes, not the lease of a request in flight.
		_ = m.emit(Mutation{Scope: &ScopeMutation{Scope: s, Meta: active.meta, Expires: active.expires, LRU: active.lru}})
	}
	return nil
}
func (m *MemoryStore) ReleaseLease(ctx context.Context, s Scope, id string) error {
	if err := ValidateScope(ctx, s); err != nil {
		return err
	}
	if !ValidIndex(id) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if active := m.scopes[s]; active != nil {
		delete(active.leases, id)
	}
	return nil
}

func (m *MemoryStore) MarkRestored(ctx context.Context, s Scope, ids []string) error {
	if err := ValidateScope(ctx, s); err != nil {
		return err
	}
	if !ValidateIDs(ids) || len(ids) > MaxBatch {
		return ErrInvalid
	}
	if len(ids) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed {
		return ErrUnavailable
	}
	now := time.Now().UnixMilli()
	active := m.scopes[s]
	if !active.live(now) {
		return ErrMissing
	}
	for _, id := range ids {
		if _, ok := active.records[id]; !ok {
			return ErrMissing
		}
	}
	// Only records not yet marked change; marking nothing new keeps the
	// version and the change log as they are.
	event := journalEntry{Upserts: make(map[string]bool)}
	for _, id := range ids {
		if rec := active.records[id]; rec.RestoredAt == 0 {
			rec.RestoredAt = now
			active.records[id] = rec
			event.Upserts[id] = true
		}
	}
	if len(event.Upserts) == 0 {
		return nil
	}
	active.meta.Version++
	m.publish(active, event)
	if m.hook != nil {
		return m.emit(Mutation{Scope: &ScopeMutation{Scope: s, Meta: active.meta, Expires: active.expires, LRU: active.lru,
			Restored: sortedKeys(event.Upserts), RestoredAt: now}})
	}
	return nil
}
func (m *MemoryStore) PutResponseOwner(ctx context.Context, tenant, index string, o Owner, ttl time.Duration) error {
	if ctx.Err() != nil {
		return ErrUnavailable
	}
	if !ValidateOwner(tenant, index, o, ttl) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failed {
		return ErrUnavailable
	}
	now := time.Now().UnixMilli()
	key := [2]string{tenant, index}
	old := m.owners[key]
	if old.expires > now && old.owner != o {
		return ErrConflict
	}
	until := now + max(ttl, m.opts.RetentionFor(Scope{Tenant: tenant}).TTL).Milliseconds()
	m.owners[key] = memoryOwner{o, max(until, old.expires)}
	if m.hook != nil {
		return m.emit(Mutation{Owner: &OwnerMutation{Tenant: tenant, Index: index, Owner: o, Expires: m.owners[key].expires}})
	}
	return nil
}
func (m *MemoryStore) GetResponseOwner(ctx context.Context, tenant, index string) (Owner, bool, error) {
	if ctx.Err() != nil {
		return Owner{}, false, ErrUnavailable
	}
	if !ValidOwner(tenant, index) {
		return Owner{}, false, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := [2]string{tenant, index}
	b := m.owners[key]
	if b.expires <= time.Now().UnixMilli() {
		delete(m.owners, key)
		return Owner{}, false, nil
	}
	return b.owner, true, nil
}
