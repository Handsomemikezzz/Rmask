package known

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"

	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/store"
)

type Options struct {
	MaxEntries     int
	MaxValueBytes  int
	TenantBytes    int64
	TotalBytes     int64
	SnapshotPage   int
	ChangeLimit    int
	LoadTimeout    time.Duration
	ResyncInterval time.Duration
}

func DefaultOptions() Options {
	return Options{MaxEntries: 200000, MaxValueBytes: 64 << 10, TenantBytes: 128 << 20, TotalBytes: 512 << 20,
		SnapshotPage: 256, ChangeLimit: 512, LoadTimeout: 15 * time.Second, ResyncInterval: time.Second}
}
func (o Options) normalized() Options {
	d := DefaultOptions()
	if o.MaxEntries <= 0 {
		o.MaxEntries = d.MaxEntries
	}
	if o.MaxValueBytes <= 0 {
		o.MaxValueBytes = d.MaxValueBytes
	}
	if o.TenantBytes <= 0 {
		o.TenantBytes = d.TenantBytes
	}
	if o.TotalBytes <= 0 {
		o.TotalBytes = d.TotalBytes
	}
	if o.SnapshotPage <= 0 {
		o.SnapshotPage = d.SnapshotPage
	}
	if o.ChangeLimit <= 0 {
		o.ChangeLimit = d.ChangeLimit
	}
	o.SnapshotPage = min(o.SnapshotPage, 1024)
	o.ChangeLimit = min(o.ChangeLimit, 1024)
	if o.LoadTimeout <= 0 {
		o.LoadTimeout = d.LoadTimeout
	}
	if o.ResyncInterval <= 0 {
		o.ResyncInterval = d.ResyncInterval
	}
	return o
}

type cached struct {
	scope      store.Scope
	meta       store.ScopeMeta
	key        keys.Key
	index      *view
	bytes      int64
	lastResync time.Time
}
type flight struct {
	done  chan struct{}
	meta  store.ScopeMeta
	key   keys.Key
	value *cached
	err   error
}

// Cache keeps lifecycle decisions and byte accounts under one mutex. Matcher
// snapshots already handed to a request remain immutable after eviction.
type Cache struct {
	store       store.Store
	opts        Options
	mu          sync.Mutex
	lru         list.List
	entries     map[store.Scope]*list.Element
	flights     map[store.Scope]*flight
	tenantBytes map[string]int64
	total       int64
}

func New(s store.Store, o Options) *Cache {
	return &Cache{store: s, opts: o.normalized(), entries: make(map[store.Scope]*list.Element),
		flights: make(map[store.Scope]*flight), tenantBytes: make(map[string]int64)}
}

// Load reads authoritative metadata once and obtains the matching version.
func (c *Cache) Load(ctx context.Context, s store.Scope, ring *keys.TenantKeys, force bool) (Matcher, store.ScopeMeta, error) {
	meta, ok, err := c.store.Meta(ctx, s)
	if err != nil {
		return Matcher{}, store.ScopeMeta{}, err
	}
	m, err := c.At(ctx, s, meta, ok, ring, force)
	return m, meta, err
}

