package engine

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
)

// knownSpansSlow is the per-value search knownSpans replaced: every value is
// looked for across the whole text. Kept as the reference the index must match.
func knownSpansSlow(text string, known []Known, skip func(string) bool, protected func(a, b int) bool) []span {
	var out []span
	seen := map[string]bool{}
	for _, k := range known {
		if len(k.Value) < knownKeyLen || seen[k.Value] || skip(k.Value) {
			continue
		}
		seen[k.Value] = true
		for _, at := range occurrences(text, k.Value, len(k.Value) < 12) {
			if !protected(at, at+len(k.Value)) {
				out = append(out, span{start: at, end: at + len(k.Value), placeholder: k.Placeholder})
			}
		}
	}
	return out
}

type spanKey struct {
	start, end  int
	placeholder string
}

func spanKeys(in []span) []spanKey {
	out := make([]spanKey, len(in))
	for i, s := range in {
		out[i] = spanKey{s.start, s.end, s.placeholder}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].start != out[j].start {
			return out[i].start < out[j].start
		}
		return out[i].end < out[j].end
	})
	return out
}

// The index finds exactly what searching for each value finds: overlapping
// values, values inside other values, repeats, a value listed twice, short
// values that must stand as whole words, skipped and protected ranges.
func TestKnownSpansMatchesPerValueSearch(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	const alphabet = "ab1-_ X9"
	for round := 0; round < 2000; round++ {
		b := make([]byte, 20+r.Intn(200))
		for i := range b {
			b[i] = alphabet[r.Intn(len(alphabet))]
		}
		text := string(b)
		var known []Known
		for i := 0; i < 1+r.Intn(30); i++ {
			n := knownKeyLen - 1 + r.Intn(30)
			var v string
			if r.Intn(3) > 0 && n <= len(text) {
				at := r.Intn(len(text) - n + 1)
				v = text[at : at+n] // a value that is in the text
			} else {
				vb := make([]byte, n)
				for j := range vb {
					vb[j] = alphabet[r.Intn(len(alphabet))]
				}
				v = string(vb)
			}
			known = append(known, Known{Value: v, Placeholder: fmt.Sprintf("RMASK_SECRET_%08d", i), Kind: "SECRET"})
		}
		if len(known) > 1 && r.Intn(2) == 0 {
			known = append(known, Known{Value: known[0].Value, Placeholder: "RMASK_SECRET_dup00000"})
		}
		skipped := map[string]bool{}
		if r.Intn(2) == 0 {
			skipped[known[r.Intn(len(known))].Value] = true
		}
		skip := func(v string) bool { return skipped[v] }
		pa, pb := r.Intn(len(text)), 0
		pb = pa + r.Intn(10)
		protected := func(a, b int) bool { return a < pb && b > pa }

		got := spanKeys(knownSpans(text, known, skip, protected))
		want := spanKeys(knownSpansSlow(text, known, skip, protected))
		if len(got) == 0 && len(want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d text %q\nknown %v\n got %v\nwant %v", round, text, known, got, want)
		}
	}
}

// Previewing against a large vault must not cost text length × vault size.
func BenchmarkKnownSpans200k(b *testing.B) {
	known := make([]Known, 200000)
	for i := range known {
		known[i] = Known{Value: fmt.Sprintf("Sup3r-secret-value-%d", i), Placeholder: fmt.Sprintf("RMASK_SECRET_%08d", i), Kind: "SECRET"}
	}
	text := ""
	for len(text) < 8000 {
		text += "DB_PASSWORD=Sup3r-secret-value-12345\nlog line with nothing secret in it at all\n"
	}
	none := func(string) bool { return false }
	free := func(int, int) bool { return false }
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		knownSpans(text, known, none, free)
	}
}
