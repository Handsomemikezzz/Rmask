package identity

import (
	"strings"
	"testing"

	"rmask/llm/keys"
)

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
