package protocol

import (
	"encoding/json"
	"errors"
	"testing"
)

const placeholder = "RMASK_SECRET_12ab34cd"
const sample = "demo\"\\\n雪42"

func getAdapter(t *testing.T, name string) Adapter {
	t.Helper()
	for _, a := range Adapters() {
		if a.Name() == name {
			return a
		}
	}
	t.Fatal("adapter missing")
	return nil
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestRequestLogicalValues(t *testing.T) {
	inner := `{"password":"demo\u0022\\\n\u96ea42","password":"demo\"\\\n雪42","number":4111111111111111,"x":null}`
	cases := map[string]string{
		Anthropic: `{"model":"claude-sonnet-4-6","system":` + quote(sample) + `,"metadata":{"user_id":"test@example.test"},"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"f","input":` + inner + `},{"type":"thinking","thinking":"hold","signature":"opaque\\u0022"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"eA=="}}]}],"tools":[{"name":"f","description":"annotation","input_schema":{"properties":{"name":{"description":"annotation","type":"string","examples":["annotation"],"default":{"item":"annotation"}}},"required":["name"]}}]}`,
		Chat:      `{"model":"gpt-4o","user":"test@example.test","messages":[{"role":"assistant","content":` + quote(sample) + `,"tool_calls":[{"id":"t1","type":"function","function":{"name":"f","arguments":` + quote(inner) + `}}]},{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,eA=="}}]}],"tools":[{"type":"function","function":{"name":"f","description":"annotation","parameters":{"properties":{"name":{"description":"annotation","type":"string","enum":["annotation"],"const":"annotation"}},"required":["name"]}}}]}`,
		Responses: `{"model":"gpt-4o","prompt_cache_key":"test@example.test","previous_response_id":"resp_1","instructions":` + quote(sample) + `,"input":[{"type":"function_call","call_id":"t1","name":"f","arguments":` + quote(inner) + `},{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,eA=="}]}],"tools":[{"type":"function","name":"f","description":"annotation","parameters":{"title":"annotation","examples":[{"x":"annotation"}],"default":"annotation","required":["name"]}}]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			a := getAdapter(t, name)
			r, err := a.DecodeRequest([]byte(raw))
			if err != nil || len(r.Unknown) != 0 || len(r.Media) != 1 || r.Media[0].MIME != "image/png" ||
				r.Session.Key() != "test@example.test" {
				t.Fatalf("request decode failed: %v", err)
			}
			identity, err := a.EncodeRequest(r)
			if err != nil || string(identity) != raw {
				t.Fatal("unchanged source did not round trip verbatim")
			}
			var replacement, annotations, protected int
			for i := range r.Nodes {
				n := &r.Nodes[i]
				switch {
				case n.Value == sample:
					if !n.Writable || n.RawSpan.End <= n.RawSpan.Start {
						t.Fatal("logical string is missing its write span")
					}
					replacement++
					n.Value = placeholder
				case n.Value == "annotation":
					if !n.ScanOnly {
						t.Fatal("schema annotation is not scan-only")
					}
					annotations++
					n.Value = placeholder
				case n.Value == "4111111111111111" || n.JSONType == "key" && n.Value == "password":
					if n.Writable {
						t.Fatal("number or object key is writable")
					}
					protected++
				}
			}
			if replacement != 3 || annotations != 4 || protected != 3 {
				t.Fatalf("logical counts were %d, %d, %d", replacement, annotations, protected)
			}
			r.SetPseudonym("anonymous")
			out, err := a.EncodeRequest(r)
			if err != nil {
				t.Fatal(err)
			}
			again, err := a.DecodeRequest(out)
			if err != nil || len(again.Unknown) != 0 || again.Session.Key() != "anonymous" {
				t.Fatal("encoded request is invalid or still contains the session signal")
			}
			hits := 0
			for _, n := range again.Nodes {
				if n.Value == placeholder {
					hits++
				}
			}
			if hits != 7 || name == Responses && len(again.Refs) != 1 {
				t.Fatal("source writeback lost a duplicate or a continuation")
			}
		})
	}
}

func TestRequestRejectsUnknownAndInvalidUnicode(t *testing.T) {
	for _, a := range Adapters() {
		for _, raw := range []string{`{"model":"\ud800"}`, `{"\udfff":1}`, `{"model":"` + string([]byte{255}) + `"}`} {
			if _, err := a.DecodeRequest([]byte(raw)); !errors.Is(err, ErrJSON) {
				t.Fatal("request with invalid Unicode was accepted")
			}
		}
		r, err := a.DecodeRequest([]byte(`{"unexpected":"value"}`))
		if err != nil || len(r.Unknown) != 1 {
			t.Fatal("unknown field was not classified")
		}
		r, err = a.DecodeRequest([]byte(`{"model":"\ud83d\ude00"}`))
		if err != nil || r.Model != "😀" {
			t.Fatal("valid surrogate pair was rejected")
		}
	}
	cases := []struct{ name, body string }{
		{Anthropic, `{"metadata":{"extra":"x"}}`},
		{Anthropic, `{"messages":[{"content":[{"type":"unknown"}]}]}`},
		{Chat, `{"metadata":{"bad key":"x"}}`},
		{Responses, `{"conversation":"conv"}`},
		{Responses, `{"background":true}`},
		{Responses, `{"prompt":null}`},
		{Responses, `{"input":[{"type":"item_reference","id":"item"}]}`},
		// A reasoning item without encrypted_content refers to stored history by id.
		{Responses, `{"input":[{"type":"reasoning","id":"rs_other","summary":[]}]}`},
		{Responses, `{"input":[{"type":"reasoning","id":"rs_other","encrypted_content":"","summary":[]}]}`},
		{Responses, `{"input":[{"type":"reasoning","id":"rs_other","encrypted_content":null,"summary":[]}]}`},
		// Upstream parsers keep the last duplicate: every occurrence counts.
		{Responses, `{"input":[{"type":"reasoning","id":"rs_victim","encrypted_content":"ok","encrypted_content":null,"summary":[]}]}`},
		{Responses, `{"input":[{"type":"reasoning","id":"rs_victim","encrypted_content":"ok","encrypted_content":"","summary":[]}]}`},
		{Responses, `{"input":[{"type":"reasoning","id":"rs_victim","encrypted_content":"ok","encrypted_content":"other","summary":[]}]}`},
		{Responses, `{"input":[{"type":"reasoning","id":"rs_victim","encrypted_content":null,"encrypted_content":"ok","summary":[]}]}`},
		{Responses, `{"input":[{"type":"reasoning","id":"rs_victim","encrypted_content":"ok","encrypted_content":7,"summary":[]}]}`},
		{Responses, `{"input":[{"type":"reasoning","id":"rs_victim","encrypted_content":"ok","encrypted\u005fcontent":null,"summary":[]}]}`},
	}
	for _, test := range cases {
		r, err := getAdapter(t, test.name).DecodeRequest([]byte(test.body))
		if err != nil || len(r.Unknown) == 0 {
			t.Fatal("unsupported field or item accepted")
		}
	}
}

func TestReasoningWithEncryptedContentIsAccepted(t *testing.T) {
	r, err := getAdapter(t, Responses).DecodeRequest([]byte(`{"input":[{"type":"reasoning","id":"rs_1","encrypted_content":"opaque","summary":[{"type":"summary_text","text":"hold"}]}]}`))
	if err != nil || len(r.Unknown) != 0 {
		t.Fatalf("self-contained reasoning item rejected: %v %v", err, r.Unknown)
	}
}
