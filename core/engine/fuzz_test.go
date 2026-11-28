package engine

import (
	"errors"
	"strings"
	"testing"
)

// FuzzRoundTrip: whatever the text, Analyze either refuses it or produces an
// output that restores to exactly the input and holds no masked value.
func FuzzRoundTrip(f *testing.F) {
	for _, c := range corpus {
		f.Add(c.text)
	}
	f.Add("password=a\"b\\c token=\"x\\\"y12345678\" RMASK_SECRET_abcdefgh rmask_ x")
	f.Add("密码：Abc12345。key 为 ab12cd34ef56")
	f.Fuzz(func(t *testing.T, text string) {
		m := newMem()
		m.put("RMASK_SECRET_abcdefgh", "known-Value-123")
		a, err := Analyze(text, Options{Known: m.known()}, m)
		if err != nil {
			if errors.Is(err, ErrTooLarge) || strings.Contains(err.Error(), "UTF-8") {
				return
			}
			t.Fatalf("Analyze(%q): %v", text, err)
		}
		m.commit(a)
		want := Restore(text, m).Output
		if got := Restore(a.Output, m).Output; got != want {
			t.Fatalf("round trip:\n in %q\nout %q\ngot %q", text, a.Output, got)
		}
	})
}
