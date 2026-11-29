package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"rmask/core/vault"
)

var testKey = vault.StaticKey(bytes.Repeat([]byte{7}, 32))

func TestDefaultIsValid(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(c.Kinds) != 9 || !c.Heuristic || !c.TermsWholeWord || c.TermsIgnoreCase {
		t.Fatalf("%+v", c)
	}
	b, _ := json.Marshal(c)
	for _, want := range []string{`"terms":[]`, `"allow":[]`, `"rules":[]`, `"heuristic":true`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("%s missing from %s", want, b)
		}
	}
}

func TestNormalize(t *testing.T) {
	c := Config{
		Kinds: map[string]Action{"EMAIL": ""},
		Terms: []string{"  Falcon ", "", "Falcon", "  ", "Acme Corp", "Falcon"},
		Allow: nil,
		Rules: []Rule{{Name: " a ", Kind: "SECRET", Match: "prefix", Pattern: " ab_ "}, {}, {Name: "r", Kind: "SECRET", Match: "regex", Pattern: " x "}},
	}
	n := c.Normalize()
	if !reflect.DeepEqual(n.Terms, []string{"Falcon", "Acme Corp"}) {
		t.Fatalf("terms: %q", n.Terms)
	}
	if n.Allow == nil || len(n.Allow) != 0 {
		t.Fatalf("allow should be an empty slice: %#v", n.Allow)
	}
	if len(n.Kinds) != 9 || n.Kinds["EMAIL"] != Mask || n.Kinds["PASSWORD"] != Mask {
		t.Fatalf("kinds: %v", n.Kinds)
	}
	if len(n.Rules) != 2 || n.Rules[0].Name != "a" || n.Rules[0].Pattern != "ab_" || n.Rules[1].Pattern != " x " {
		t.Fatalf("rules: %+v", n.Rules)
	}
	if len(c.Terms) != 6 || len(c.Kinds) != 1 {
		t.Fatal("Normalize changed its receiver")
	}
}

func TestValidate(t *testing.T) {
	ok := func(f func(c *Config)) Config { c := Default(); f(&c); return c }
	long := strings.Repeat("x", 257)
	many := make([]string, 1001)
	for i := range many {
		many[i] = "term" + strings.Repeat("x", i%10) + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676))
	}
	rule := func(r Rule) Config { return ok(func(c *Config) { c.Rules = []Rule{r} }) }
	good := Rule{Name: "n", Kind: "SECRET", Match: "regex", Pattern: "abc+"}
	rr := func(f func(r *Rule)) Rule { r := good; f(&r); return r }

	cases := []struct {
		name string
		c    Config
		want string // "" = valid
	}{
		{"default", Default(), ""},
		{"suggest ok for a credential", ok(func(c *Config) { c.Kinds["PASSWORD"] = Suggest }), ""},
		{"off ok for pii", ok(func(c *Config) { c.Kinds["EMAIL"] = Off }), ""},
		{"off credential", ok(func(c *Config) { c.Kinds["API_KEY"] = Off }), "credential kinds cannot be turned off"},
		{"unknown kind", ok(func(c *Config) { c.Kinds["NOPE"] = Mask }), "unknown detection kind"},
		{"unknown action", ok(func(c *Config) { c.Kinds["EMAIL"] = "block" }), "unknown action"},
		{"short term", ok(func(c *Config) { c.Terms = []string{"a"} }), "term is too short"},
		{"short allow", ok(func(c *Config) { c.Allow = []string{""} }), "term is too short"},
		{"long term", ok(func(c *Config) { c.Terms = []string{long} }), "term is too long"},
		{"long allow", ok(func(c *Config) { c.Allow = []string{long} }), "term is too long"},
		{"max length ok", ok(func(c *Config) { c.Terms = []string{long[:256]} }), ""},
		{"too many terms", ok(func(c *Config) { c.Terms = many }), "too many entries"},
		{"too many allow", ok(func(c *Config) { c.Allow = many }), "too many entries"},
		{"1000 ok", ok(func(c *Config) { c.Terms = many[:1000] }), ""},
		{"too many rules", ok(func(c *Config) { c.Rules = make([]Rule, 101) }), "too many rules"},
		{"good rule", rule(good), ""},
		{"empty name", rule(rr(func(r *Rule) { r.Name = "" })), "rule 1: the name must be 1 to 64 characters"},
		{"long name", rule(rr(func(r *Rule) { r.Name = strings.Repeat("n", 65) })), "rule 1: the name must be 1 to 64 characters"},
		{"bad kind", rule(rr(func(r *Rule) { r.Kind = "X" })), "rule 1: unknown kind"},
		{"bad match", rule(rr(func(r *Rule) { r.Match = "glob" })), "rule 1: unknown match type"},
		{"short prefix", rule(rr(func(r *Rule) { r.Match = "prefix"; r.Pattern = "a" })), "rule 1: the pattern must be 2 to 512 characters"},
		{"long pattern", rule(rr(func(r *Rule) { r.Pattern = strings.Repeat("a", 513) })), "rule 1: the pattern must be 2 to 512 characters"},
		{"bad regex", rule(rr(func(r *Rule) { r.Pattern = "a(" })), "rule 1: invalid regular expression"},
		{"empty-matching regex", rule(rr(func(r *Rule) { r.Pattern = "a*" })), "rule 1: pattern matches empty text"},
		{"empty-matching regex 2", rule(rr(func(r *Rule) { r.Pattern = "(x|)" })), "rule 1: pattern matches empty text"},
		{"second rule numbered 2", ok(func(c *Config) { c.Rules = []Rule{good, rr(func(r *Rule) { r.Kind = "" })} }), "rule 2: unknown kind"},
	}
	for _, tc := range cases {
		err := tc.c.Validate()
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.want != "" && (err == nil || err.Error() != tc.want):
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

// An error never repeats what the user typed.
func TestErrorsHoldNoUserText(t *testing.T) {
	secret := "SuperSecretCustomer("
	c := Default()
	c.Rules = []Rule{{Name: "Secret" + secret, Kind: "SECRET", Match: "regex", Pattern: secret}}
	err := c.Validate()
	if err == nil || strings.Contains(err.Error(), "Secret") {
		t.Fatalf("%v", err)
	}
}

func TestStoreMissingFileGivesDefault(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "policy.bin"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.Get(), Default()) {
		t.Fatalf("%+v", s.Get())
	}
}

