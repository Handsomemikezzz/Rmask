package filter

import (
	"encoding/json"
	"strings"
	"testing"

	"rmask/core/engine"
	"rmask/llm/keys"
	"rmask/llm/protocol"
)

// Fixtures shared with the gateway's sent-memo tests (proxy/sent_test.go).
const (
	sentValue = "Tulip-Garden-77"
	sentPlain = "please deploy with " + sentValue + " tonight"
	sentAgain = "again " + sentValue + " now"
)

func quote(value string) string {
	b, _ := json.Marshal(value)
	return string(b)
}

func adapterFor(name string) protocol.Adapter {
	for _, a := range protocol.Adapters() {
		if a.Name() == name {
			return a
		}
	}
	return nil
}

// sentBody builds an OpenAI Chat request whose user messages are texts.
func sentBody(name string, escape func(string) string, texts ...string) string {
	if escape == nil {
		escape = quote
	}
	var parts []string
	for _, text := range texts {
		parts = append(parts, `{"role":"user","content":`+escape(text)+`}`)
	}
	if name != protocol.Chat {
		panic("sentBody: only " + protocol.Chat)
	}
	return `{"model":"gpt-4o","messages":[` + strings.Join(parts, ",") + `]}`
}

// The residual checks are waived only for replayed nodes: a value left as
// written in new text is still refused.
func TestSentMemoVerifyStillCatchesNewText(t *testing.T) {
	a := adapterFor(protocol.Chat)
	r, err := a.DecodeRequest([]byte(sentBody(protocol.Chat, nil, sentPlain, sentAgain)))
	if err != nil {
		t.Fatal(err)
	}
	o := newOverlay()
	placeholder := engine.Format("PASSWORD", "12ab34cd")
	o.insert("12ab34cd", placeholder, sentValue)
	p := &requestPlan{values: map[string]candidate{sentValue: {kind: "PASSWORD"}}, seeds: map[string]candidate{},
		forced: map[string]bool{}}
	var at []int
	original := make([]string, len(r.Nodes))
	for i, n := range r.Nodes {
		original[i] = n.Value
		if n.Writable && n.KeyName == "content" {
			at = append(at, i)
		}
	}
	if len(at) != 2 {
		t.Fatal("fixture has two message texts")
	}
	memo := &sentState{key: keys.Key{7}, found: make([]*sentRecord, len(r.Nodes)), replayed: make([]bool, len(r.Nodes))}
	memo.found[at[0]] = &sentRecord{digest: keys.SentOutputDigest(keys.Key{7}, sentPlain)}
	memo.replayed[at[0]] = true
	check := func(second string, m *sentState) error {
		r.Nodes[at[0]].Value, r.Nodes[at[1]].Value = sentPlain, second
		body, err := a.EncodeRequest(r)
		if err != nil {
			t.Fatal(err)
		}
		return verify(a, r, p, o, original, body, m)
	}
	if err := check(strings.Replace(sentAgain, sentValue, placeholder, 1), memo); err != nil {
		t.Fatalf("a replayed node with the value as sent was refused: %v", err)
	}
	if err := check(sentAgain, memo); err != engine.ErrUnsafe {
		t.Fatal("a value left as written in new text passed verification")
	}
	if err := check(strings.Replace(sentAgain, sentValue, placeholder, 1), nil); err != engine.ErrUnsafe {
		t.Fatal("without a replay the value as written in history passed verification")
	}
	tampered := *memo
	tampered.found = make([]*sentRecord, len(r.Nodes))
	tampered.found[at[0]] = &sentRecord{digest: keys.SentOutputDigest(keys.Key{7}, "something else")}
	if err := check(strings.Replace(sentAgain, sentValue, placeholder, 1), &tampered); err != engine.ErrUnsafe {
		t.Fatal("a replayed node that differs from its record passed verification")
	}
}
