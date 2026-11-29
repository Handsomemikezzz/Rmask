package engine

import (
	"strings"
	"testing"

	"rmask/core/detect"
	"rmask/core/policy"
)

const (
	pEmail = "alice.wong@example.com"
	pHeur  = "Zq8Xv2Lm9Kp4Rt7Wy3Bn6Hd1"
)

func withPolicy(f func(c *policy.Config)) *policy.Config {
	c := policy.Default()
	f(&c)
	return &c
}

func find(a *Analysis, value string) *Item {
	for i := range a.Items {
		if a.Items[i].Value == value {
			return &a.Items[i]
		}
	}
	return nil
}

// A nil policy is the old behaviour, byte for byte, and so is the default policy.
func TestPolicyNilAndDefaultMatchOldBehaviour(t *testing.T) {
	text := "mail " + pEmail + "\nDB_PASSWORD=Sup3rS3cret!\nnote " + pHeur
	base := mustAnalyze(t, text, Options{}, newMem())
	d := policy.Default()
	with := mustAnalyze(t, text, Options{Policy: &d}, newMem())
	if len(base.Items) != len(with.Items) {
		t.Fatalf("items differ: %d vs %d", len(base.Items), len(with.Items))
	}
	for i := range base.Items {
		a, b := base.Items[i], with.Items[i]
		if a.Value != b.Value || a.Kind != b.Kind || a.Selected != b.Selected || a.Detector != b.Detector {
			t.Fatalf("item %d differs: %+v vs %+v", i, a, b)
		}
	}
}

func TestPolicyKindOffDropsFindings(t *testing.T) {
	text := "mail " + pEmail
	if it := find(mustAnalyze(t, text, Options{}, newMem()), pEmail); it == nil || !it.Selected {
		t.Fatalf("setup: the email should be masked by default: %+v", it)
	}
	p := withPolicy(func(c *policy.Config) { c.Kinds[detect.KindEmail] = policy.Off })
	a := mustAnalyze(t, text, Options{Policy: p}, newMem())
	if a.Output != text || find(a, pEmail) != nil {
		t.Fatalf("an off kind was still reported: %q %+v", a.Output, a.Items)
	}
	// a value picked by hand is not affected
	b := mustAnalyze(t, text, Options{Policy: p, Include: []string{pEmail}}, newMem())
	if strings.Contains(b.Output, pEmail) {
		t.Fatalf("Include did not beat an off kind: %q", b.Output)
	}
}

func TestPolicyKindSuggestIsUnselected(t *testing.T) {
	text := "mail " + pEmail
	p := withPolicy(func(c *policy.Config) { c.Kinds[detect.KindEmail] = policy.Suggest })
	a := mustAnalyze(t, text, Options{Policy: p}, newMem())
	it := find(a, pEmail)
	if it == nil || it.Selected || a.Output != text {
		t.Fatalf("want an unselected suggestion, got %+v / %q", it, a.Output)
	}
	b := mustAnalyze(t, text, Options{Policy: p, Include: []string{pEmail}}, newMem())
	if strings.Contains(b.Output, pEmail) {
		t.Fatalf("an accepted suggestion was not masked: %q", b.Output)
	}
}

func TestPolicyHeuristicSwitch(t *testing.T) {
	text := "here is the thing: " + pHeur
	if a := mustAnalyze(t, text, Options{}, newMem()); find(a, pHeur) == nil {
		t.Fatal("setup: the heuristic should suggest the token")
	}
	off := withPolicy(func(c *policy.Config) { c.Heuristic = false })
	if a := mustAnalyze(t, text, Options{Policy: off}, newMem()); len(a.Items) != 0 {
		t.Fatalf("the heuristic ran while off: %+v", a.Items)
	}
	// explicit detectors are taken as given
	a := mustAnalyze(t, text, Options{Policy: off, Detectors: []detect.Detector{detect.Heuristic{}}}, newMem())
	if find(a, pHeur) == nil {
		t.Fatal("explicit detectors were overridden")
	}
	// rules still run
	if a := mustAnalyze(t, "DB_PASSWORD=Sup3rS3cret!", Options{Policy: off}, newMem()); a.Output == "DB_PASSWORD=Sup3rS3cret!" {
		t.Fatal("rules stopped running with the heuristic off")
	}
}

