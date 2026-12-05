package authz

import (
	"context"
	"testing"
	"time"

	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/store"
)

func TestRestorePolicies(t *testing.T) {
	rules := []Rule{
		{Match: Match{Role: Values{"ci-bot"}}, Action: ActionMasked},
		{Match: Match{Tool: Values{"web_fetch", "send_email"}}, Where: PositionToolArgs, Action: ActionMasked},
		{Match: Match{Principal: Values{"person"}, KeyID: Values{"restricted"}, Endpoint: Values{"/v1/responses"}}, Action: ActionMasked},
	}
	p, err := Compile(Config{Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	rules[0].Match.Role[0] = "edited"
	base := authn.Principal{Tenant: "t", PrincipalID: "person", KeyID: "ordinary"}
	bot := base
	bot.Roles = []string{"ci-bot"}
	restricted := base
	restricted.KeyID = "restricted"
	for _, tc := range []struct {
		q    RestoreQuery
		want Action
	}{
		{RestoreQuery{Principal: base, Position: PositionText}, ActionRestore},
		{RestoreQuery{Principal: bot, Position: PositionText}, ActionMasked},
		{RestoreQuery{Principal: base, Position: PositionText, ToolName: "web_fetch"}, ActionRestore},
		{RestoreQuery{Principal: base, Position: PositionToolArgs, ToolName: "web_fetch"}, ActionMasked},
		{RestoreQuery{Principal: base, Position: PositionToolArgs, ToolName: "local_lookup"}, ActionRestore},
		{RestoreQuery{Principal: base, Position: PositionToolArgs}, ActionMasked},
		{RestoreQuery{Principal: restricted, Position: PositionText, Endpoint: "/v1/responses"}, ActionMasked},
		{RestoreQuery{Principal: restricted, Position: PositionText, Endpoint: "/v1/messages"}, ActionRestore},
	} {
		if got := p.Decide(tc.q); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
	explicit, err := Compile(Config{Default: ActionMasked})
	if err != nil || explicit.Decide(RestoreQuery{Position: PositionText}) != ActionMasked {
		t.Fatal("explicit masked default ignored")
	}
}

func TestResolveContinuationOwnership(t *testing.T) {
	ctx := context.Background()
	ring, err := keys.NewTenantKeys("fixture", keys.Key{3}, map[uint32]keys.Key{1: {4}})
	if err != nil {
		t.Fatal(err)
	}
	db := store.NewMemory(store.Options{})
	principal := authn.Principal{Tenant: "fixture", PrincipalID: "synthetic@example.test"}
	scope, err := authn.ComputeScopeID(ring.TenantScopeHMACKey(), principal.PrincipalID, "session")
	if err != nil {
		t.Fatal(err)
	}
	k := ring.TenantRespHMACKey()
	index := keys.ResponseIndex(k, "resp_fixture")
	err = db.PutResponseOwner(ctx, principal.Tenant, index, store.Owner{
		PrincipalIndex: keys.PrincipalIndex(k, principal.PrincipalID), ScopeID: scope, UpstreamRoute: "primary",
	}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ResolveContinuation(ctx, db, ring, principal, "resp_fixture", "primary", ""); err != nil || got.ID != scope {
		t.Fatalf("valid continuation did not inherit the registered scope: %v", err)
	}
	other := principal
	other.PrincipalID = "different@example.test"
	for _, tc := range []struct {
		actor                    authn.Principal
		response, route, session string
	}{
		{other, "resp_fixture", "primary", ""},
		{principal, "resp_fixture", "secondary", ""},
		{principal, "resp_fixture", "primary", "mismatched"},
		{principal, "resp_unknown", "primary", ""},
	} {
		if got, err := ResolveContinuation(ctx, db, ring, tc.actor, tc.response, tc.route, tc.session); err != ErrContinuation || got.Valid() {
			t.Fatalf("unexpected continuation result: %v", err)
		}
	}
}
