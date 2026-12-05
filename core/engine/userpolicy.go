package engine

import (
	"errors"
	"iter"
	"regexp"
	"slices"
	"strings"

	"rmask/core/detect"
	"rmask/core/policy"
)

// ErrBadPolicy means Options.Policy is not a valid policy. Nothing is masked
// under a policy the engine cannot trust.
var ErrBadPolicy = errors.New("rmask: the detection policy is not valid")

// userDetector finds what the user asked to be masked: their words and their
// custom rules. Its findings are always High confidence and are not touched by
// the per-kind actions (those are about what Rmask guesses, not what the user
// said).
type userDetector struct {
	cfg      *policy.Config
	compiled *policy.Compiled
}

func (userDetector) Name() string { return "policy" }

func (u userDetector) Detect(text string) ([]detect.Finding, error) {
	if u.compiled != nil {
		terms, ignoreCase, wholeWord := u.compiled.Terms()
		out := termFindings(text, terms, ignoreCase, wholeWord)
		for r := range u.compiled.Rules() {
			fs, err := ruleFindings(text, r.Rule(), r.FindAllStringSubmatchIndex)
			if err != nil {
				return nil, err
			}
			out = append(out, fs...)
		}
		return out, nil
	}

	out := termFindings(text, slices.Values(u.cfg.Terms), u.cfg.TermsIgnoreCase, u.cfg.TermsWholeWord)
	for _, r := range u.cfg.Rules {
		fs, err := ruleFindings(text, r, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, fs...)
	}
	return out, nil
}

// termFindings are the occurrences of the always-mask words. Case folding is
// ASCII only, so the folded copy has the length of the text and an offset in
// one is an offset in the other. With whole words, a term next to an ASCII
// letter, digit or underscore is part of a longer word and is skipped; any
// other neighbour counts as a boundary, so a Chinese term inside a Chinese
// sentence (where there are no spaces) is found.
func termFindings(text string, terms iter.Seq[string], ignoreCase, wholeWord bool) []detect.Finding {
	haystack := text
	if ignoreCase {
		haystack = asciiLower(text)
	}
	var out []detect.Finding
	for t := range terms {
		if len(t) < 2 || len(t) > len(text) {
			continue
		}
		needle := t
		if ignoreCase {
			needle = asciiLower(t)
		}
		for i := 0; i+len(needle) <= len(haystack); {
			j := strings.Index(haystack[i:], needle)
			if j < 0 {
				break
			}
			at := i + j
			i = at + 1
			if wholeWord && !wordBounded(text, at, at+len(needle)) {
				continue
			}
			out = append(out, detect.Finding{Start: at, End: at + len(needle), Kind: detect.KindSecret,
				Rule: "term", Confidence: detect.High, Detector: "term"})
		}
	}
	return out
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

func isWordByte(c byte) bool { return isAlnum(c) || c == '_' }

// wordBounded: text[a:b] does not continue an ASCII word on a side where it
// itself ends in a word character.
func wordBounded(text string, a, b int) bool {
	left := a == 0 || !isWordByte(text[a-1]) || !isWordByte(text[a])
	right := b == len(text) || !isWordByte(text[b]) || !isWordByte(text[b-1])
	return left && right
}

func isTokenByte(c byte) bool { return isAlnum(c) || c == '_' || c == '-' || c == '.' }

// minTokenTail is how many token characters must follow a prefix.
const minTokenTail = 4

func ruleFindings(text string, r policy.Rule, findRegex func(string, int) [][]int) ([]detect.Finding, error) {
	f := detect.Finding{Kind: r.Kind, Rule: r.Name, Confidence: detect.High, Detector: "custom"}
	var out []detect.Finding
	switch r.Match {
	case policy.MatchPrefix:
		if r.Pattern == "" {
			return nil, ErrBadPolicy
		}
		for i := 0; i+len(r.Pattern) <= len(text); {
			j := strings.Index(text[i:], r.Pattern)
			if j < 0 {
				break
			}
			at := i + j
			i = at + 1
			// a prefix starts a token: "sk-" is not found inside "task-…"
			if at > 0 && isAlnum(text[at-1]) && isAlnum(text[at]) {
				continue
			}
			end := at + len(r.Pattern)
			for end < len(text) && isTokenByte(text[end]) {
				end++
			}
			for end > at+len(r.Pattern) && (text[end-1] == '.' || text[end-1] == '-') {
				end-- // sentence punctuation after the token is not part of it
			}
			if end-at-len(r.Pattern) < minTokenTail {
				continue
			}
			f.Start, f.End = at, end
			out = append(out, f)
			i = end
		}
	case policy.MatchRegex:
		if findRegex == nil {
			re, err := regexp.Compile(r.Pattern)
			if err != nil {
				return nil, ErrBadPolicy
			}
			findRegex = re.FindAllStringSubmatchIndex
		}
		for _, m := range findRegex(text, -1) {
			a, b := m[0], m[1]
			if len(m) >= 4 && m[2] >= 0 && m[3] > m[2] {
				a, b = m[2], m[3]
			}
			if b <= a {
				continue
			}
			f.Start, f.End = a, b
			out = append(out, f)
		}
	default:
		return nil, ErrBadPolicy
	}
	return out, nil
}
