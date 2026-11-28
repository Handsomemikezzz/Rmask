package detect

// Value checks. Several are adapted from Magpie's internal/redact
// (Copyright (c) 2026 yetone, MIT License; see third_party/MAGPIE_LICENSE).

import (
	"math"
	"regexp"
	"strings"
	"unicode"
)

func isLetter(r rune) bool { return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' }
func isDigit(r rune) bool  { return r >= '0' && r <= '9' }

func hasLetter(v string) bool { return strings.IndexFunc(v, isLetter) >= 0 }
func hasDigit(v string) bool  { return strings.IndexFunc(v, isDigit) >= 0 }
func hasUpper(v string) bool  { return strings.IndexFunc(v, unicode.IsUpper) >= 0 }
func hasLower(v string) bool  { return strings.IndexFunc(v, unicode.IsLower) >= 0 }

// hasSymbol is true when v has a character that is neither a letter nor a digit
// nor _ or - (which identifiers and slugs use).
func hasSymbol(v string) bool {
	return strings.IndexFunc(v, func(r rune) bool {
		return !isLetter(r) && !isDigit(r) && r != '_' && r != '-' && r < 0x80
	}) >= 0
}

// lettersAndDigits: a value with both, as random keys have.
func lettersAndDigits(v string) bool { return hasLetter(v) && hasDigit(v) }

// notAVariable turns away what stands in for a value: ${PASS}, $PASS, %PASS%,
// {{ .Values.pass }}, <password>, ****, xxxx.
func notAVariable(v string) bool {
	if v == "" || strings.ContainsAny(v[:1], "$%{<[*") {
		return false
	}
	if strings.Trim(v, "*xX.•·-_ ") == "" {
		return false
	}
	return !IsPlaceholderToken(v)
}

// IsPlaceholderToken reports whether v is, as a whole, written like an Rmask
// placeholder, so detectors never mask a placeholder again.
func IsPlaceholderToken(v string) bool {
	return placeholderLike.MatchString(v)
}

var placeholderLike = regexp.MustCompile(`(?i)^RMASK_(?:[A-Z]+_)+[0-9A-Z]{8}$`)

// notASlug is false for words in lower case joined by hyphens, as a page's
// address has them (cnbc.com/…/sk-hynix-third-quarter-profit.html). A key's
// characters are random: it has a capital, or a run of 16 or more with no
// hyphen, or only hex digits.
func notASlug(v string) bool {
	if hasUpper(v) {
		return true
	}
	if !strings.ContainsFunc(strings.TrimPrefix(v, "sk-"), func(r rune) bool {
		return r != '-' && r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'f')
	}) {
		return true
	}
	for _, w := range strings.FieldsFunc(v, func(r rune) bool { return r == '-' || r == '_' }) {
		if len(w) >= 16 {
			return true
		}
	}
	return false
}

// hiddenInURL says the password matched at s[a:b] in scheme://user:pass@host
// is a password: not the user name, and not a part of the host or path.
func hiddenInURL(s string, a, b int) bool {
	pw := s[a:b]
	i := strings.LastIndex(s[:a], "//")
	if i < 0 || s[a-1] != ':' {
		return true
	}
	if s[i+2:a-1] == pw {
		return false // the user name
	}
	end := b + 1
	for end < len(s) && !strings.ContainsRune(" \t\r\n\"'<>`\\)]}", rune(s[end])) {
		end++
	}
	if b+1 > end {
		return true
	}
	for _, part := range strings.FieldsFunc(s[b+1:end], func(r rune) bool { return strings.ContainsRune("/:.?#&=;,@", r) }) {
		if part == pw {
			return false
		}
	}
	return true
}

var (
	versionRe   = regexp.MustCompile(`^(?:[~^]|[<>=!]=?|==)?[vV]?\d+(?:\.\d+)+(?:[-+.]?[A-Za-z]*\.?\d*)*$`)
	timestampRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}(?:[T ]\d{2}(?::\d{2}(?::\d{2}(?:\.\d+)?)?)?(?:Z|[+-]\d{2}:?\d{2})?)?$`)
	identPath   = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)+$`)
	uuidRe      = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	hexRe       = regexp.MustCompile(`^[0-9a-fA-F]+$`)
	exampleRe   = regexp.MustCompile(`(?i)^(?:your|my|the|enter|insert|replace|put)?[_\- ]?(?:own[_\- ])?(?:api[_\- ]?key|access[_\- ]?key|secret(?:[_\- ]?key)?|token|password|passwd|pass|key|credentials?)(?:[_\- ]?(?:here|goes[_\- ]here|placeholder))?$|^(?:replace[_\- ]?me|change[_\- ]?this|todo|tbd|fixme|redacted|\[redacted\]|example|placeholder|dummy|none|null|nil|undefined|true|false|yes|no|on|off|empty)$`)
)

func pathValue(v string) bool {
	if strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~/") || strings.HasPrefix(v, "./") || strings.HasPrefix(v, "../") {
		return true
	}
	if len(v) > 2 && v[1] == ':' && (v[2] == '\\' || v[2] == '/') && isLetter(rune(v[0])) {
		return true // C:\keys\a.pem
	}
	if strings.Contains(v, "/") {
		for _, ext := range []string{".pem", ".key", ".json", ".txt", ".yaml", ".yml", ".env", ".crt", ".p12", ".pfx", ".jks", ".toml"} {
			if strings.HasSuffix(strings.ToLower(v), ext) {
				return true
			}
		}
	}
	return false
}

func urlValue(v string) bool {
	l := strings.ToLower(v)
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "file://")
}

// codeReference is a value that names where a secret comes from instead of
// being one: os.environ["X"], process.env.X, config.db.password, getSecret().
func codeReference(v string) bool {
	l := strings.ToLower(v)
	for _, p := range []string{"process.env", "os.environ", "os.getenv", "getenv(", "system.getenv", "env(", "env.", "secrets.", "vault(", "config.", "settings.", "this.", "self.", "props.", "ctx.", "req.", "request."} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	if identPath.MatchString(v) {
		return true
	}
	if strings.HasSuffix(v, ")") && strings.Contains(v, "(") {
		return true // a call
	}
	return false
}

// typeWords are what a field named password is declared as in code and
// schemas: password: string, Password string, password VARCHAR(255).
var typeWords = map[string]bool{
	"string": true, "str": true, "number": true, "int": true, "integer": true, "bool": true, "boolean": true,
	"bytes": true, "byte": true, "text": true, "varchar": true, "char": true, "any": true, "object": true,
	"optional": true, "required": true, "secret": true, "secretstr": true, "password": true, "hidden": true,
	"masked": true, "sensitive": true, "redacted": true, "omitempty": true, "nullable": true, "default": true,
	"unknown": true, "never": true, "void": true, "uuid": true, "date": true, "datetime": true, "json": true,
}

// commonPlaceholder reports example values that are not secrets.
func commonPlaceholder(v string) bool {
	return exampleRe.MatchString(v) || typeWords[strings.ToLower(v)]
}

// shannon is the entropy of v in bits per character.
func shannon(v string) float64 {
	if v == "" {
		return 0
	}
	var counts [256]int
	for i := 0; i < len(v); i++ {
		counts[v[i]]++
	}
	n := float64(len(v))
	var h float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h
}
