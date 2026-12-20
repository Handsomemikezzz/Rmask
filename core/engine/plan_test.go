package engine

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"rmask/core/detect"
	"rmask/core/policy"
)

func fixtureID(kind, value string, attempt int) (string, error) {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", kind, value, attempt)))
	return EncodeID(sum[:]), nil
}

func checkPlanParity(t *testing.T, text string, opts Options, m *mem) {
	t.Helper()
	opts.AssignID = fixtureID
	want, legacyErr := Analyze(text, opts, m)
	planned, err := Plan(text, PlanOptions{Options: opts})
	var got *RenderResult
	if err == nil {
		got, err = Render(planned, m, fixtureID)
	}
	if !errors.Is(err, legacyErr) && (err == nil || legacyErr == nil || err.Error() != legacyErr.Error()) {
		t.Fatalf("Analyze and Plan/Render disagree on errors: %v vs %v", legacyErr, err)
	}
	if err != nil {
		return
	}
	if got.Output != want.Output {
		t.Fatalf("Plan/Render output differs from Analyze\ngot:  %q\nwant: %q", got.Output, want.Output)
	}
	for _, entry := range got.New {
		m.put(entry.Placeholder, entry.Value)
	}
	if err := VerifyRendered(text, got.Output, m, got.Check); err != nil {
		t.Fatalf("external verification failed: %v", err)
	}
}

func TestPlanAndRenderMatchAnalyze(t *testing.T) {
	for _, c := range corpus {
		t.Run(c.name, func(t *testing.T) {
			checkPlanParity(t, c.text, Options{}, newMem())
		})
	}
	random := rand.New(rand.NewSource(7))
	pieces := []string{"notes", "ops@example.test", "思考", "password=Fixt7ure1", "v1.2.3",
		"token: abcd1234", "Fixture9876", "api_key: k6JL62Q", "RMASK_TOKEN_12ab34cd", ""}
	for run := range 200 {
		var text strings.Builder
		for range random.Intn(15) {
			text.WriteString(pieces[random.Intn(len(pieces))])
			text.WriteByte("\n ,\t."[random.Intn(5)])
		}
		m := newMem()
		m.put(streamToken, "Fixture9876")
		t.Run(fmt.Sprint(run), func(t *testing.T) {
			checkPlanParity(t, text.String(), Options{Known: m.known()}, m)
		})
	}
}

func TestPlanKeyedContextAndCrossNodePropagation(t *testing.T) {
	secret := "Ab7cdef\"\\\n€"
	keyed, err := Plan(secret, PlanOptions{KeyedContext: "db_password"})
	if err != nil {
		t.Fatal(err)
	}
	first := keyed.Spans()
	if len(first) != 1 || first[0].Value != secret || first[0].Field != "db_password" || !first[0].Selected ||
		first[0].Placeholder != "" || first[0].Kind != detect.KindPassword {
		t.Fatalf("unexpected keyed plan: %+v", first)
	}
	note := "the decoded key is " + secret
	other, err := Plan(note, PlanOptions{Options: Options{Detectors: []detect.Detector{}}})
	if err != nil {
		t.Fatal(err)
	}
	m := newMem()
	firstOutput, err := Render(keyed, m, fixtureID)
	if err != nil || len(firstOutput.New) != 1 {
		t.Fatalf("keyed render failed: %+v %v", firstOutput, err)
	}
	entry := firstOutput.New[0]
	m.put(entry.Placeholder, entry.Value)
	next := other.WithPropagation([]Known{{Value: secret, Kind: entry.Kind}})
	secondOutput, err := Render(next, m, fixtureID)
	if err != nil || len(secondOutput.Reused) != 1 ||
		secondOutput.Output != strings.ReplaceAll(note, secret, entry.Placeholder) || len(other.Spans()) != 0 {
		t.Fatalf("cross-node propagation or reuse failed: %+v %v", secondOutput, err)
	}
	if err := VerifyRendered(note, secondOutput.Output, m, firstOutput.Check); err != nil {
		t.Fatal(err)
	}
}

func TestCrossNodePropagationKeepsShortValueBoundaries(t *testing.T) {
	const value = "a1b2c3"
	plan, err := Plan("prefix "+value+" "+value+"x", PlanOptions{Options: Options{Detectors: []detect.Detector{}}})
	if err != nil {
		t.Fatal(err)
	}
	got := plan.WithPropagation([]Known{{Value: value, Kind: detect.KindSecret}}).Spans()
	if len(got) != 1 || got[0].Value != value || got[0].Start != len("prefix ") {
		t.Fatalf("short propagated value ignored word boundaries: %+v", got)
	}
}

type matcherFunc func(string) ([]KnownMatch, error)

func (fn matcherFunc) Match(text string) ([]KnownMatch, error) { return fn(text) }

