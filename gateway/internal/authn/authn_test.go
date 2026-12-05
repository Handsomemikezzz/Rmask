package authn

import (
	"net/http"
	"strings"
	"testing"

	"rmask/gateway/internal/keys"
)

func TestVirtualKeyAndTrustedPrincipal(t *testing.T) {
	a, err := New([]Credential{{Hash: HashKey("test-only-key"), Principal: Principal{Tenant: "fixture",
		PrincipalID: "sample@example.test", Roles: []string{"ci-bot"}, KeyID: "one"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []http.Header{
		{"Authorization": {"Bearer test-only-key"}, "X-Tenant": {"do-not-trust"}},
		{"X-Api-Key": {"test-only-key"}},
	} {
		p, err := a.Authenticate(h)
		if err != nil || p.Tenant != "fixture" || p.KeyID != "one" || len(p.Roles) != 1 {
			t.Fatalf("bad identity: %v", err)
		}
		p.Roles[0] = "changed"
	}
	for _, h := range []http.Header{
		{}, {"Authorization": {"Bearer invalid-token"}},
		{"Authorization": {"Basic test-only-key"}}, {"Authorization": {"Bearer test-only-key"}, "X-Api-Key": {"test-only-key"}},
	} {
		if _, err := a.Authenticate(h); err != ErrUnauthenticated {
			t.Fatalf("missing or invalid key: %v", err)
		}
	}
}
func TestComputeScopeIDNormalization(t *testing.T) {
	key := keys.Key{12}
	one, err := ComputeScopeID(key, " principal ", " session ")
	if err != nil || len(one) != 64 {
		t.Fatalf("scope identity: %v", err)
	}
	two, err := ComputeScopeID(key, "principal", "session")
	if err != nil || one != two {
		t.Fatal("equivalent identities diverged")
	}
	a, _ := ComputeScopeID(key, "a", "bc")
	b, _ := ComputeScopeID(key, "ab", "c")
	foreign, _ := ComputeScopeID(keys.Key{13}, "principal", "session")
	if a == b || one == foreign {
		t.Fatal("ambiguous or cross-tenant scope")
	}
	for _, bad := range []string{"\nprincipal", "principal\x00", strings.Repeat("x", 257)} {
		if _, err := ComputeScopeID(key, bad, ""); err != ErrIdentity {
			t.Fatalf("invalid identifier: %v", err)
		}
	}
}