func sample() Config {
	c := Default()
	c.Kinds["EMAIL"] = Suggest
	c.Heuristic = false
	c.Terms = []string{"Falcon", "张三丰"}
	c.TermsIgnoreCase = true
	c.Allow = []string{"example.com"}
	c.Rules = []Rule{{Name: "k", Kind: "API_KEY", Match: "prefix", Pattern: "acme_"}}
	return c
}

func TestStoreRoundTripAndNoPlaintext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.bin")
	s, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	want := sample()
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"Falcon", "张三丰", "example.com", "acme_", "terms", "EMAIL"} {
		if bytes.Contains(raw, []byte(leak)) {
			t.Fatalf("the file holds %q in the clear", leak)
		}
	}
	if !bytes.HasPrefix(raw, []byte("RMP1")) {
		t.Fatal("bad magic")
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	re, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	if got := re.Get(); !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip:\n%+v\n%+v", got, want)
	}
	// Get returns a copy
	g := re.Get()
	g.Terms[0] = "changed"
	if re.Get().Terms[0] != "Falcon" {
		t.Fatal("Get shares memory with the store")
	}
}

func TestStoreSaveRefusesInvalidAndChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.bin")
	s, _ := Open(path, testKey)
	if err := s.Save(sample()); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	bad := sample()
	bad.Kinds["PASSWORD"] = Off
	if err := s.Save(bad); err == nil {
		t.Fatal("an invalid policy was saved")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) || !reflect.DeepEqual(s.Get(), sample()) {
		t.Fatal("a refused save changed the file or the policy")
	}
}

func TestStoreFailedWriteKeepsPolicy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "policy.bin")
	s, _ := Open(path, testKey)
	// a file where the directory should be: the write fails
	if err := os.WriteFile(filepath.Join(dir, "sub"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(sample()); err == nil {
		t.Fatal("expected a write error")
	}
	if !reflect.DeepEqual(s.Get(), Default()) {
		t.Fatal("memory changed although the write failed")
	}
}

func TestStoreAtomicWriteLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(filepath.Join(dir, "policy.bin"), testKey)
	for i := 0; i < 3; i++ {
		if err := s.Save(sample()); err != nil {
			t.Fatal(err)
		}
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != "policy.bin" {
		t.Fatalf("directory: %v", ents)
	}
}

func TestCorruptFileFailsClosedAndIsLeftAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.bin")
	s, _ := Open(path, testKey)
	if err := s.Save(sample()); err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(path)
	damaged := append([]byte{}, good...)
	damaged[len(damaged)-3] ^= 0xff
	for name, data := range map[string][]byte{
		"flipped bit": damaged,
		"truncated":   good[:10],
		"not ours":    []byte("hello world, this is not a policy file at all"),
		"empty":       {},
	} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path, testKey); err != ErrUnreadable {
			t.Fatalf("%s: got %v", name, err)
		}
		after, _ := os.ReadFile(path)
		if !bytes.Equal(after, data) {
			t.Fatalf("%s: the file was changed", name)
		}
	}
}

func TestWrongKeyFailsAndLeavesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.bin")
	s, _ := Open(path, testKey)
	_ = s.Save(sample())
	before, _ := os.ReadFile(path)
	if _, err := Open(path, vault.StaticKey(bytes.Repeat([]byte{8}, 32))); err != ErrUnreadable {
		t.Fatalf("got %v", err)
	}
	if _, err := Open(path, vault.StaticKey([]byte("short"))); err != ErrBadKey {
		t.Fatalf("got %v", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("file changed")
	}
}

// The policy does not use the vault's key as it is.
func TestPolicyKeyIsNotTheVaultKey(t *testing.T) {
	dir := t.TempDir()
	v, err := vault.Open(filepath.Join(dir, "vault.bin"), testKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Commit([]vault.New{{Placeholder: "RMASK_SECRET_1a2b3c4d", Value: "x-value-1234"}}, nil); err != nil {
		t.Fatal(err)
	}
	s, _ := Open(filepath.Join(dir, "policy.bin"), testKey)
	if err := s.Save(sample()); err != nil {
		t.Fatal(err)
	}
	vraw, _ := os.ReadFile(filepath.Join(dir, "vault.bin"))
	praw, _ := os.ReadFile(filepath.Join(dir, "policy.bin"))
	// swap the ciphertexts' bodies under the other's magic: neither opens
	if err := os.WriteFile(filepath.Join(dir, "swap.bin"), append([]byte("RMP1"), vraw[4:]...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(dir, "swap.bin"), testKey); err != ErrUnreadable {
		t.Fatalf("a vault body opened as a policy: %v", err)
	}
	_ = praw
}

func TestMoveAside(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.bin")
	if err := os.WriteFile(path, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	to, err := MoveAside(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("still there")
	}
	if b, _ := os.ReadFile(to); string(b) != "junk" {
		t.Fatal("not kept")
	}
	s, err := Open(path, testKey)
	if err != nil || !reflect.DeepEqual(s.Get(), Default()) {
		t.Fatalf("%v", err)
	}
}

// A file written with fewer fields still opens with defaults for the rest.
func TestStoreFillsMissingFieldsWithDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.bin")
	s, _ := Open(path, testKey)
	// hand-encrypt a minimal envelope
	plain := []byte(`{"version":1,"config":{"terms":["Falcon"]}}`)
	nonce := bytes.Repeat([]byte{1}, s.aead.NonceSize())
	out := append([]byte(magic), nonce...)
	out = s.aead.Seal(out, nonce, plain, []byte(aadText))
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	re, err := Open(path, testKey)
	if err != nil {
		t.Fatal(err)
	}
	g := re.Get()
	if !g.Heuristic || !g.TermsWholeWord || len(g.Kinds) != 9 || !reflect.DeepEqual(g.Terms, []string{"Falcon"}) {
		t.Fatalf("%+v", g)
	}
}

func TestMoveAsideDoesNotOverwriteEarlierCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.bin")
	if err := os.WriteFile(path, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Occupy the name a same-second call would pick, so the collision is certain.
	taken := fmt.Sprintf("%s.unreadable-%s", path, time.Now().Format("20060102-150405"))
	if err := os.WriteFile(taken, []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	to1, err := MoveAside(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	to2, err := MoveAside(path)
	if err != nil {
		t.Fatal(err)
	}
	if to1 == to2 || to1 == taken || to2 == taken {
		t.Fatalf("names collide: %q %q %q", taken, to1, to2)
	}
	for p, want := range map[string]string{taken: "earlier", to1: "first", to2: "second"} {
		if b, err := os.ReadFile(p); err != nil || string(b) != want {
			t.Fatalf("%s = %q, %v; want %q", p, b, err, want)
		}
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("original path still present: %v", err)
	}
}
