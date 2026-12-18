// Package authn resolves trusted request identity from virtual keys.
package authn

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"rmask/llm/identity"
)

var ErrUnauthenticated = errors.New("authn: invalid or missing virtual key")

// Principal is the trusted identity a virtual key resolves to.
type Principal = identity.Principal

type Credential struct {
	Hash      [32]byte
	Principal Principal
}
type Authenticator struct{ credentials []Credential }

func New(entries []Credential) (*Authenticator, error) {
	if len(entries) == 0 {
		return nil, identity.ErrIdentity
	}
	a := &Authenticator{credentials: make([]Credential, len(entries))}
	seen := make(map[[32]byte]bool)
	for i, c := range entries {
		p := c.Principal
		normalized, err := identity.NormalizeIdentity(p.PrincipalID)
		if err != nil || normalized == "" || normalized != p.PrincipalID || !identity.ValidLabel(p.Tenant) || !identity.ValidLabel(p.KeyID) || seen[c.Hash] || c.Hash == ([32]byte{}) {
			return nil, identity.ErrIdentity
		}
		seen[c.Hash] = true
		for _, role := range p.Roles {
			if !identity.ValidLabel(role) {
				return nil, identity.ErrIdentity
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
