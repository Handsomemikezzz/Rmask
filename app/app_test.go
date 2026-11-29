package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"rmask/core/engine"
	"rmask/core/policy"
	"rmask/core/vault"
)

func testApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	key := vault.StaticKey(bytes.Repeat([]byte{1}, 32))
	v, err := vault.Open(filepath.Join(dir, "vault.bin"), key)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.dataDir = dir
	a.vault, a.keys = v, key
	a.openPolicy()
	if a.policy == nil {
		t.Fatal("the test app has no policy")
	}
	return a
}

// A preview's placeholders are kept for the next preview and the copy; they
// must stay resolvable for the round-trip check before they are saved.
func TestPreviewThenCommitKeepsPlaceholders(t *testing.T) {
	a := testApp(t)
	text := "DB_PASSWORD=Sup3rS3cret!\nAPI_KEY=sk-proj-Qm7vT2xLk9RbW4nZpE6sJc8YhD3fGa5uKiN1oVr0"
	first, err := a.analyze(text, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.analyze(text+"\nmore", nil, nil)
	if err != nil {
		t.Fatalf("second preview: %v", err)
	}
	if !strings.HasPrefix(second.Output, first.Output) {
		t.Fatalf("placeholders changed between previews:\n%s\n%s", first.Output, second.Output)
	}
	for _, it := range second.Selected() {
		if !it.New {
			t.Fatalf("an uncommitted placeholder is reported as in the vault: %+v", it)
		}
	}
	// commit as CopyMasked does (without the clipboard)
	var add []vault.New
	for _, it := range second.Selected() {
		add = append(add, vault.New{Placeholder: it.Placeholder, Value: it.Value, Kind: it.Kind})
	}
	if _, err := a.vault.Commit(add, nil); err != nil {
		t.Fatal(err)
	}
	third, err := a.analyze(text, nil, nil)
	if err != nil || third.Output != first.Output {
		t.Fatalf("after commit: %v\n%s", err, third.Output)
	}
	if r := engine.Restore(third.Output, a.vault); r.Output != text {
		t.Fatalf("restore: %q", r.Output)
	}
}

// The language choice is saved with the other settings and survives a
// restart; an unknown language is refused and a bad file falls back to "".
func TestLanguageSetting(t *testing.T) {
	a := NewApp()
	a.dataDir = t.TempDir()
	if _, err := a.SetLanguage("fr"); err == nil {
		t.Fatal("an unknown language was accepted")
	}
	if use, err := a.SetLanguage("zh"); err != nil || use != langZH {
		t.Fatalf("SetLanguage(zh) = %q, %v", use, err)
	}
	if _, err := a.SetSettings(Settings{ClipboardClearSeconds: 30}); err != nil {
		t.Fatal(err)
	}
	b := NewApp()
	b.dataDir = a.dataDir
	b.loadSettings()
	if b.settings.Language != langZH || b.settings.ClipboardClearSeconds != 30 {
		t.Fatalf("after reload: %+v", b.settings)
	}
	if b.uiLanguage() != langZH || b.Status().Language != langZH {
		t.Fatal("the saved language is not the one in use")
	}
	if use, _ := b.SetLanguage(""); use != systemLanguage() {
		t.Fatalf("following the system gave %q", use)
	}
	for _, l := range []string{langEN, langZH} {
		if m := b.buildMenu(l); len(m.Items) != 5 {
			t.Fatalf("%s menu has %d top-level items", l, len(m.Items))
		}
	}
}

// Preview is a read-only analysis: no pending placeholder, no vault write, and
// the same placeholders a later analysis keeps.
func TestPreviewHasNoSideEffects(t *testing.T) {
	a := testApp(t)
	text := "DB_PASSWORD=Sup3rS3cret!\nsee Falcon"
	cfg := policy.Default()
	cfg.Terms = []string{"Falcon"}
	if _, err := a.SetPolicy(cfg); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(a.vaultPath())
	res, err := a.Preview(text)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Output, "Sup3rS3cret!") || strings.Contains(res.Output, "Falcon") {
		t.Fatalf("preview left values in the output: %q", res.Output)
	}
	if len(a.pending) != 0 {
		t.Fatalf("preview remembered %d placeholders", len(a.pending))
	}
	after, _ := os.ReadFile(a.vaultPath())
	if a.vault.Len() != 0 || !bytes.Equal(before, after) {
		t.Fatal("preview wrote to the vault")
	}
	// an analysis does remember them, and a preview then shows the same ones
	first, err := a.analyze(text, nil, nil)
	if err != nil || len(a.pending) == 0 {
		t.Fatalf("analyze: %v, pending %d", err, len(a.pending))
	}
	again, err := a.Preview(text)
	if err != nil || again.Output != first.Output {
		t.Fatalf("preview differs from analyze: %v\n%s\n%s", err, again.Output, first.Output)
	}
}

func TestPolicyAppliesToAnalyze(t *testing.T) {
	a := testApp(t)
	text := "mail alice.wong@example.com about Falcon"
	if r, _ := a.Analyze(text, nil, nil); !strings.Contains(r.Output, "RMASK_EMAIL_") || !strings.Contains(r.Output, "Falcon") {
		t.Fatalf("defaults: %q", r.Output)
	}
	cfg := policy.Default()
	cfg.Kinds["EMAIL"] = policy.Off
	cfg.Terms = []string{" Falcon ", "Falcon", ""}
	got, err := a.SetPolicy(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Terms) != 1 || got.Terms[0] != "Falcon" {
		t.Fatalf("SetPolicy did not normalize: %+v", got.Terms)
	}
	r, err := a.Analyze(text, nil, nil)
	if err != nil || !strings.Contains(r.Output, "alice.wong@example.com") || strings.Contains(r.Output, "Falcon") {
		t.Fatalf("policy not applied: %v %q", err, r.Output)
	}
	if g, err := a.GetPolicy(); err != nil || g.Kinds["EMAIL"] != policy.Off {
		t.Fatalf("GetPolicy: %v %+v", err, g)
	}
}