func TestPolicyTerms(t *testing.T) {
	m := newMem
	// exact case, whole word
	p := withPolicy(func(c *policy.Config) { c.Terms = []string{"Falcon"} })
	a := mustAnalyze(t, "Falcon, falcon, Falconry and Falcon_x and (Falcon).", Options{Policy: p}, m())
	it := find(a, "Falcon")
	if it == nil || !it.Selected || it.Count != 2 || it.Detector != "term" || it.Kind != detect.KindSecret {
		t.Fatalf("whole-word term: %+v", it)
	}
	if !strings.Contains(a.Output, "falcon") || !strings.Contains(a.Output, "Falconry") || !strings.Contains(a.Output, "Falcon_x") {
		t.Fatalf("a term was masked inside a longer word: %q", a.Output)
	}
	// not whole word: inside words too
	p = withPolicy(func(c *policy.Config) { c.Terms = []string{"Falcon"}; c.TermsWholeWord = false })
	a = mustAnalyze(t, "Falconry", Options{Policy: p}, m())
	if strings.Contains(a.Output, "Falcon") {
		t.Fatalf("substring term not masked: %q", a.Output)
	}
	// ignore case: every spelling is its own value
	p = withPolicy(func(c *policy.Config) { c.Terms = []string{"Falcon"}; c.TermsIgnoreCase = true })
	a = mustAnalyze(t, "Falcon FALCON falcon", Options{Policy: p}, m())
	for _, v := range []string{"Falcon", "FALCON", "falcon"} {
		if it := find(a, v); it == nil || !it.Selected {
			t.Fatalf("%q not masked with ignore-case: %+v", v, a.Items)
		}
	}
	if strings.ContainsAny(a.Output, "Ff") && strings.Contains(strings.ToLower(a.Output), "falcon") {
		t.Fatalf("output still holds the term: %q", a.Output)
	}
	// two letters is enough, even though known values need eight
	p = withPolicy(func(c *policy.Config) { c.Terms = []string{"zx"} })
	if a := mustAnalyze(t, "a zx b", Options{Policy: p}, m()); a.Output == "a zx b" {
		t.Fatal("a two-letter term was not masked")
	}
	// the user unticking a term's item is respected
	p = withPolicy(func(c *policy.Config) { c.Terms = []string{"Falcon"} })
	if a := mustAnalyze(t, "Falcon", Options{Policy: p, Ignore: []string{"Falcon"}}, m()); a.Output != "Falcon" {
		t.Fatalf("Ignore did not apply to a term: %q", a.Output)
	}
}

// Whole-word checks look only at ASCII letters, digits and underscore, so a
// term inside Chinese text (which has no spaces) is found, and next to an
// ASCII word it is not.
func TestPolicyTermsChinese(t *testing.T) {
	p := withPolicy(func(c *policy.Config) { c.Terms = []string{"张三丰", "Acme"} })
	a := mustAnalyze(t, "请联系张三丰老师，来自Acme公司，xAcme不算", Options{Policy: p}, newMem())
	if strings.Contains(a.Output, "张三丰") || strings.Contains(a.Output, "Acme公司") {
		t.Fatalf("Chinese-neighbour terms not masked: %q", a.Output)
	}
	if !strings.Contains(a.Output, "xAcme") {
		t.Fatalf("a term inside an ASCII word was masked: %q", a.Output)
	}
}

func TestPolicyAllow(t *testing.T) {
	text := "mail " + pEmail + " and DB_PASSWORD=Sup3rS3cret! and " + pHeur
	p := withPolicy(func(c *policy.Config) { c.Allow = []string{pEmail, "Sup3rS3cret!", pHeur} })
	a := mustAnalyze(t, text, Options{Policy: p}, newMem())
	if a.Output != text || len(a.Items) != 0 {
		t.Fatalf("allowed values were masked or suggested: %q %+v", a.Output, a.Items)
	}
	// Include beats Allow
	b := mustAnalyze(t, text, Options{Policy: p, Include: []string{pEmail}}, newMem())
	if strings.Contains(b.Output, pEmail) || !strings.Contains(b.Output, "Sup3rS3cret!") {
		t.Fatalf("Include did not beat Allow, or leaked the rest: %q", b.Output)
	}
	// allow covers terms and custom rules too
	p = withPolicy(func(c *policy.Config) {
		c.Terms = []string{"Falcon"}
		c.Allow = []string{"Falcon"}
	})
	if a := mustAnalyze(t, "Falcon", Options{Policy: p}, newMem()); a.Output != "Falcon" {
		t.Fatalf("Allow did not cover a term: %q", a.Output)
	}
}

func TestPolicyAllowCoversKnownValues(t *testing.T) {
	const v = "Hunter2-Production-Pw"
	m := newMem()
	m.put("RMASK_PASSWORD_7a3f9c21", v)
	text := "the value is " + v
	if a := mustAnalyze(t, text, Options{Known: m.known()}, m); a.Output == text {
		t.Fatal("setup: a known value should be masked")
	}
	p := withPolicy(func(c *policy.Config) { c.Allow = []string{v} })
	if a := mustAnalyze(t, text, Options{Known: m.known(), Policy: p}, m); a.Output != text {
		t.Fatalf("Allow did not cover a known value: %q", a.Output)
	}
	// but Include still wins
	if a := mustAnalyze(t, text, Options{Known: m.known(), Policy: p, Include: []string{v}}, m); a.Output == text {
		t.Fatal("Include did not beat Allow for a known value")
	}
}

