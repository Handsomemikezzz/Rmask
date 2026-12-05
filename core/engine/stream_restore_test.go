package engine

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"
)

const streamToken = "RMASK_TOKEN_12ab34cd"

func streamMappings() *mem {
	m := newMem()
	m.put(streamToken, "decoded value")
	m.put("RMASK_SECRET_90ab12cd", "a literal "+streamToken)
	m.put(Format(strings.Repeat("A", maxKindLen), "1abc234d"), "long kind")
	m.put("RMASK_API_KEY_56ab78cd", "second value")
	m.put("RMASK_PASSWORD_12io34uz", "edited alphabet")
	return m
}

func streamResult(t *testing.T, text string, src Source, widths []byte) (string, int) {
	t.Helper()
	var out strings.Builder
	r := NewStreamRestorer(src)
	write := func(segments []RestoreSegment) {
		for _, s := range segments {
			out.WriteString(s.Text)
		}
	}
	if len(widths) == 0 {
		widths = []byte{0}
	}
	for i, size := 0, 0; i < len(text); size++ {
		n := widths[size%len(widths)]
		if n == 0 {
			write(r.Write(""))
		}
		end := min(len(text), i+1+int(n))
		write(r.Write(text[i:end]))
		if len(r.pending) >= MaxIssuedPlaceholderLen {
			t.Fatalf("pending length %d exceeds the issued grammar bound", len(r.pending))
		}
		i = end
	}
	write(r.Flush())
	write(r.Flush())
	return out.String(), r.RestoredCount()
}

func TestStreamRestore(t *testing.T) {
	m := streamMappings()
	long := Format(strings.Repeat("A", maxKindLen), "1abc234d")
	miss := "RMASK_TOKEN_12ab34ce"
	mismatch := "RMASK_EMAIL_12ab34cd"
	oversized := Prefix + strings.Repeat("A", maxKindLen+1) + "_"
	text := "中文" + strings.ToLower(streamToken) + long + "x RMASK_SECRET_90ab12cd " +
		miss + " " + mismatch + " " + oversized + streamToken + " " +
		"RMASK_PASSWORD_12IO34UZ RMASK_API_KEY_56ab78cd RMASK_UNFIN"
	want := "中文decoded valuelong kindx a literal " + streamToken + " " +
		miss + " " + mismatch + " " + oversized + "decoded value edited alphabet second value RMASK_UNFIN"
	random := make([]byte, 32)
	_, _ = rand.New(rand.NewSource(1)).Read(random)
	for _, widths := range [][]byte{nil, random, {2, 0, 11, 3, 0}, {255}} {
		got, count := streamResult(t, text, m, widths)
		if got != want || count != 6 {
			t.Fatalf("widths %v: got %q with %d restorations, want %q and 6", widths, got, count, want)
		}
	}
	whole := RestoreIssued(text, m)
	if whole.Output != want || len(whole.Problems) != 2 ||
		whole.Problems[0] != (Problem{Text: miss, Reason: NotFound, Count: 1}) ||
		whole.Problems[1] != (Problem{Text: mismatch, Reason: KindChanged, Count: 1}) {
		t.Fatalf("unexpected whole-text result: %+v", whole)
	}
	r := NewStreamRestorer(m)
	if out := r.Write(long[:MaxIssuedPlaceholderLen-1]); len(out) != 0 || len(r.pending) != 46 {
		t.Fatalf("expected exactly 46 pending bytes, got %d and %v", len(r.pending), out)
	}
	if out := r.Write(long[MaxIssuedPlaceholderLen-1:]); len(out) != 1 || out[0].Text != "long kind" || r.pending != "" {
		t.Fatalf("did not resolve a complete token immediately: %v", out)
	}
	r.Write(miss + " " + mismatch + " " + miss)
	if notFound, kindChanged := r.ProblemCounts(); notFound != 1 || kindChanged != 1 {
		t.Fatalf("expected one reported problem of each kind, got %d and %d", notFound, kindChanged)
	}
}

// The legacy regexp is case-folded over Unicode as well as accepting longer
// Kinds and digitless IDs. Exclude all of those competing matches, even if
// the preceding legacy regex match would consume their candidate start.
var legacyAtStart = regexp.MustCompile("^(?:" + tokenRe.String() + ")")

func legacyComparable(text string) bool {
	for i := range len(text) {
		if text[i] != 'r' && text[i] != 'R' {
			continue
		}
		m := legacyAtStart.FindStringSubmatch(text[i:])
		if m == nil {
			continue
		}
		kind := strings.ToUpper(strings.TrimSuffix(m[1], "_"))
		if !ValidKind(kind) || !strings.ContainsAny(m[2], "0123456789") {
			return false
		}
		for j := range len(m[0]) {
			if m[0][j] >= 0x80 {
				return false
			}
		}
	}
	return true
}

func FuzzStreamRestore(f *testing.F) {
	f.Add("a"+streamToken+"RMASK_SECRET_90ab12cd", []byte{0, 1, 2})
	f.Add(Prefix+strings.Repeat("A", maxKindLen+1)+"_"+streamToken, []byte{45, 0})
	f.Add("RMASK_A_abcdefgh_"+streamToken, []byte{5, 0})
	f.Add("RMASK_TOKEN_12ab34cd "+streamToken, []byte{1, 0})
	f.Add("RMASK_TOKEN_12AB34CE RMASK_EMAIL_12ab34cd RMASK_", []byte{0})
	f.Fuzz(func(t *testing.T, text string, widths []byte) {
		m := streamMappings()
		got, count := streamResult(t, text, m, widths)
		want := RestoreIssued(text, m)
		wantCount := 0
		for _, r := range want.Restored {
			wantCount += r.Count
		}
		if got != want.Output || count != wantCount {
			t.Fatalf("stream does not match the bounded whole-text result (%d vs %d replacements)", count, wantCount)
		}
		if legacyComparable(text) && got != Restore(text, m).Output {
			t.Fatal("stream differs from desktop restore in their grammar intersection")
		}
	})
}
