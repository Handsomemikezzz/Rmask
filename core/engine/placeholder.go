package engine

import (
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// A placeholder is RMASK_<KIND>_<id>: an upper-case kind (letters and
// underscores) and an 8-character random id in lower-case Crockford base32.
//
//	RMASK_PASSWORD_7k2m9qxa   RMASK_API_KEY_0h4tq1zc
//
// The form is chosen to survive the trip through an agent and every common
// file format: only letters, digits and underscores, so it is a valid bare
// value in .env, YAML, TOML, JSON strings, shell, URLs and query strings; no
// braces, so template engines (Helm, Jinja, Go templates) and YAML flow
// syntax leave it alone; no leading/trailing underscores, so Markdown does
// not turn it into bold text. The id is random (crypto/rand, 40 bits) and is
// checked against the vault and the input, so a placeholder names exactly one
// value. An id always contains a digit (see NewID).
const (
	Prefix     = "RMASK_"
	IDLength   = 8
	idChars    = "0123456789abcdefghjkmnpqrstvwxyz"
	maxKindLen = 32
)

var (
	tokenRe    = regexp.MustCompile(`(?i)RMASK_((?:[A-Z]+_)+)([0-9A-Z]{8})`)
	prefixRe   = regexp.MustCompile(`(?i)RMASK_[A-Z0-9_]*`)
	kindRe     = regexp.MustCompile(`^[A-Z]+(?:_[A-Z]+)*$`)
	idEncoding = base32.NewEncoding(idChars).WithPadding(base32.NoPadding)
)

// Format makes the placeholder for kind and id.
func Format(kind, id string) string { return Prefix + kind + "_" + id }

// ValidKind reports whether kind can appear in a placeholder.
func ValidKind(kind string) bool { return kindRe.MatchString(kind) && len(kind) <= maxKindLen }

// EncodeID encodes the first five bytes in Crockford base32, most significant
// bits first. It returns an empty string if raw has fewer than five bytes.
// A result made entirely of letters must be discarded by the issuer.
func EncodeID(raw []byte) string {
	const idBytes = IDLength * 5 / 8
	if len(raw) < idBytes {
		return ""
	}
	return idEncoding.EncodeToString(raw[:idBytes])
}

// CheckID validates the canonical form of an ID before issuance.
func CheckID(id string) error {
	if len(id) != IDLength {
		return errInvalidID
	}
	digit := false
	for i := range len(id) {
		if strings.IndexByte(idChars, id[i]) < 0 {
			return errInvalidID
		}
		digit = digit || isDigit(id[i])
	}
	if !digit {
		return errInvalidID
	}
	return nil
}

var errInvalidID = errors.New("rmask: invalid placeholder id")

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func canonicalIssued(p string) (kind, id string, ok bool) {
	n, _ := issuedEnd(p)
	if n == 0 || n != len(p) || !strings.HasPrefix(p, Prefix) {
		return "", "", false
	}
	kind, id = p[len(Prefix):n-IDLength-1], p[n-IDLength:]
	return kind, id, ValidKind(kind) && CheckID(id) == nil
}

// NewID returns a fresh random placeholder id. An id always has a digit, so
// it can never be read as part of a kind (kinds are letters only), even when
// an agent glues two placeholders together.
func NewID() (string, error) {
	for {
		var b [IDLength]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", fmt.Errorf("rmask: no randomness for a placeholder id: %w", err)
		}
		out := make([]byte, IDLength)
		digit := false
		for i, c := range b {
			out[i] = idChars[int(c)%len(idChars)] // 256 is a multiple of 32: no bias
			digit = digit || isDigit(out[i])
		}
		if digit {
			return string(out), nil
		}
	}
}

// Token is a placeholder written in a text.
type Token struct {
	Start, End int
	Text       string // as written (its case may have been changed)
	Canonical  string // RMASK_<KIND>_<id> as Rmask writes it
	Kind, ID   string
}

// FindPlaceholders finds the placeholders in s, in any letter case, even
// where an agent glued one to other text (xRMASK_…): the id is exactly 8
// random characters and is only ever used when it names a mapping, so no
// boundary is needed to read it unambiguously.
func FindPlaceholders(s string) []Token {
	if !containsFold(s, Prefix) {
		return nil
	}
	var out []Token
	for _, m := range tokenRe.FindAllStringSubmatchIndex(s, -1) {
		a, b := m[0], m[1]
		kind := strings.ToUpper(strings.TrimSuffix(s[m[2]:m[3]], "_"))
		id := strings.ToLower(s[m[4]:m[5]])
		out = append(out, Token{Start: a, End: b, Text: s[a:b], Canonical: Format(kind, id), Kind: kind, ID: id})
	}
	return out
}

// findDamaged finds text that starts like a placeholder but is not one any
// more (an id cut short, a kind with a digit): it is reported, never guessed.
func findDamaged(s string, valid []Token) []Token {
	if !containsFold(s, Prefix) {
		return nil
	}
	var out []Token
	for _, m := range prefixRe.FindAllStringIndex(s, -1) {
		a, b := m[0], m[1]
		if a > 0 && isAlnum(s[a-1]) {
			continue
		}
		covered := false
		for _, t := range valid {
			if a < t.End && b > t.Start {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, Token{Start: a, End: b, Text: s[a:b]})
		}
	}
	return out
}

func isAlnum(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToUpper(s), sub)
}
