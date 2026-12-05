package policy

import (
	"slices"
	"testing"

	"rmask/core/detect"
)

func TestCompileOwnsNormalizedSnapshot(t *testing.T) {
	cfg := Default()
	cfg.Kinds[detect.KindEmail] = Off
	cfg.Terms = []string{" fixture ", "fixture"}
	cfg.Allow = []string{" example7 "}
	cfg.Rules = []Rule{{Name: " fixture ", Kind: detect.KindToken, Match: MatchRegex, Pattern: "(demo[0-9]+)"}}
	p, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Kinds[detect.KindEmail] = Mask
	cfg.Terms[0], cfg.Allow[0], cfg.Rules[0].Pattern = "changed", "changed", "changed"
	copy := p.Config()
	copy.Kinds[detect.KindEmail] = Mask
	copy.Terms[0], copy.Allow[0], copy.Rules[0].Pattern = "changed", "changed", "changed"

	terms, _, _ := p.Terms()
	if p.ActionFor(detect.KindEmail) != Off || !p.Allows("example7") || p.Allows("changed") ||
		!slices.Equal(slices.Collect(terms), []string{"fixture"}) {
		t.Fatal("compiled snapshot changed after editing its sources or copies")
	}
	rules := slices.Collect(p.Rules())
	if len(rules) != 1 || rules[0].Rule().Name != "fixture" ||
		len(rules[0].FindAllStringSubmatchIndex("a demo72", -1)) != 1 {
		t.Fatal("compiled matcher or rule definition was lost")
	}
}

func TestCompileRejectsInvalidRegex(t *testing.T) {
	for _, pattern := range []string{"[invalid-fixture", "a*"} {
		cfg := Default()
		cfg.Rules = []Rule{{Name: "fixture", Kind: detect.KindSecret, Match: MatchRegex, Pattern: pattern}}
		if p, err := Compile(cfg); p != nil || err == nil || err.Error() == pattern {
			t.Fatalf("expected a safe compile error, got %v", err)
		}
	}
}