func TestPolicyPrefixRule(t *testing.T) {
	p := withPolicy(func(c *policy.Config) {
		c.Rules = []policy.Rule{{Name: "Acme key", Kind: detect.KindAPIKey, Match: policy.MatchPrefix, Pattern: "acme_"}}
	})
	text := "use acme_Ab12.Cd-34 now; also acme_xy and notacme_Ab12Cd34 and acme_Zz99Zz99."
	a := mustAnalyze(t, text, Options{Policy: p}, newMem())
	it := find(a, "acme_Ab12.Cd-34")
	if it == nil || !it.Selected || it.Kind != detect.KindAPIKey || it.Detector != "custom" || it.Rule != "Acme key" {
		t.Fatalf("prefix token: %+v", it)
	}
	if find(a, "acme_Zz99Zz99") == nil { // the sentence's full stop is not part of it
		t.Fatalf("trailing punctuation was taken into the token: %+v", a.Items)
	}
	if !strings.Contains(a.Output, "acme_xy") || !strings.Contains(a.Output, "notacme_Ab12Cd34") {
		t.Fatalf("a short tail or a mid-word prefix was masked: %q", a.Output)
	}
}

func TestPolicyRegexRule(t *testing.T) {
	p := withPolicy(func(c *policy.Config) {
		c.Rules = []policy.Rule{
			{Name: "ticket", Kind: detect.KindSecret, Match: policy.MatchRegex, Pattern: `CASE-\d{6}`},
			{Name: "host", Kind: detect.KindToken, Match: policy.MatchRegex, Pattern: `host=(\w+)\.corp`},
		}
	})
	a := mustAnalyze(t, "see CASE-123456 on host=build7.corp", Options{Policy: p}, newMem())
	if it := find(a, "CASE-123456"); it == nil || !it.Selected {
		t.Fatalf("whole match: %+v", a.Items)
	}
	if it := find(a, "build7"); it == nil || !it.Selected || it.Kind != detect.KindToken {
		t.Fatalf("capture group: %+v", a.Items)
	}
	if !strings.Contains(a.Output, "host=RMASK_TOKEN_") || !strings.Contains(a.Output, ".corp") {
		t.Fatalf("only the group should be replaced: %q", a.Output)
	}
}

// What the user wrote is not a guess: kind actions do not weaken it.
func TestPolicyCustomRulesIgnoreKindActions(t *testing.T) {
	p := withPolicy(func(c *policy.Config) {
		c.Kinds[detect.KindSecret] = policy.Suggest
		c.Kinds[detect.KindEmail] = policy.Off
		c.Terms = []string{"Falcon"}
		c.Rules = []policy.Rule{{Name: "mail", Kind: detect.KindEmail, Match: policy.MatchRegex, Pattern: `\w+@corp\.example`}}
	})
	a := mustAnalyze(t, "Falcon bob@corp.example", Options{Policy: p}, newMem())
	if strings.Contains(a.Output, "Falcon") || strings.Contains(a.Output, "bob@corp.example") {
		t.Fatalf("a user rule was weakened by a kind action: %q", a.Output)
	}
}

func TestPolicyUserRulesRoundTrip(t *testing.T) {
	p := withPolicy(func(c *policy.Config) {
		c.Terms = []string{"Falcon", "张三"}
		c.TermsIgnoreCase = true
		c.Rules = []policy.Rule{{Name: "p", Kind: detect.KindToken, Match: policy.MatchPrefix, Pattern: "tok_"}}
	})
	text := "FALCON 张三 tok_abcd1234 falcon\nDB_PASSWORD=Sup3rS3cret!"
	m := newMem()
	a := mustAnalyze(t, text, Options{Policy: p}, m)
	if r := Restore(a.Output, m2(a, m)); r.Output != text {
		t.Fatalf("round trip: %q", r.Output)
	}
}

// m2 is m with the analysis's placeholders committed.
func m2(a *Analysis, m *mem) *mem { m.commit(a); return m }

func TestPolicyInvalidFailsClosed(t *testing.T) {
	bad := policy.Default()
	bad.Kinds[detect.KindPassword] = policy.Off
	if _, err := Analyze("DB_PASSWORD=Sup3rS3cret!", Options{Policy: &bad}, newMem()); err != ErrBadPolicy {
		t.Fatalf("turning a credential off was accepted: %v", err)
	}
	bad = policy.Default()
	bad.Rules = []policy.Rule{{Name: "x", Kind: detect.KindSecret, Match: policy.MatchRegex, Pattern: `(`}}
	if _, err := Analyze("text", Options{Policy: &bad}, newMem()); err != ErrBadPolicy {
		t.Fatalf("a bad regular expression was accepted: %v", err)
	}
}
