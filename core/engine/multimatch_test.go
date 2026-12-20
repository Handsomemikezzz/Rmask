package engine

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"
)

type valueMatchKey struct {
	value      string
	start, end int
}

func collectValueMatches(m *valueMatcher, text string) []valueMatchKey {
	var out []valueMatchKey
	m.scan(text, func(value string, start, end int) bool {
		out = append(out, valueMatchKey{value: value, start: start, end: end})
		return true
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].start != out[j].start {
			return out[i].start < out[j].start
		}
		if out[i].end != out[j].end {
			return out[i].end < out[j].end
		}
		return out[i].value < out[j].value
	})
	return out
}

func TestValueMatcherMatchesPerValueSearch(t *testing.T) {
	random := rand.New(rand.NewSource(19))
	const alphabet = "ab1-_ X9"
	for round := 0; round < 1000; round++ {
		textBytes := make([]byte, 20+random.Intn(240))
		for i := range textBytes {
			textBytes[i] = alphabet[random.Intn(len(alphabet))]
		}
		text := string(textBytes)
		values := []string{"", "ab", "ab1", "X9", "重复"}
		for i := 0; i < 1+random.Intn(30); i++ {
			n := 1 + random.Intn(24)
			if random.Intn(3) > 0 && n <= len(text) {
				start := random.Intn(len(text) - n + 1)
				values = append(values, text[start:start+n])
				continue
			}
			value := make([]byte, n)
			for j := range value {
				value[j] = alphabet[random.Intn(len(alphabet))]
			}
			values = append(values, string(value))
		}

		wantSet := make(map[valueMatchKey]bool)
		for _, value := range values {
			if value == "" {
				continue
			}
			for _, start := range occurrences(text, value, false) {
				wantSet[valueMatchKey{value: value, start: start, end: start + len(value)}] = true
			}
		}
		want := make([]valueMatchKey, 0, len(wantSet))
		for match := range wantSet {
			want = append(want, match)
		}
		sort.Slice(want, func(i, j int) bool {
			if want[i].start != want[j].start {
				return want[i].start < want[j].start
			}
			if want[i].end != want[j].end {
				return want[i].end < want[j].end
			}
			return want[i].value < want[j].value
		})
		got := collectValueMatches(newValueMatcher(values), text)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("round %d text %q\nvalues %q\n got %v\nwant %v", round, text, values, got, want)
		}
	}
}

func BenchmarkValueMatcherManyPatterns(b *testing.B) {
	random := rand.New(rand.NewSource(23))
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789-_"
	values := make([]string, 2048)
	for i := range values {
		value := make([]byte, 20)
		for j := range value {
			value[j] = alphabet[random.Intn(len(alphabet))]
		}
		values[i] = string(value)
	}
	textBytes := make([]byte, 64<<10)
	for i := range textBytes {
		textBytes[i] = alphabet[random.Intn(len(alphabet))]
	}
	text := string(textBytes)

	b.Run("multi-pattern", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			matcher := newValueMatcher(values)
			matches := 0
			matcher.scan(text, func(string, int, int) bool {
				matches++
				return true
			})
			if matches < 0 {
				b.Fatal(matches)
			}
		}
	})
	b.Run("per-value", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			matches := 0
			for _, value := range values {
				matches += len(occurrences(text, value, false))
			}
			if matches < 0 {
				b.Fatal(matches)
			}
		}
	})
}
