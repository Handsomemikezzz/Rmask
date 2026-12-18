package filter

import (
	"errors"
	"testing"

	"rmask/core/detect"
	"rmask/core/policy"
)

func TestCheckPolicyKeepsCredentialsMasked(t *testing.T) {
	compile := func(edit func(*policy.Config)) *policy.Compiled {
		cfg := policy.Default()
		edit(&cfg)
		p, err := policy.Compile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if err := CheckPolicy(compile(func(*policy.Config) {})); err != nil {
		t.Fatalf("default policy refused: %v", err)
	}
	if err := CheckPolicy(compile(func(c *policy.Config) { c.Kinds[detect.KindEmail] = policy.Off })); err != nil {
		t.Fatal("turning a non-credential kind off was refused")
	}
	if err := CheckPolicy(compile(func(c *policy.Config) { c.Kinds[detect.KindAPIKey] = policy.Suggest })); !errors.Is(err, ErrCredentialPolicy) {
		t.Fatal("a weakened credential kind was accepted")
	}
	if err := CheckPolicy(compile(func(c *policy.Config) {
		c.Allow = []string{"sk-ant-api03-" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
	})); !errors.Is(err, ErrCredentialPolicy) {
		t.Fatal("an allow-listed credential was accepted")
	}
	if err := CheckPolicy(nil); !errors.Is(err, ErrPolicy) {
		t.Fatal("a missing policy was accepted")
	}
}
