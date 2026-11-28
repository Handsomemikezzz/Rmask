package engine

import (
	"strings"
	"testing"
)

func TestRestoreKeepsAgentEdits(t *testing.T) {
	m := newMem()
	in := "db:\n  user: app\n  password: Sup3rS3cret!\napi_key: " + tOpenAI + "\n"
	a := mustAnalyze(t, in, Options{}, m)
	m.commit(a)
	var pw, key string
	for _, it := range a.Selected() {
		if it.Value == "Sup3rS3cret!" {
			pw = it.Placeholder
		} else {
			key = it.Placeholder
		}
	}
	// the agent turned the YAML into JSON, renamed fields, added one, and
	// mentioned a placeholder in a comment
	agent := "{\n  \"database\": {\"username\": \"app\", \"pass\": \"" + pw + "\", \"pool\": 10},\n  \"openai\": {\"key\": \"" + key + "\"}\n}\n// " + pw + " is read from the vault\n"
	r := Restore(agent, m)
	want := "{\n  \"database\": {\"username\": \"app\", \"pass\": \"Sup3rS3cret!\", \"pool\": 10},\n  \"openai\": {\"key\": \"" + tOpenAI + "\"}\n}\n// Sup3rS3cret! is read from the vault\n"
	if r.Output != want {
		t.Fatalf("got:\n%s\nwant:\n%s", r.Output, want)
	}
	if len(r.Restored) != 2 || len(r.Problems) != 0 {
		t.Fatalf("restored %+v problems %+v", r.Restored, r.Problems)
	}
	total := 0
	for _, x := range r.Restored {
		total += x.Count
	}
	if total != 3 {
		t.Fatalf("want 3 replacements, got %d", total)
	}
}

func TestRestoreCaseChangedAndGlued(t *testing.T) {
	m := newMem()
	m.put("RMASK_PASSWORD_7k2m9qxa", "pw-1")
	r := Restore("a rmask_password_7K2M9QXA b ${RMASK_PASSWORD_7k2m9qxa} x=RMASK_PASSWORD_7k2m9qxa_old", m)
	if r.Output != "a pw-1 b ${pw-1} x=pw-1_old" {
		t.Fatalf("got %q", r.Output)
	}
}

func TestRestoreReportsWithoutGuessing(t *testing.T) {
	m := newMem()
	m.put("RMASK_PASSWORD_7k2m9qxa", "pw-1")
	text := "a=RMASK_TOKEN_7k2m9qxa b=RMASK_API_KEY_zzzzzzzz c=RMASK_PASSWORD_7k2m d=RMASK_PASSWORD_7k2m9qxa"
	r := Restore(text, m)
	if r.Output != "a=RMASK_TOKEN_7k2m9qxa b=RMASK_API_KEY_zzzzzzzz c=RMASK_PASSWORD_7k2m d=pw-1" {
		t.Fatalf("got %q", r.Output)
	}
	reasons := map[string]string{}
	for _, p := range r.Problems {
		reasons[p.Text] = p.Reason
	}
	if reasons["RMASK_TOKEN_7k2m9qxa"] != KindChanged || reasons["RMASK_API_KEY_zzzzzzzz"] != NotFound || reasons["RMASK_PASSWORD_7k2m"] != Damaged {
		t.Fatalf("problems %+v", r.Problems)
	}
}

func TestRestoreNothingToDo(t *testing.T) {
	r := Restore("plain text, no placeholders", newMem())
	if r.Output != "plain text, no placeholders" || len(r.Restored) != 0 || len(r.Problems) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestRestoreSegmentsCoverText(t *testing.T) {
	m := newMem()
	m.put("RMASK_SECRET_abcdefgh", "S")
	r := Restore("x RMASK_SECRET_abcdefgh y RMASK_SECRET_zzzzzzz9 z", m)
	var b strings.Builder
	for _, s := range r.Segments {
		b.WriteString(s.Text)
	}
	if b.String() != r.Output {
		t.Fatalf("segments %q != output %q", b.String(), r.Output)
	}
}

func TestMaskSegmentsCoverText(t *testing.T) {
	text := "password=Sup3rS3cret! and token=abc123def456ghi"
	a := mustAnalyze(t, text, Options{}, newMem())
	var in, out strings.Builder
	for _, s := range a.Input {
		in.WriteString(s.Text)
	}
	for _, s := range a.Masked {
		out.WriteString(s.Text)
	}
	if in.String() != text || out.String() != a.Output {
		t.Fatalf("segments do not cover the texts")
	}
}

func TestRestoreGluedPlaceholders(t *testing.T) {
	m := newMem()
	m.put("RMASK_SECRET_abcd3fgh", "A")
	m.put("RMASK_SECRET_zz9zzzzz", "B")
	if got := Restore("xRMASK_SECRET_abcd3fghRMASK_SECRET_zz9zzzzzy", m).Output; got != "xABy" {
		t.Fatalf("got %q", got)
	}
}

func TestNewIDHasDigit(t *testing.T) {
	for i := 0; i < 2000; i++ {
		id, err := NewID()
		if err != nil || len(id) != IDLength || !strings.ContainsAny(id, "0123456789") {
			t.Fatalf("bad id %q %v", id, err)
		}
	}
}

func TestRestoreReviewFlag(t *testing.T) {
	m := newMem()
	m.put("RMASK_PASSWORD_abcdefgh", `p"q w`)
	r := Restore("RMASK_PASSWORD_abcdefgh", m)
	if !r.Restored[0].Review {
		t.Fatal("a value with quotes or spaces should be flagged for review")
	}
}
