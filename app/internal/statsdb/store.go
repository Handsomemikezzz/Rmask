// Package statsdb persists value-free daily and historical counters in a local
// SQLite database. It never stores original text, placeholders, credentials,
// or custom rule kind names: only built-in kinds (others collapse to OTHER),
// allowlisted reject reason codes, and numeric counts.
package statsdb

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	_ "modernc.org/sqlite"

	"rmask/llm/audit"
)

const (
	// SourceProxy identifies counters emitted by the embedded local proxy.
	SourceProxy = "proxy"

	// DimKind and DimRejectReason are the breakdown dimensions stored in daily_breakdowns.
	DimKind         = "kind"
	DimRejectReason = "reject_reason"

	// MaxAllDaily bounds the daily series returned for window="all" while
	// keeping Totals aggregated over every recorded day.
	MaxAllDaily = 90

	dayLayout     = "2006-01-02"
	schemaVersion = 1
)

var (
	// ErrWindow indicates an unsupported query window.
	ErrWindow = errors.New("statsdb: invalid window")
	// ErrCorrupt indicates the database failed integrity verification.
	ErrCorrupt = errors.New("statsdb: database integrity check failed")
)

var builtinKinds = map[string]bool{
	"PASSWORD":    true,
	"API_KEY":     true,
	"TOKEN":       true,
	"SECRET":      true,
	"PRIVATE_KEY": true,
	"PHONE":       true,
	"EMAIL":       true,
	"ID_NUMBER":   true,
	"BANK_CARD":   true,
}

// Totals aggregates counters over a queried time window.
type Totals struct {
	Requests  uint64            `json:"requests"`
	Forwarded uint64            `json:"forwarded"`
	Rejected  map[string]uint64 `json:"rejected"`
	Masked    map[string]uint64 `json:"masked"`
	Restored  uint64            `json:"restored"`
	NotFound  uint64            `json:"notFound"`
}

// DailyPoint holds aggregate counts for a single local calendar day.
type DailyPoint struct {
	Day       string `json:"day"`
	Requests  uint64 `json:"requests"`
	Forwarded uint64 `json:"forwarded"`
	Rejected  uint64 `json:"rejected"`
	Masked    uint64 `json:"masked"`
	Restored  uint64 `json:"restored"`
	NotFound  uint64 `json:"notFound"`
}

// History is the response returned by Query.
type History struct {
	Window string       `json:"window"`
	Totals Totals       `json:"totals"`
	Daily  []DailyPoint `json:"daily"`
}

// Store wraps a single-writer SQLite connection.
type Store struct {
	db *sql.DB
}

// Open creates or opens the SQLite database at path, enforces WAL mode and
// 0600 permissions, verifies integrity, and ensures the v1 schema exists.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("statsdb: empty path")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ok := false
	defer func() {
		if !ok {
			_ = db.Close()
		}
	}()

	var check string
	if err := db.QueryRow("PRAGMA quick_check(1)").Scan(&check); err != nil {
		return nil, err
	}
	if check != "ok" {
		return nil, ErrCorrupt
	}
	if err := migrate(db); err != nil {
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	_ = os.Chmod(path+"-wal", 0o600)
	_ = os.Chmod(path+"-shm", 0o600)
	ok = true
	return &Store{db: db}, nil
}