// At builds or obtains exactly the requested snapshot. A version change
// during loading returns ErrEpoch so the caller can restart its analysis.
func (c *Cache) At(ctx context.Context, s store.Scope, meta store.ScopeMeta, exists bool, ring *keys.TenantKeys, force bool) (Matcher, error) {
	if ctx.Err() != nil {
		return Matcher{}, store.ErrUnavailable
	}
	if !s.Valid() || ring == nil || ring.Tenant() != s.Tenant {
		return Matcher{}, store.ErrInvalid
	}
	if !exists {
		// A concurrent request may already have published a newer entry.
		// Do not discard it based on an earlier miss.
		return Matcher{}, nil
	}
	key := ring.ScopeIndexHMACKey(s.ID)
	for {
		c.mu.Lock()
		oldElem := c.entries[s]
		var old *cached
		if oldElem != nil {
			old = oldElem.Value.(*cached)
			if old.meta == meta && old.key == key {
				c.lru.MoveToFront(oldElem)
				c.mu.Unlock()
				return Matcher{key: key, index: old.index, force: force}, nil
			}
		}
		if f := c.flights[s]; f != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return Matcher{}, store.ErrUnavailable
			case <-f.done:
				if f.meta == meta && f.key == key {
					if f.err != nil {
						return Matcher{}, f.err
					}
					return Matcher{key: key, index: f.value.index, force: force}, nil
				}
				continue
			}
		}
		f := &flight{done: make(chan struct{}), meta: meta, key: key}
		c.flights[s] = f
		c.mu.Unlock()

		loadCtx, cancel := context.WithTimeout(ctx, c.opts.LoadTimeout)
		f.value, f.err = c.build(loadCtx, s, meta, ring, key, old)
		cancel()
		c.mu.Lock()
		if f.err == nil {
			c.publish(f.value)
		}
		delete(c.flights, s)
		close(f.done)
		c.mu.Unlock()

		if f.err != nil {
			return Matcher{}, f.err
		}
		return Matcher{key: key, index: f.value.index, force: force}, nil
	}
}
func (c *Cache) budget(n int) bool {
	bytes := bytesPerEntry*int64(n) + 256
	return n <= c.opts.MaxEntries && bytes <= min(c.opts.TenantBytes, c.opts.TotalBytes)
}
func (c *Cache) build(ctx context.Context, s store.Scope, meta store.ScopeMeta, ring *keys.TenantKeys, key keys.Key, old *cached) (*cached, error) {
	next := &cached{scope: s, meta: meta, key: key}
	roll := rollingBase(key)
	if old != nil && old.meta.Epoch == meta.Epoch && old.key == key && old.meta.Version < meta.Version {
		c.mu.Lock()
		next.lastResync = old.lastResync
		c.mu.Unlock()
		batch, err := c.store.Changes(ctx, s, old.meta.Version, c.opts.ChangeLimit)
		switch {
		case err == nil:
			if batch.Meta != meta {
				return nil, store.ErrEpoch
			}
			upserts := make(map[string]entry, len(batch.Upserts))
			for id, r := range batch.Upserts {
				v, err := readEntry(r, s, ring, key, c.opts.MaxValueBytes, roll)
				if err != nil {
					return nil, err
				}
				upserts[id] = v
			}
			next.index = old.index.apply(upserts, batch.Deleted)
		case errors.Is(err, store.ErrCursorTooOld):
			c.mu.Lock()
			now := time.Now()
			if !old.lastResync.IsZero() && now.Sub(old.lastResync) < c.opts.ResyncInterval {
				c.mu.Unlock()
				return nil, store.ErrUnavailable
			}
			old.lastResync = now
			next.lastResync = now
			c.mu.Unlock()
		default:
			return nil, err
		}
	}
	if next.index == nil {
		entries := make(map[string]entry)
		cursor := ""
		for {
			page, err := c.store.Snapshot(ctx, s, meta.Version, cursor, c.opts.SnapshotPage)
			if err != nil {
				return nil, err
			}
			if page.Meta != meta {
				return nil, store.ErrEpoch
			}
			for _, r := range page.Records {
				if !c.budget(len(entries) + 1) {
					return nil, store.ErrUnavailable
				}
				v, err := readEntry(r, s, ring, key, c.opts.MaxValueBytes, roll)
				if err != nil {
					return nil, err
				}
				entries[r.ID] = v
			}
			if page.NextCursor == "" {
				break
			}
			if page.NextCursor <= cursor {
				return nil, store.ErrUnavailable
			}
			cursor = page.NextCursor
		}
		next.index = newView(entries, roll)
	}
	n := next.index.size()
	if ctx.Err() != nil || !c.budget(n) {
		return nil, store.ErrUnavailable
	}
	next.bytes = bytesPerEntry*int64(n) + 256
	return next, nil
}
func (c *Cache) publish(next *cached) {
	if old := c.entries[next.scope]; old != nil {
		existing := old.Value.(*cached)
		if existing.meta.Epoch > next.meta.Epoch ||
			(existing.meta.Epoch == next.meta.Epoch && existing.meta.Version > next.meta.Version) {
			return
		}
		c.remove(old)
	}
	for c.tenantBytes[next.scope.Tenant]+next.bytes > c.opts.TenantBytes {
		for elem := c.lru.Back(); elem != nil; elem = elem.Prev() {
			if elem.Value.(*cached).scope.Tenant == next.scope.Tenant {
				c.remove(elem)
				break
			}
		}
	}
	for c.total+next.bytes > c.opts.TotalBytes {
		c.remove(c.lru.Back())
	}
	c.entries[next.scope] = c.lru.PushFront(next)
	c.tenantBytes[next.scope.Tenant] += next.bytes
	c.total += next.bytes
}
func (c *Cache) remove(elem *list.Element) {
	old := elem.Value.(*cached)
	delete(c.entries, old.scope)
	c.lru.Remove(elem)
	c.total -= old.bytes
	c.tenantBytes[old.scope.Tenant] -= old.bytes
	if c.tenantBytes[old.scope.Tenant] == 0 {
		delete(c.tenantBytes, old.scope.Tenant)
	}
}
