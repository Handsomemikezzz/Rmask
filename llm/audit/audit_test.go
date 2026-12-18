package audit

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAuditAllowlistAndNoPlaintext(t *testing.T) {
	const seed = "fixture-principal-credential@example.test"
	var buf bytes.Buffer
	l := New(&buf)
	err := l.Write(Event{Tenant: "fixture", KeyID: "one", ScopeID: strings.Repeat("a", 64), Endpoint: "/v1/responses",
		Model: seed, Media: map[string]int{"image/png; name=malicious": 1, "text/" + seed: 2},
		FileIDs: 1, Reason: seed, Decision: "forward", Hits: map[string]int{"TOKEN": 1, seed: 4},
		Restored: map[string]int{"TOKEN": 1}, NotFound: map[string]int{"PASSWORD": 1}, Latency: 12 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), seed) || strings.Contains(buf.String(), "malicious") {
		t.Fatal("audit emitted untrusted plaintext")
	}
	var e output
	if err := json.Unmarshal(buf.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if e.Model != "other" || e.Reason != "other" || e.MIME["image/png"] != 1 || e.MIME["other"] != 2 ||
		e.UnscannedMedia != 3 || e.FileIDs != 1 || e.Hits["TOKEN"] != 1 || e.Restored["TOKEN"] != 1 || e.NotFound["PASSWORD"] != 1 || e.LatencyMS != 12 {
		t.Fatalf("unexpected normalized audit counts: %+v", e)
	}
}

func TestAuditKeepsCustomKindsAndFieldNames(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf)
	if err := l.Write(Event{Hits: map[string]int{"PROJECT_CODE": 2, "not a kind": 1, "PASSWORD": 1},
		Restored: map[string]int{"PROJECT_CODE": 1}, NotFound: map[string]int{"INVENTED_BY_MODEL": 3, "TOKEN": 1},
		Media: map[string]int{"image/png": 1, "application/pdf": 1}, FileIDs: 1, Decision: "forward"}); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"unscanned_media_count", "media_types", "file_id_count"} {
		if _, ok := raw[field]; !ok {
			t.Fatalf("audit record lacks %s", field)
		}
	}
	var e output
	_ = json.Unmarshal(buf.Bytes(), &e)
	if e.Hits["PROJECT_CODE"] != 2 || e.Hits["OTHER"] != 1 || e.Hits["PASSWORD"] != 1 || e.Restored["PROJECT_CODE"] != 1 ||
		e.NotFound["OTHER"] != 3 || e.NotFound["TOKEN"] != 1 || e.UnscannedMedia != 2 || e.FileIDs != 1 {
		t.Fatalf("custom kinds or media counts were normalized incorrectly: %+v", e)
	}
}
