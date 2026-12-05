package authz

import (
	"context"
	"crypto/subtle"
	"errors"

	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/store"
)

var ErrContinuation = errors.New("authz: continuation not authorized")

// ResolveContinuation validates an upstream response reference and returns
// the registered scope. requestedScope is empty when no session narrowing
// signal was supplied. A storage error stays distinct from a forbidden ref.
func ResolveContinuation(ctx context.Context, db store.Store, ring *keys.TenantKeys,
	principal authn.Principal, responseID, route, requestedScope string) (store.Scope, error) {
	if ring == nil || ring.Tenant() != principal.Tenant || responseID == "" || len(responseID) > 256 ||
		!authn.ValidLabel(route) || principal.PrincipalID == "" {
		return store.Scope{}, ErrContinuation
	}
	key := ring.TenantRespHMACKey()
	index := keys.ResponseIndex(key, responseID)
	owner, ok, err := db.GetResponseOwner(ctx, principal.Tenant, index)
	if err != nil {
		return store.Scope{}, err
	}
	candidate := store.Scope{Tenant: principal.Tenant, ID: owner.ScopeID}
	expected := keys.PrincipalIndex(key, principal.PrincipalID)
	if !ok || !candidate.Valid() || owner.UpstreamRoute != route ||
		(requestedScope != "" && requestedScope != owner.ScopeID) ||
		subtle.ConstantTimeCompare([]byte(owner.PrincipalIndex), []byte(expected)) != 1 {
		return store.Scope{}, ErrContinuation
	}
	return candidate, nil
}
