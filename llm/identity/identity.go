// Package identity holds the trusted request identity and the scope
// primitives derived from it. How a caller authenticates (virtual keys,
// OIDC, a local single user) is the caller's concern; the identity it
// produces must come from that authentication, never from a request body.
package identity

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"rmask/llm/keys"
)

var ErrIdentity = errors.New("authn: invalid identity")

type Principal struct {
	Tenant      string
	PrincipalID string
	Roles       []string
	KeyID       string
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
