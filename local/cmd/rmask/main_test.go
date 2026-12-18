package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestEnvPrintsBaseURLs(t *testing.T) {
	var out, errs bytes.Buffer
	if code := run([]string{"env", "--listen", "127.0.0.1:9999"}, &out, &errs); code != 0 {
		t.Fatalf("exit %d", code)
	}
	want := "export ANTHROPIC_BASE_URL=http://127.0.0.1:9999\nexport OPENAI_BASE_URL=http://127.0.0.1:9999/v1\n"
	if out.String() != want {
		t.Fatalf("got %q", out.String())
	}
	out.Reset()
	if code := run([]string{"env"}, &out, &errs); code != 0 || !strings.Contains(out.String(), "http://127.0.0.1:8787/v1") {
		t.Fatal("default listen address not printed")
	}
}

func TestServeRefusesBeforeTouchingData(t *testing.T) {
	dir := t.TempDir()
	var out, errs bytes.Buffer
	if code := run([]string{"serve", "--data-dir", dir, "--listen", "0.0.0.0:0"}, &out, &errs); code != 1 ||
		!strings.Contains(errs.String(), "not a loopback address") {
		t.Fatalf("non-loopback listen not refused: %d %s", code, errs.String())
	}
	if code := run([]string{"bogus"}, &out, &errs); code != 2 {
		t.Fatal("unknown command accepted")
	}
	if code := run([]string{"serve", "--data-dir", dir, "extra"}, &out, &errs); code != 2 {
		t.Fatal("stray argument accepted")
	}
}
