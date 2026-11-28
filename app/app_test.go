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
