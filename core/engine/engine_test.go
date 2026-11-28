package engine

import (
	"errors"
	"strings"
	"testing"

	"rmask/core/detect"
)

// mem is an in-memory Mappings for tests.
type mem struct {
	byP map[string]string
	byV map[string]string
}

func newMem() *mem { return &mem{byP: map[string]string{}, byV: map[string]string{}} }

func (m *mem) PlaceholderFor(v string) (string, bool) { p, ok := m.byV[v]; return p, ok }
func (m *mem) ValueOf(p string) (string, bool)        { v, ok := m.byP[p]; return v, ok }
func (m *mem) PlaceholderByID(id string) (string, bool) {
	for p := range m.byP {
		if strings.HasSuffix(p, "_"+id) {
			return p, true
		}
	}
	return "", false
}
func (m *mem) put(p, v string) { m.byP[p], m.byV[v] = v, p }
func (m *mem) commit(a *Analysis) {
	for _, it := range a.Selected() {
		m.put(it.Placeholder, it.Value)
	}
}
func (m *mem) known() []Known {
	var out []Known
	for p, v := range m.byP {
		out = append(out, Known{Value: v, Placeholder: p})
	}
	return out
}

func mustAnalyze(t *testing.T, text string, o Options, m Mappings) *Analysis {
	t.Helper()
	a, err := Analyze(text, o, m)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	return a
}

func TestPlaceholderFormat(t *testing.T) {
	m := newMem()
	a := mustAnalyze(t, "password=Sup3rS3cret!", Options{}, m)
	if len(a.Selected()) != 1 {
		t.Fatalf("want 1 item, got %+v", a.Items)
	}
	p := a.Selected()[0].Placeholder
	toks := FindPlaceholders(p)
	if len(toks) != 1 || toks[0].Canonical != p || toks[0].Kind != "PASSWORD" || len(toks[0].ID) != IDLength {
		t.Fatalf("placeholder %q does not parse back: %+v", p, toks)
	}
	if a.Output != "password="+p {
		t.Fatalf("output %q", a.Output)
	}
}

func TestRepeatedValueOnePlaceholder(t *testing.T) {
	text := "DB_PASSWORD=Wint3r!2026\n# the admin also uses Wint3r!2026 for ssh\nmysql -p'Wint3r!2026'"
	m := newMem()
	a := mustAnalyze(t, text, Options{}, m)
	sel := a.Selected()
	if len(sel) != 1 || sel[0].Count != 3 {
		t.Fatalf("want one item seen 3 times, got %+v", sel)
	}
	if strings.Contains(a.Output, "Wint3r!2026") || strings.Count(a.Output, sel[0].Placeholder) != 3 {
		t.Fatalf("output %q", a.Output)
	}
}

func TestShortWordsAreNotRepeatedEverywhere(t *testing.T) {
	// a password that is a plain word is masked where it is assigned, but the
	// word itself is not masked across the text (it would eat field names)
	text := "password: sunshine\nthe sunshine is nice"
	m := newMem()
	a := mustAnalyze(t, text, Options{}, m)
	if !strings.HasPrefix(a.Output, "password: RMASK_PASSWORD_") || !strings.HasSuffix(a.Output, "\nthe sunshine is nice") {
		t.Fatalf("output %q", a.Output)
	}
}

func TestKnownValuesAcrossTexts(t *testing.T) {
	m := newMem()
	a := mustAnalyze(t, "REDIS_PASSWORD=r3dis-S3cret-77", Options{}, m)
	m.commit(a)
	p := a.Selected()[0].Placeholder
	// a later text where no rule would find it
	b := mustAnalyze(t, "it failed with r3dis-S3cret-77 again", Options{Known: m.known()}, m)
	if b.Output != "it failed with "+p+" again" {
		t.Fatalf("known value not reused: %q (want %s)", b.Output, p)
	}
	if b.Selected()[0].New {
		t.Fatal("reused placeholder marked as new")
	}
}

func TestIgnoreAndInclude(t *testing.T) {
	text := "token=abc123def456ghi\nproject codename: BlueFalcon, BlueFalcon ships soon"
	m := newMem()
	a := mustAnalyze(t, text, Options{Ignore: []string{"abc123def456ghi"}, Include: []string{"BlueFalcon"}}, m)
	if !strings.Contains(a.Output, "token=abc123def456ghi") {
		t.Fatalf("ignored value was masked: %q", a.Output)
	}
	if strings.Contains(a.Output, "BlueFalcon") {
		t.Fatalf("included value not masked: %q", a.Output)
	}
	var ignored *Item
	for i := range a.Items {
		if a.Items[i].Value == "abc123def456ghi" {
			ignored = &a.Items[i]
		}
	}
	if ignored == nil || ignored.Selected {
		t.Fatalf("an ignored value is still listed, unselected: %+v", a.Items)
	}
}

