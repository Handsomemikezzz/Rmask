package statsdb

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"rmask/llm/audit"
)

func TestRecordQuerySanitizePersistAndReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.Local)

	// Today: 1 forwarded with built-in + custom kind, 1 rejected with invalid reason.
	if err := st.RecordProxy(now, audit.Event{
		Decision: "forward",
		Reason:   "ok",
		Hits:     map[string]int{"API_KEY": 2, "MY_CORP_SECRET": 3},
		Restored: map[string]int{"API_KEY": 1},
		NotFound: map[string]int{"PASSWORD": 1},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordProxy(now, audit.Event{
		Decision: "reject",
		Reason:   "Bad Reason!",
	}); err != nil {
		t.Fatal(err)
	}
	// Yesterday: 1 rejected with valid reason.
	if err := st.RecordProxy(now.AddDate(0, 0, -1), audit.Event{
		Decision: "reject",
		Reason:   "unknown_field",
	}); err != nil {
		t.Fatal(err)
	}
	// Old record beyond 90 days ago: should be in all-time Totals, not in capped 90-day Daily.
	if err := st.RecordProxy(now.AddDate(0, 0, -120), audit.Event{
		Decision: "forward",
		Reason:   "ok",
		Hits:     map[string]int{"PHONE": 4},
	}); err != nil {
		t.Fatal(err)
	}
	// Fill 95 distinct days to test MaxAllDaily cap.
	for i := 2; i < 97; i++ {
		if err := st.RecordProxy(now.AddDate(0, 0, -i), audit.Event{Decision: "forward", Reason: "ok"}); err != nil {
			t.Fatal(err)
		}
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Check today window
	today, err := st.Query(SourceProxy, "today", now)
	if err != nil {
		t.Fatal(err)
	}
	if today.Totals.Requests != 2 || today.Totals.Forwarded != 1 || today.Totals.Restored != 1 || today.Totals.NotFound != 1 {
		t.Fatalf("unexpected today totals: %+v", today.Totals)
	}
	if today.Totals.Masked["API_KEY"] != 2 || today.Totals.Masked["OTHER"] != 3 || today.Totals.Masked["MY_CORP_SECRET"] != 0 {
		t.Fatalf("custom kind not collapsed to OTHER: %+v", today.Totals.Masked)
	}
	if today.Totals.Rejected["other"] != 1 {
		t.Fatalf("invalid reason not collapsed to other: %+v", today.Totals.Rejected)
	}
	if len(today.Daily) != 1 || today.Daily[0].Day != "2026-12-20" {
		t.Fatalf("unexpected today daily: %+v", today.Daily)
	}

	// Check 7d window (continuous zero-filled length 7)
	w7, err := st.Query(SourceProxy, "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(w7.Daily) != 7 || w7.Daily[6].Day != "2026-12-20" || w7.Daily[5].Day != "2026-12-19" {
		t.Fatalf("unexpected 7d daily series: %+v", w7.Daily)
	}
	if w7.Totals.Requests != 8 || w7.Totals.Rejected["unknown_field"] != 1 {
		t.Fatalf("unexpected 7d totals: %+v", w7.Totals)
	}

	// Check 30d window
	w30, err := st.Query(SourceProxy, "30d", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(w30.Daily) != 30 {
		t.Fatalf("got %d daily points for 30d, want 30", len(w30.Daily))
	}

	// Check all window: Totals has all 98 requests + 4 PHONE; Daily capped at MaxAllDaily
	all, err := st.Query(SourceProxy, "all", now)
	if err != nil {
		t.Fatal(err)
	}
	if all.Totals.Requests != 99 || all.Totals.Masked["PHONE"] != 4 {
		t.Fatalf("unexpected all totals: %+v", all.Totals)
	}
	if len(all.Daily) != MaxAllDaily {
		t.Fatalf("got %d daily points for all, want cap %d", len(all.Daily), MaxAllDaily)
	}

	// Invalid window
	if _, err := st.Query(SourceProxy, "year", now); !errors.Is(err, ErrWindow) {
		t.Fatalf("want ErrWindow, got %v", err)
	}

	// Reset
	if err := st.Reset(SourceProxy); err != nil {
		t.Fatal(err)
	}
	after, err := st.Query(SourceProxy, "all", now)
	if err != nil {
		t.Fatal(err)
	}
	if after.Totals.Requests != 0 || len(after.Daily) != 0 || len(after.Totals.Masked) != 0 || len(after.Totals.Rejected) != 0 {
		t.Fatalf("expected empty after reset, got %+v", after)
	}
}

func TestOpenZeroFillAndCorruptFailOpen(t *testing.T) {
	dir := t.TempDir()
	emptyPath := filepath.Join(dir, "empty.db")
	st, err := Open(emptyPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.Local)
	w7, err := st.Query(SourceProxy, "7d", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(w7.Daily) != 7 || w7.Daily[0].Day != "2026-12-14" || w7.Daily[6].Day != "2026-12-20" {
		t.Fatalf("unexpected empty 7d zero-fill: %+v", w7.Daily)
	}
	_ = st.Close()

	// Corrupt file must fail Open cleanly.
	badPath := filepath.Join(dir, "bad.db")
	if err := os.WriteFile(badPath, []byte("not a sqlite database file at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(badPath); err == nil {
		t.Fatal("expected error opening corrupt database")
	}
}

func TestFilePermissions0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stats.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("stats.db mode = %o, want 0600", fi.Mode().Perm())
	}
}