func TestSetPolicyRefusesInvalidAndChangesNothing(t *testing.T) {
	a := testApp(t)
	bad := policy.Default()
	bad.Kinds["PASSWORD"] = policy.Off
	if _, err := a.SetPolicy(bad); err == nil || err.Error() != "credential kinds cannot be turned off" {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(a.policyPath()); !os.IsNotExist(err) {
		t.Fatal("an invalid policy reached the disk")
	}
	if g, _ := a.GetPolicy(); g.Kinds["PASSWORD"] != policy.Mask {
		t.Fatal("an invalid policy reached memory")
	}
}

// An unreadable policy file stops masking, is not overwritten, and is moved
// aside only by ResetPolicy.
func TestUnreadablePolicyFailsClosed(t *testing.T) {
	a := testApp(t)
	if err := os.WriteFile(a.policyPath(), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.openPolicy()
	a.mu.Unlock()
	if st := a.Status(); st.PolicyError != "detection rules could not be read" || !st.Ready {
		t.Fatalf("status: %+v", st)
	}
	const want = "detection rules could not be read"
	text := "DB_PASSWORD=Sup3rS3cret!"
	if _, err := a.Analyze(text, nil, nil); err == nil || err.Error() != want {
		t.Fatalf("Analyze: %v", err)
	}
	if _, err := a.CopyMasked(text, nil, nil); err == nil || err.Error() != want {
		t.Fatalf("CopyMasked: %v", err)
	}
	if _, err := a.Preview(text); err == nil || err.Error() != want {
		t.Fatalf("Preview: %v", err)
	}
	if _, err := a.GetPolicy(); err == nil {
		t.Fatal("GetPolicy worked on an unreadable file")
	}
	if _, err := a.SetPolicy(policy.Default()); err == nil {
		t.Fatal("SetPolicy overwrote an unreadable file")
	}
	if b, _ := os.ReadFile(a.policyPath()); string(b) != "damaged" {
		t.Fatal("the unreadable file was changed")
	}
	cfg, err := a.ResetPolicy()
	if err != nil || len(cfg.Terms) != 0 || a.Status().PolicyError != "" {
		t.Fatalf("ResetPolicy: %v %+v", err, a.Status())
	}
	if _, err := a.Analyze(text, nil, nil); err != nil {
		t.Fatalf("after reset: %v", err)
	}
	ents, _ := filepath.Glob(a.policyPath() + ".unreadable-*")
	if len(ents) != 1 {
		t.Fatalf("the old file was not kept: %v", ents)
	}
	if b, _ := os.ReadFile(ents[0]); string(b) != "damaged" {
		t.Fatal("the kept file differs")
	}
}

// Detection rules are not in settings.json.
func TestSettingsFileHoldsNoRules(t *testing.T) {
	a := testApp(t)
	cfg := policy.Default()
	cfg.Terms = []string{"CustomerSecretName"}
	if _, err := a.SetPolicy(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetSettings(Settings{ClipboardClearSeconds: 30}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"settings.json", "policy.bin"} {
		b, err := os.ReadFile(filepath.Join(a.dataDir, name))
		if err != nil || bytes.Contains(b, []byte("CustomerSecretName")) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// Only the set-aside vault and rules files are listed and deleted; the live
// files, other files and directories (even with a matching name) are not.
func TestUnreadableFilesListAndDelete(t *testing.T) {
	a := testApp(t)
	put := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(a.dataDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("vault.bin", "live vault")
	put("policy.bin", "live rules")
	put("vault.bin.unreadable-x", "1234")
	put("policy.bin.unreadable-y", "123456")
	put("vault.bin.unreadable-z-2", "12")
	put("other.txt", "keep")
	if err := os.Mkdir(filepath.Join(a.dataDir, "vault.bin.unreadable-dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(a.dataDir, "other.txt"), filepath.Join(a.dataDir, "vault.bin.unreadable-link")); err != nil {
		t.Fatal(err)
	}

	got, err := a.ListUnreadable()
	if err != nil {
		t.Fatal(err)
	}
	size := map[string]int64{}
	for _, f := range got {
		size[f.Name] = f.Size
	}
	want := map[string]int64{"vault.bin.unreadable-x": 4, "policy.bin.unreadable-y": 6, "vault.bin.unreadable-z-2": 2}
	if len(got) != 3 || len(size) != 3 {
		t.Fatalf("listed %+v", got)
	}
	for n, s := range want {
		if size[n] != s {
			t.Fatalf("%s: size %d, want %d (%+v)", n, size[n], s, got)
		}
	}

	n, err := a.DeleteUnreadable()
	if err != nil || n != 3 {
		t.Fatalf("DeleteUnreadable() = %d, %v", n, err)
	}
	for _, name := range []string{"vault.bin", "policy.bin", "other.txt", "vault.bin.unreadable-dir", "vault.bin.unreadable-link"} {
		if _, err := os.Lstat(filepath.Join(a.dataDir, name)); err != nil {
			t.Fatalf("%s is gone: %v", name, err)
		}
	}
	for name := range want {
		if _, err := os.Lstat(filepath.Join(a.dataDir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s is still there", name)
		}
	}
	if got, _ := a.ListUnreadable(); len(got) != 0 {
		t.Fatalf("still listed: %+v", got)
	}
	if n, err := a.DeleteUnreadable(); err != nil || n != 0 {
		t.Fatalf("second delete = %d, %v", n, err)
	}
}