func TestPlanBlindMatcherLoadsByIDAndFailsClosed(t *testing.T) {
	const normal = "Fixt7ure123"
	const text = normal + " root " + streamToken
	matcher := matcherFunc(func(string) ([]KnownMatch, error) {
		return []KnownMatch{
			{Start: 0, End: len(normal), ID: "12ab34cd"},
			{Start: len(normal) + 1, End: len(normal) + 5, Placeholder: "RMASK_PASSWORD_90ab12cd", Force: true},
		}, nil
	})
	p, err := Plan(text, PlanOptions{KnownMatcher: matcher})
	if err != nil || len(p.Spans()) != 2 || p.Spans()[0].KnownID != "12ab34cd" || !p.Spans()[1].Forced || len(p.Existing()) != 1 {
		t.Fatalf("unexpected blind spans: %+v %v", p, err)
	}
	if got, err := Render(p, newMem(), fixtureID); err != ErrUnsafe || got != nil {
		t.Fatalf("missing authoritative mapping should fail closed: %+v %v", got, err)
	}
	m := newMem()
	m.put(streamToken, normal)
	m.put("RMASK_PASSWORD_90ab12cd", "root")
	got, err := Render(p, m, fixtureID)
	if err != nil || got.Output != streamToken+" RMASK_PASSWORD_90ab12cd "+streamToken ||
		len(got.New) != 0 || len(got.Reused) != 2 || len(got.Existing) != 1 {
		t.Fatalf("unexpected blind render: %+v %v", got, err)
	}
	if err := VerifyRendered(text, got.Output, m, got.Check); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []matcherFunc{
		func(string) ([]KnownMatch, error) { return nil, errors.New(normal) },
		func(string) ([]KnownMatch, error) {
			return []KnownMatch{{Start: 0, End: len(text) + 1}}, nil
		},
		func(string) ([]KnownMatch, error) {
			return []KnownMatch{{Start: 0, End: len(normal), ID: "12ab34cu"}}, nil
		},
	} {
		if plan, err := Plan(text, PlanOptions{KnownMatcher: bad}); plan != nil || err != errKnownMatch ||
			strings.Contains(err.Error(), normal) {
			t.Fatalf("invalid matcher must fail closed with a safe error: %v", err)
		}
	}
}

func TestForceKnownWordBoundariesAndExceptions(t *testing.T) {
	text := "root rootfs root_fs pass1 bypass1 admin ab abc " + streamToken
	config := policy.Default()
	config.Allow = []string{"admin"}
	values := []Known{{Value: "root"}, {Value: "pass1"}, {Value: "admin"}, {Value: "ab"},
		{Value: "a"}, {Value: streamToken}}
	opts := Options{Policy: &config, ForceKnown: values}
	a := mustAnalyze(t, text, Options{Policy: &config, ForceKnown: values, AssignID: fixtureID}, newMem())
	if len(a.Selected()) != 3 || !strings.Contains(a.Output, " rootfs root_fs ") ||
		!strings.Contains(a.Output, " bypass1 admin ") || !strings.HasSuffix(a.Output, " abc "+streamToken) {
		t.Fatalf("unexpected forced selections: %+v", a)
	}
	checkPlanParity(t, text, opts, newMem())
	if !HasLeakedValue("root!", "root", true) || HasLeakedValue("rootfs root_fs", "root", true) ||
		HasLeakedValue(streamToken, streamToken, true) || HasLeakedValue("xabc123", "abc123", false) ||
		!HasLeakedValue(" abc123 ", "abc123", false) {
		t.Fatal("residual checks must respect the matching mode and protected tokens")
	}
}

func TestCompiledPolicyParityAndConcurrentUse(t *testing.T) {
	cfg := policy.Default()
	cfg.Heuristic = false
	cfg.Terms = []string{"fixture"}
	cfg.Allow = []string{"F1xAllowed"}
	cfg.Kinds[detect.KindEmail] = policy.Off
	cfg.Rules = []policy.Rule{
		{Name: "match a group", Kind: detect.KindToken, Match: policy.MatchRegex, Pattern: `ref=(REF[0-9]+)`},
		{Name: "prefix", Kind: detect.KindSecret, Match: policy.MatchPrefix, Pattern: "prefix-"},
	}
	compiled, err := policy.Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	text := "fixture ref=REF123 ref=REF456 prefix-aa77 password=F1xAllowed user@example.test"
	want := mustAnalyze(t, text, Options{Policy: &cfg, AssignID: fixtureID}, newMem())
	if len(want.Selected()) != 4 {
		t.Fatalf("test input should exercise an allow, a term, a prefix, and two regex matches: %+v", want)
	}
	cfg.Rules[0].Pattern = "["
	for i := range 24 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			got := mustAnalyze(t, text, Options{Policy: &cfg, CompiledPolicy: compiled, AssignID: fixtureID}, newMem())
			if !reflect.DeepEqual(got, want) {
				t.Fatal("compiled strategy differs from validated raw strategy")
			}
		})
	}
}

// A forced value is masked wherever either residual rule would see it, and
// VerifyRendered applies both rules to forced values.
func TestForceKnownKeepsOrdinaryResidualCheck(t *testing.T) {
	const value = "ab12cd" // repeatable, shorter than the Known threshold
	text := "id_ab12cd and ab12cd"
	a := mustAnalyze(t, text, Options{ForceKnown: []Known{{Value: value}}, AssignID: fixtureID}, newMem())
	if HasLeakedValue(a.Output, value, false) || HasLeakedValue(a.Output, value, true) {
		t.Fatalf("forced value left in output: %q", a.Output)
	}
	// "id_ab12cd" passes the word-boundary rule alone, but not the ordinary one.
	if err := VerifyRendered(text, text, newMem(), VerifyOptions{ForceKnown: []string{value}}); err != ErrUnsafe {
		t.Fatalf("a forced value visible to the ordinary rule was accepted: %v", err)
	}
	if err := VerifyRendered("root_fs", "root_fs", newMem(), VerifyOptions{ForceKnown: []string{"root"}}); err != nil {
		t.Fatalf("a non-repeatable forced value inside a word was rejected: %v", err)
	}
}

func TestVerifyRenderedChecksAllSelectedValuesInOnePass(t *testing.T) {
	selected := []string{"alpha123", "beta456", "gamma789", "delta012"}
	verifier := NewRenderVerifier(VerifyOptions{Selected: selected})
	if err := verifier.Verify("safe beta456", "safe beta456", newMem()); err != ErrUnsafe {
		t.Fatalf("a residual selected value passed verification: %v", err)
	}
	if err := verifier.Verify("safe text", "safe text", newMem()); err != nil {
		t.Fatalf("clean text failed verification: %v", err)
	}
}
