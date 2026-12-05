// Package authn resolves trusted request identity from virtual keys.
package authn

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"rmask/gateway/internal/keys"
)

var (
	ErrUnauthenticated = errors.New("authn: invalid or missing virtual key")
	ErrIdentity        = errors.New("authn: invalid identity")
)

type Principal struct {
	Tenant      string
	PrincipalID string
	Roles       []string
	KeyID       string
}
type Credential struct {
	Hash      [32]byte
	Principal Principal
}
type Authenticator struct{ credentials []Credential }

func New(entries []Credential) (*Authenticator, error) {
	if len(entries) == 0 {
		return nil, ErrIdentity
	}
	a := &Authenticator{credentials: make([]Credential, len(entries))}
	seen := make(map[[32]byte]bool)
	for i, c := range entries {
		p := c.Principal
		normalized, err := NormalizeIdentity(p.PrincipalID)
		if err != nil || normalized == "" || normalized != p.PrincipalID || !ValidLabel(p.Tenant) || !ValidLabel(p.KeyID) || seen[c.Hash] || c.Hash == ([32]byte{}) {
			return nil, ErrIdentity
		}
		seen[c.Hash] = true
		for _, role := range p.Roles {
			if !ValidLabel(role) {
				return nil, ErrIdentity
			}
		}
		c.Principal.Roles = append([]string(nil), p.Roles...)
		a.credentials[i] = c
	}
	return a, nil
}

func HashKey(raw string) [32]byte { return sha256.Sum256([]byte(raw)) }

func (a *Authenticator) Authenticate(header http.Header) (Principal, error) {
	bearer := header.Values("Authorization")
	api := header.Values("X-Api-Key")
	var raw string
	switch {
	case len(bearer) == 1 && len(api) == 0:
		scheme, token, ok := strings.Cut(bearer[0], " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			return Principal{}, ErrUnauthenticated
		}
		raw = token
	case len(api) == 1 && len(bearer) == 0:
		raw = api[0]
	default:
		return Principal{}, ErrUnauthenticated
	}
	if len(raw) == 0 || len(raw) > 4096 || strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) || r == ',' }) {
		return Principal{}, ErrUnauthenticated
	}
	hash := HashKey(raw)
	match := -1
	for i, c := range a.credentials {
		match = subtle.ConstantTimeSelect(subtle.ConstantTimeCompare(hash[:], c.Hash[:]), i, match)
	}
	if match < 0 {
		return Principal{}, ErrUnauthenticated
	}
	p := a.credentials[match].Principal
	p.Roles = append([]string(nil), p.Roles...)
	return p, nil
}

// ValidLabel validates identifiers used as trusted metadata or Redis key components.
func ValidLabel(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func NormalizeIdentity(value string) (string, error) {
	if len(value) > 256 || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
		return "", ErrIdentity
	}
	return strings.TrimSpace(value), nil
}
func ComputeScopeID(key keys.Key, principalID, sessionKey string) (string, error) {
	principal, err := NormalizeIdentity(principalID)
	if err != nil || principal == "" {
		return "", ErrIdentity
	}
	session, err := NormalizeIdentity(sessionKey)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write(keys.EncodeLengthPrefixed(principal, session))
	return hex.EncodeToString(mac.Sum(nil)), nil
}