func TestSuggestionsAreOptIn(t *testing.T) {
	tok := "Zq8Xv2Lm9Kp4Rt7Wy3Bn6Hd1"
	text := "here is the thing: " + tok
	m := newMem()
	a := mustAnalyze(t, text, Options{}, m)
	if a.Output != text {
		t.Fatalf("a Low suggestion was masked by default: %q", a.Output)
	}
	if len(a.Items) != 1 || a.Items[0].Selected || a.Items[0].Confidence != "low" {
		t.Fatalf("want one unselected suggestion, got %+v", a.Items)
	}
	b := mustAnalyze(t, text, Options{Include: []string{tok}}, m)
	if strings.Contains(b.Output, tok) {
		t.Fatalf("accepted suggestion not masked: %q", b.Output)
	}
}

func TestExistingPlaceholdersKept(t *testing.T) {
	m := newMem()
	a := mustAnalyze(t, "API_KEY="+tOpenAI, Options{}, m)
	m.commit(a)
	// the masked text pasted again, with a new secret added
	b := mustAnalyze(t, a.Output+"\nDB_PASSWORD=N3w-Pass-1", Options{}, m)
	if !strings.HasPrefix(b.Output, a.Output+"\n") {
		t.Fatalf("existing placeholder changed: %q", b.Output)
	}
	if len(b.Existing) != 1 || len(b.Warnings) == 0 || len(b.Selected()) != 1 {
		t.Fatalf("existing %v warnings %v selected %+v", b.Existing, b.Warnings, b.Selected())
	}
}

func TestNewPlaceholdersAreUnique(t *testing.T) {
	m := newMem()
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		a := mustAnalyze(t, "password=Uniq-"+strings.Repeat("x", i%7)+"9z"+string(rune('a'+i%26))+strings.Repeat("1", i/26+1), Options{}, m)
		for _, it := range a.Selected() {
			if it.New && seen[it.Placeholder] {
				t.Fatalf("placeholder reused for a new value: %s", it.Placeholder)
			}
			seen[it.Placeholder] = true
		}
		m.commit(a)
	}
}

type failing struct{}

func (failing) Name() string                            { return "failing" }
func (failing) Detect(string) ([]detect.Finding, error) { return nil, errors.New("model offline") }

func TestDetectorFailureFailsClosed(t *testing.T) {
	a, err := Analyze("password=Sup3rS3cret!", Options{Detectors: []detect.Detector{detect.Rules{}, failing{}}}, newMem())
	if err == nil || a != nil {
		t.Fatalf("want an error and no output, got %v, %+v", err, a)
	}
	if strings.Contains(err.Error(), "Sup3rS3cret") {
		t.Fatal("error message leaks the value")
	}
}

type outOfRange struct{}

func (outOfRange) Name() string { return "bad" }
func (outOfRange) Detect(s string) ([]detect.Finding, error) {
	return []detect.Finding{{Start: -3, End: 2}, {Start: 5, End: len(s) + 10}, {Start: 4, End: 2}}, nil
}

func TestBadFindingsAreDropped(t *testing.T) {
	text := "password=Sup3rS3cret!"
	a := mustAnalyze(t, text, Options{Detectors: []detect.Detector{detect.Rules{}, outOfRange{}}}, newMem())
	if strings.Contains(a.Output, "Sup3rS3cret!") {
		t.Fatal("not masked")
	}
}

// lying returns, for a new value, a placeholder that already stands for
// something else: the round-trip check must refuse to produce output.
type lying struct{ *mem }

func (l lying) PlaceholderFor(string) (string, bool) { return "RMASK_SECRET_0000aaaa", true }

func TestSafetyCheckRefusesInconsistentMappings(t *testing.T) {
	l := lying{newMem()}
	l.put("RMASK_SECRET_0000aaaa", "something-else-entirely-1")
	_, err := Analyze("password=Sup3rS3cret!", Options{}, l)
	if !errors.Is(err, ErrUnsafe) {
		t.Fatalf("want ErrUnsafe, got %v", err)
	}
}

func TestOverlapsAreMergedNotLeaked(t *testing.T) {
	// a manual selection that straddles a detected value: both are masked
	// as one span, nothing of either is left
	text := "token=abc123def456ghi789 tail"
	a := mustAnalyze(t, text, Options{Include: []string{"789 tail"}}, newMem())
	if strings.Contains(a.Output, "abc123") || strings.Contains(a.Output, "tail") {
		t.Fatalf("output %q", a.Output)
	}
}

func TestTooLarge(t *testing.T) {
	if _, err := Analyze(strings.Repeat("a", MaxInput+1), Options{}, newMem()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("want ErrTooLarge, got %v", err)
	}
}

func TestRedact(t *testing.T) {
	out := Redact("user=alice password=Wint3r!2026 key " + tOpenAI + " again Wint3r!2026")
	if strings.Contains(out, "Wint3r") || strings.Contains(out, "sk-proj") || !strings.Contains(out, "[REDACTED:PASSWORD]") || !strings.Contains(out, "user=alice") {
		t.Fatalf("Redact: %q", out)
	}
}

func TestHint(t *testing.T) {
	for v, want := range map[string]string{tOpenAI: "sk-•••• (48)", tGitHub: "ghp_•••• (38)", "hunter2": "h•••• (7)", "abc": "•••• (3)"} {
		if got := Hint(v); got != want {
			t.Errorf("Hint(%q) = %q, want %q", v, got, want)
		}
	}
}
