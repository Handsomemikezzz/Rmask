package authn

import (
	"net/http"
	"testing"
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
