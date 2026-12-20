package main

import (
	"path/filepath"
	"sync"
	"time"

	"rmask/app/internal/statsdb"
	"rmask/llm/audit"
)

const statsDBFile = "stats.db"

// ProxyStatsHistory is the persisted historical stats returned to the UI.
// It contains counts only: never values, placeholders, credentials or custom
// rule names.
type ProxyStatsHistory struct {
	Window    string               `json:"window"`
	Available bool                 `json:"available"`
	Totals    statsdb.Totals       `json:"totals"`
	Daily     []statsdb.DailyPoint `json:"daily"`
}

// statsHandle owns the lazy-opened, fail-open SQLite stats store. SQLite WAL
// with MaxOpenConns(1) already serializes single-row upserts in <0.2ms, and
// local invokes OnEvent after writing the HTTP response, so no worker goroutine
// or channel is needed.
type statsHandle struct {
	mu     sync.Mutex
	store  *statsdb.Store
	opened bool
}

func (a *App) statsStore() *statsdb.Store {
	a.mu.Lock()
	dir := a.dataDir
	a.mu.Unlock()

	h := &a.stats
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.opened && dir != "" {
		h.opened = true
		if st, err := statsdb.Open(filepath.Join(dir, statsDBFile)); err == nil {
			h.store = st
		}
	}
	return h.store
}

func (a *App) closeStats() {
	h := &a.stats
	h.mu.Lock()
	st := h.store
	h.store = nil
	h.opened = false
	h.mu.Unlock()
	if st != nil {
		_ = st.Close()
	}
}

func (a *App) recordProxyEvent(ev audit.Event) {
	if st := a.statsStore(); st != nil {
		_ = st.RecordProxy(time.Now(), ev)
	}
}

func emptyHistory(window string) ProxyStatsHistory {
	return ProxyStatsHistory{
		Window: window,
		Totals: statsdb.Totals{
			Rejected: map[string]uint64{},
			Masked:   map[string]uint64{},
		},
		Daily: []statsdb.DailyPoint{},
	}
}

// ProxyStatsHistory returns persisted daily/historical proxy counters for
// window ("today", "7d", "30d", "all"). If stats.db is unavailable, Available
// is false and empty counts are returned without error.
func (a *App) ProxyStatsHistory(window string) (ProxyStatsHistory, error) {
	switch window {
	case "today", "7d", "30d", "all":
	default:
		return emptyHistory(window), statsdb.ErrWindow
	}
	st := a.statsStore()
	if st == nil {
		return emptyHistory(window), nil
	}
	h, err := st.Query(statsdb.SourceProxy, window, time.Now())
	if err != nil {
		return emptyHistory(window), nil
	}
	return ProxyStatsHistory{
		Window:    h.Window,
		Available: true,
		Totals:    h.Totals,
		Daily:     h.Daily,
	}, nil
}

// ResetProxyStats deletes persisted historical proxy counters in stats.db.
// It never touches the vault or the proxy mapping journal.
func (a *App) ResetProxyStats() error {
	st := a.statsStore()
	if st == nil {
		return nil
	}
	return st.Reset(statsdb.SourceProxy)
}
