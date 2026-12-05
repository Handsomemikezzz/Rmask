package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestIssuedIDEncodingAndValidation(t *testing.T) {
	raw := []byte{0x00, 0x44, 0x32, 0x14, 0xc7, 0xff}
	if got := EncodeID(raw); got != "01234567" || CheckID(got) != nil {
		t.Fatalf("unexpected Crockford encoding %q", got)
	}
	if EncodeID(raw[:4]) != "" || EncodeID(raw[1:]) == EncodeID(raw) {
		t.Fatal("invalid source length or ignored significant bytes")
	}
	for _, id := range []string{"0abc", "aabbccdd", "01abcdeu", "01abcdeI", "01abcde_", "01abcde00"} {
		if CheckID(id) == nil {
			t.Fatalf("accepted invalid ID %q", id)
		}
	}
}

func TestAssignIDChecksEveryCandidate(t *testing.T) {
	text := "password=Fixt7ure1\ntoken=Fixt8ure2\nnotes: 56AB78CD"
	m := newMem()
	m.put("RMASK_SECRET_90ab12cd", "previous synthetic value")
	var kinds, values []string
	var attempts []int
	assign := func(kind, value string, attempt int) (string, error) {
		kinds, values, attempts = append(kinds, kind), append(values, value), append(attempts, attempt)
		if value == "Fixt7ure1" {
			return []string{"short", "aabbccdd", "12abcdeu", "56ab78cd", "90ab12cd", "12ab34cd"}[attempt], nil
		}
		return []string{"12ab34cd", "34ab56cd"}[attempt], nil
	}
	got := mustAnalyze(t, text, Options{AssignID: assign}, m)
	want := "password=RMASK_PASSWORD_12ab34cd\ntoken=RMASK_TOKEN_34ab56cd\nnotes: 56AB78CD"
	if got.Output != want || !slices.Equal(attempts, []int{0, 1, 2, 3, 4, 5, 0, 1}) ||
		kinds[0] != "PASSWORD" || kinds[len(kinds)-1] != "TOKEN" || values[0] != "Fixt7ure1" {
		t.Fatalf("unexpected assignment result: %q, kinds=%v, attempts=%v", got.Output, kinds, attempts)
	}
}

func TestAssignIDAbortsWithoutExposingCallbackErrors(t *testing.T) {
	for _, fail := range []bool{true, false} {
		calls := 0
		a, err := Analyze("password=Fixt7ure1", Options{AssignID: func(_, value string, attempt int) (string, error) {
			if attempt != calls {
				t.Fatalf("attempt progression: got %d after %d calls", attempt, calls)
			}
			calls++
			if fail {
				return "", errors.New(value)
			}
			return "aabbccdd", nil
		}}, newMem())
		wantCalls := 64
		if fail {
			wantCalls = 1
		}
		if a != nil || err == nil || strings.Contains(err.Error(), "Fixt7ure1") || calls != wantCalls {
			t.Fatalf("got result=%v err=%v calls=%d, want no result and %d calls", a, err, calls, wantCalls)
		}
	}
}

func TestNilAssignIDStillIssuesRandomForm(t *testing.T) {
	a := mustAnalyze(t, "password=Fixt7ure1", Options{}, newMem())
	tokens := FindPlaceholders(a.Output)
	if len(tokens) != 1 || CheckID(tokens[0].ID) != nil {
		t.Fatalf("expected one issued token: %+v", tokens)
	}
}