func migrate(db *sql.DB) error {
	var ver int
	if err := db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil {
		return err
	}
	if ver > schemaVersion {
		return fmt.Errorf("statsdb: unsupported schema version %d", ver)
	}
	if ver == schemaVersion {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS daily_totals (
			day        TEXT    NOT NULL,
			source     TEXT    NOT NULL,
			requests   INTEGER NOT NULL DEFAULT 0,
			forwarded  INTEGER NOT NULL DEFAULT 0,
			rejected   INTEGER NOT NULL DEFAULT 0,
			masked     INTEGER NOT NULL DEFAULT 0,
			restored   INTEGER NOT NULL DEFAULT 0,
			not_found  INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (day, source)
		) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS daily_breakdowns (
			day       TEXT    NOT NULL,
			source    TEXT    NOT NULL,
			dimension TEXT    NOT NULL,
			key       TEXT    NOT NULL,
			count     INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (day, source, dimension, key)
		) WITHOUT ROWID`,
		fmt.Sprintf("PRAGMA user_version = %d", schemaVersion),
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Close closes the underlying SQLite database.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// SanitizeKind keeps only built-in kinds; custom rule names collapse to OTHER.
func SanitizeKind(kind string) string {
	if builtinKinds[kind] {
		return kind
	}
	return "OTHER"
}

// SanitizeReason keeps only short lowercase ASCII codes ([a-z0-9_]{1,40}).
func SanitizeReason(reason string) string {
	if len(reason) == 0 || len(reason) > 40 {
		return "other"
	}
	for i := 0; i < len(reason); i++ {
		c := reason[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_'
		if !ok {
			return "other"
		}
	}
	return reason
}

func sumPositive(m map[string]int) uint64 {
	var total uint64
	for _, n := range m {
		if n > 0 {
			total += uint64(n)
		}
	}
	return total
}

// RecordProxy aggregates one value-free proxy audit.Event into today's local bucket.
func (s *Store) RecordProxy(at time.Time, e audit.Event) error {
	day := at.In(time.Local).Format(dayLayout)
	var forwarded, rejected uint64
	var rejectKey string
	if e.Decision == "forward" && e.Reason == "ok" {
		forwarded = 1
	} else {
		rejected = 1
		rejectKey = SanitizeReason(e.Reason)
	}
	kinds := make(map[string]uint64)
	var maskedSum uint64
	for k, n := range e.Hits {
		if n > 0 {
			sk := SanitizeKind(k)
			kinds[sk] += uint64(n)
			maskedSum += uint64(n)
		}
	}
	restoredSum := sumPositive(e.Restored)
	notFoundSum := sumPositive(e.NotFound)

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.Exec(
		`INSERT INTO daily_totals (day, source, requests, forwarded, rejected, masked, restored, not_found)
		 VALUES (?, ?, 1, ?, ?, ?, ?, ?)
		 ON CONFLICT(day, source) DO UPDATE SET
		   requests  = requests  + 1,
		   forwarded = forwarded + excluded.forwarded,
		   rejected  = rejected  + excluded.rejected,
		   masked    = masked    + excluded.masked,
		   restored  = restored  + excluded.restored,
		   not_found = not_found + excluded.not_found`,
		day, SourceProxy, forwarded, rejected, maskedSum, restoredSum, notFoundSum,
	)
	if err != nil {
		return err
	}
	upsertBreakdown := `INSERT INTO daily_breakdowns (day, source, dimension, key, count)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(day, source, dimension, key) DO UPDATE SET
		   count = count + excluded.count`
	if rejected > 0 {
		if _, err := tx.Exec(upsertBreakdown, day, SourceProxy, DimRejectReason, rejectKey, rejected); err != nil {
			return err
		}
	}
	for k, n := range kinds {
		if _, err := tx.Exec(upsertBreakdown, day, SourceProxy, DimKind, k, n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Query returns aggregated Totals and chronological Daily points for window.
// Supported windows: "today", "7d", "30d", "all".
func (s *Store) Query(source, window string, now time.Time) (History, error) {
	localNow := now.In(time.Local)
	today := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.Local)

	var days int
	var startDay string
	switch window {
	case "today":
		days = 1
		startDay = today.Format(dayLayout)
	case "7d":
		days = 7
		startDay = today.AddDate(0, 0, -6).Format(dayLayout)
	case "30d":
		days = 30
		startDay = today.AddDate(0, 0, -29).Format(dayLayout)
	case "all":
		days = 0
		startDay = ""
	default:
		return History{}, ErrWindow
	}

	out := History{
		Window: window,
		Totals: Totals{
			Rejected: map[string]uint64{},
			Masked:   map[string]uint64{},
		},
		Daily: []DailyPoint{},
	}

	todayStr := today.Format(dayLayout)
	byDay := map[string]DailyPoint{}
	rows, err := s.db.Query(
		`SELECT day, requests, forwarded, rejected, masked, restored, not_found
		 FROM daily_totals WHERE source = ? AND (? = '' OR (day >= ? AND day <= ?)) ORDER BY day ASC`,
		source, startDay, startDay, todayStr,
	)
	if err != nil {
		return History{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var p DailyPoint
		if err := rows.Scan(&p.Day, &p.Requests, &p.Forwarded, &p.Rejected, &p.Masked, &p.Restored, &p.NotFound); err != nil {
			return History{}, err
		}
		out.Totals.Requests += p.Requests
		out.Totals.Forwarded += p.Forwarded
		out.Totals.Restored += p.Restored
		out.Totals.NotFound += p.NotFound
		byDay[p.Day] = p
	}
	if err := rows.Err(); err != nil {
		return History{}, err
	}

	brows, err := s.db.Query(
		`SELECT dimension, key, SUM(count) FROM daily_breakdowns
		 WHERE source = ? AND (? = '' OR (day >= ? AND day <= ?)) GROUP BY dimension, key`,
		source, startDay, startDay, todayStr,
	)
	if err != nil {
		return History{}, err
	}
	defer brows.Close()
	for brows.Next() {
		var dim, key string
		var cnt uint64
		if err := brows.Scan(&dim, &key, &cnt); err != nil {
			return History{}, err
		}
		switch dim {
		case DimKind:
			out.Totals.Masked[key] += cnt
		case DimRejectReason:
			out.Totals.Rejected[key] += cnt
		}
	}
	if err := brows.Err(); err != nil {
		return History{}, err
	}

	if days > 0 {
		out.Daily = make([]DailyPoint, 0, days)
		start := today.AddDate(0, 0, -(days - 1))
		for i := 0; i < days; i++ {
			d := start.AddDate(0, 0, i).Format(dayLayout)
			if p, ok := byDay[d]; ok {
				out.Daily = append(out.Daily, p)
			} else {
				out.Daily = append(out.Daily, DailyPoint{Day: d})
			}
		}
	} else {
		keys := make([]string, 0, len(byDay))
		for k := range byDay {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) > MaxAllDaily {
			keys = keys[len(keys)-MaxAllDaily:]
		}
		out.Daily = make([]DailyPoint, 0, len(keys))
		for _, k := range keys {
			out.Daily = append(out.Daily, byDay[k])
		}
	}
	return out, nil
}

// Reset deletes all recorded rows for source.
func (s *Store) Reset(source string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM daily_totals WHERE source = ?`, source); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM daily_breakdowns WHERE source = ?`, source); err != nil {
		return err
	}
	return tx.Commit()
}
