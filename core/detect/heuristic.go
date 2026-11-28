package detect

import (
	"regexp"
	"strings"
)

// Heuristic flags long, random-looking strings that no rule names: a token
// pasted on its own, a key in an unusual field. It is deliberately
// conservative and its findings are Low confidence: the engine offers them as
// suggestions and masks them only when the user opts in.
type Heuristic struct{}

func (Heuristic) Name() string { return "heuristic" }

var candidateRe = regexp.MustCompile(`[A-Za-z0-9+/=_\-~.]{20,512}`)

// idPrefixes are public identifiers that look random but are not secrets.
var idPrefixes = []string{"toolu_", "req_", "msg_", "call_", "chatcmpl-", "run_", "thread_", "asst_", "file-", "org-",
	"sha1-", "sha256-", "sha384-", "sha512-", "cus_", "pi_", "ch_", "evt_", "price_", "prod_", "sub_", "in_", "pk_live_", "pk_test_"}

func (Heuristic) Detect(s string) ([]Finding, error) {
	var out []Finding
	for _, m := range candidateRe.FindAllStringIndex(s, -1) {
		a, b := m[0], m[1]
		// trim punctuation that ends a sentence or wraps a value
		for b > a && strings.IndexByte(".-_~", s[b-1]) >= 0 {
			b--
		}
		for a < b && strings.IndexByte(".-_~", s[a]) >= 0 {
			a++
		}
		v := s[a:b]
		if len(v) < 20 || !randomLooking(v) {
			continue
		}
		if a > 0 && strings.IndexByte(alnum, s[a-1]) >= 0 || b < len(s) && strings.IndexByte(alnum, s[b]) >= 0 {
			continue
		}
		if inURL(s, a) || hasIDPrefix(v) {
			continue
		}
		out = append(out, Finding{Start: a, End: b, Kind: KindSecret, Rule: "entropy", Confidence: Low, Detector: "heuristic"})
	}
	return out, nil
}

func randomLooking(v string) bool {
	if hexRe.MatchString(v) || uuidRe.MatchString(v) || identPath.MatchString(v) || versionRe.MatchString(v) {
		return false // digests, ids, dotted names, versions
	}
	if strings.Count(v, "/") > 3 || strings.Count(v, ".") > 2 {
		return false // a path or a host
	}
	var up, lo, dg int
	for _, r := range v {
		switch {
		case r >= 'A' && r <= 'Z':
			up++
		case r >= 'a' && r <= 'z':
			lo++
		case r >= '0' && r <= '9':
			dg++
		}
	}
	if up < 2 || lo < 2 || dg < 2 {
		return false
	}
	// words joined by _ or - (snake or kebab names) are not random
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == '_' || r == '-' })
	if len(parts) > 2 {
		return false
	}
	return shannon(v) >= 4.0
}

func inURL(s string, a int) bool {
	start := strings.LastIndexAny(s[:a], " \t\r\n\"'`<>()[]{}")
	return strings.Contains(s[start+1:a], "://")
}

func hasIDPrefix(v string) bool {
	for _, p := range idPrefixes {
		if strings.HasPrefix(v, p) {
			return true
		}
	}
	return false
}
