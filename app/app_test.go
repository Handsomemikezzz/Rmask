package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"rmask/core/engine"
	"rmask/core/vault"
)

func testApp(t *testing.T) *App {
	t.Helper()
	v, err := vault.Open(filepath.Join(t.TempDir(), "vault.bin"), vault.StaticKey(bytes.Repeat([]byte{1}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.vault = v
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
