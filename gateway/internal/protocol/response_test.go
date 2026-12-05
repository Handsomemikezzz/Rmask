package protocol

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"rmask/gateway/internal/authz"
)

type spySource struct{ reads int }

func (s *spySource) ValueOf(p string) (string, bool)       { s.reads++; return sample, p == placeholder }
func (s *spySource) PlaceholderByID(string) (string, bool) { return "", false }

func restoreContext(src *spySource) RestoreContext {
	return RestoreContext{Source: src, Authorize: func(position authz.Position, tool string) bool {
		return position == authz.PositionText || tool == "safe"
	}, RegisterResponse: func(string) error { return nil }}
}

func event(raw string) SSEEvent { return SSEEvent{Data: raw, HasData: true} }

func apply(t *testing.T, r ResponseRestorer, raw string) []SSEEvent {
	t.Helper()
	out, err := r.Event(event(raw))
	if err != nil {
		t.Fatalf("response event failed: %v", err)
	}
	return out
}

func TestSSEBytewiseAndWireFields(t *testing.T) {
	const raw = "\uFEFF: ping\r\nid: x\revent: piece\ndata: {\"a\":\r\ndata: 1}\r\n\r\ndata: [DONE]\n\n"
	rd := NewSSEReader(&byteReader{s: raw}, 200)
	e, err := rd.Read()
	if err != nil || e.Event != "piece" || e.ID != "x" || e.Data != "{\"a\":\n1}" {
		t.Fatal("SSE field parsing failed")
	}
	var out strings.Builder
	if WriteSSE(&out, e) != nil || !strings.HasPrefix(out.String(), ": ping\nid: x\nevent: piece\n") {
		t.Fatal("SSE writer lost wire fields")
	}
	e, err = rd.Read()
	if err != nil || e.Data != "[DONE]" || e.ID != "x" {
		t.Fatal("SSE end marker or inherited ID was lost")
	}
	if _, err := rd.Read(); err != io.EOF {
		t.Fatal("expected EOF after complete final frame")
	}
}

type byteReader struct{ s string }

func (r *byteReader) Read(b []byte) (int, error) {
	if r.s == "" {
		return 0, io.EOF
	}
	b[0], r.s = r.s[0], r.s[1:]
	return 1, nil
}

func TestStreamTextAcrossEveryTokenByte(t *testing.T) {
	cases := []struct {
		name, start, end string
		delta            func(string) string
		values           func(*node) *node
	}{
		{Anthropic, `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`, `{"type":"content_block_stop","index":0}`,
			func(p string) string {
				return `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":` + quote(p) + `}}`
			},
			func(n *node) *node { return n.get("delta").get("text") }},
		{Chat, "", `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			func(p string) string { return `{"choices":[{"index":0,"delta":{"content":` + quote(p) + `}}]}` },
			func(n *node) *node {
				if c := n.get("choices"); c != nil && len(c.arr) > 0 {
					return c.arr[0].get("delta").get("content")
				}
				return nil
			}},
		{Responses, `{"type":"response.created","response":{"id":"resp_1"}}`,
			`{"type":"response.output_text.done","output_index":0,"item_id":"m0","content_index":0,"text":"RMASK_SECRET_12ab34cd"}`,
			func(p string) string {
				return `{"type":"response.output_text.delta","output_index":0,"item_id":"m0","content_index":0,"delta":` + quote(p) + `}`
			},
			func(n *node) *node { return n.get("delta") }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			s := &spySource{}
			r := getAdapter(t, test.name).NewResponseRestorer(restoreContext(s))
			if test.start != "" {
				apply(t, r, test.start)
			}
			var restored strings.Builder
			consume := func(frames []SSEEvent) {
				for _, frame := range frames {
					d, err := parse([]byte(frame.Data), false)
					if err != nil {
						t.Fatal(err)
					}
					restored.WriteString(test.values(d.root).str())
				}
			}
			for i := range len(placeholder) {
				consume(apply(t, r, test.delta(placeholder[i:i+1])))
			}
			consume(apply(t, r, test.end))
			if restored.String() != sample || s.reads != 1 {
				t.Fatalf("stream produced the wrong logical value or %d lookups", s.reads)
			}
			switch test.name {
			case Anthropic:
				apply(t, r, `{"type":"message_stop"}`)
			case Chat:
				apply(t, r, "[DONE]")
			case Responses:
				apply(t, r, `{"type":"response.completed","response":{"id":"resp_1","output":[]}}`)
			}
			if _, err := r.Finish(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func anthropicStart(i int, name, id string) string {
	return fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"tool_use","name":%q,"id":%q,"input":{}}}`, i, name, id)
}
func anthropicArgs(i int, value string) string {
	return fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"input_json_delta","partial_json":%s}}`, i, quote(value))
}
func chatArgs(i int, name, id, args string) string {
	return fmt.Sprintf(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":%d,"id":%q,"function":{"name":%q,"arguments":%s}}]}}]}`, i, id, name, quote(args))
}
func responseStart(i int, name, id string) string {
	return fmt.Sprintf(`{"type":"response.output_item.added","output_index":%d,"item":{"type":"function_call","id":"item_%d","name":%q,"call_id":%q,"arguments":""}}`, i, i, name, id)
}
func responseArg(i int, typ, field, raw string) string {
	return fmt.Sprintf(`{"type":"response.function_call_arguments.%s","output_index":%d,"item_id":"item_%d","%s":%s}`, typ, i, i, field, quote(raw))
}
func responseDone(i int, name, id, args string) string {
	return fmt.Sprintf(`{"type":"function_call","id":"item_%d","name":%q,"call_id":%q,"arguments":%s}`, i, name, id, quote(args))
}

func toolValue(t *testing.T, raw string) string {
	t.Helper()
	d, err := parse([]byte(raw), true)
	if err != nil {
		t.Fatal("restored arguments did not parse")
	}
	return d.root.get("x").str()
}

func TestToolsBufferAndBindOnce(t *testing.T) {
	args := `{"x":"` + placeholder + `","` + placeholder + `":"constant"}`
	for _, name := range []string{Anthropic, Chat, Responses} {
		t.Run(name, func(t *testing.T) {
			s := &spySource{}
			r := getAdapter(t, name).NewResponseRestorer(restoreContext(s))
			if name == Responses {
				apply(t, r, `{"type":"response.created","response":{"id":"resp_1"}}`)
			}
			for i, tool := range []string{"safe", "blocked", "safe", ""} {
				first, last := args[:17], args[17:]
				if name == Chat {
					announced := tool
					if i == 2 {
						announced = ""
					}
					apply(t, r, chatArgs(i, announced, "call", first))
					apply(t, r, chatArgs(i, tool, "call", last))
					continue
				}
				start, delta := anthropicStart, anthropicArgs
				if name == Responses {
					start = responseStart
					delta = func(j int, p string) string { return responseArg(j, "delta", "delta", p) }
				}
				if i != 2 {
					apply(t, r, start(i, tool, "call"))
				}
				apply(t, r, delta(i, first))
				if i == 2 {
					apply(t, r, start(i, tool, "call"))
				}
				apply(t, r, delta(i, last))
			}
			if s.reads != 0 {
				t.Fatal("a tool was decrypted before its block ended")
			}
			result := make(map[int]string)
			read := func(output []SSEEvent) {
				for _, e := range output {
					d, err := parse([]byte(e.Data), false)
					if err != nil {
						t.Fatal(err)
					}
					switch name {
					case Anthropic:
						if d.root.get("type").str() == "content_block_delta" {
							i, _ := d.root.get("index").index()
							result[i] += d.root.get("delta").get("partial_json").str()
						}
					case Chat:
						choices := d.root.get("choices").arr
						if calls := choices[0].get("delta").get("tool_calls"); calls != nil {
							for _, call := range calls.arr {
								i, _ := call.get("index").index()
								result[i] += call.get("function").get("arguments").str()
							}
						}
					case Responses:
						if d.root.get("type").str() == "response.function_call_arguments.delta" {
							i, _ := d.root.get("output_index").index()
							result[i] += d.root.get("delta").str()
						}
					}
				}
			}
			if name == Chat {
				read(apply(t, r, `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`))
			} else {
				for i := range 4 {
					closing := fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, i)
					if name == Responses {
						closing = responseArg(i, "done", "arguments", args)
					}
					read(apply(t, r, closing))
				}
			}
			for i := range 4 {
				want := placeholder
				if i == 0 {
					want = sample
				}
				if toolValue(t, result[i]) != want || !strings.Contains(result[i], quote(placeholder)+":") {
					t.Fatal("tool restoration, bytewise JSON writeback or cached authorization disagrees")
				}
			}
			if s.reads != 1 {
				t.Fatalf("wanted a single authorized lookup; got %d", s.reads)
			}
		})
	}
}

func TestResponsesDoneCopies(t *testing.T) {
	for _, terminal := range []string{"completed", "failed", "incomplete"} {
		t.Run(terminal, func(t *testing.T) {
			src := &spySource{}
			rc := restoreContext(src)
			var registrations int
			rc.RegisterResponse = func(id string) error {
				if id != "resp_1" {
					t.Fatal("wrong owner")
				}
				registrations++
				return nil
			}
			r := getAdapter(t, Responses).NewResponseRestorer(rc)
			apply(t, r, `{"type":"response.created","response":{"id":"resp_1"}}`)
			if registrations != 1 {
				t.Fatal("id was delivered before owner callback")
			}
			raw := `{"x":` + quote(placeholder) + `}`
			for i, tool := range []string{"safe", "blocked"} {
				apply(t, r, responseStart(i, tool, "call"))
				apply(t, r, responseArg(i, "delta", "delta", raw))
				events := apply(t, r, responseArg(i, "done", "arguments", raw))
				want := placeholder
				if i == 0 {
					want = sample
				}
				last, _ := parse([]byte(events[len(events)-1].Data), false)
				if toolValue(t, last.root.get("arguments").str()) != want {
					t.Fatal("arguments.done disagrees")
				}
				item := responseDone(i, tool, "call", raw)
				events = apply(t, r, fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":%s}`, i, item))
				last, _ = parse([]byte(events[len(events)-1].Data), false)
				if toolValue(t, last.root.get("item").get("arguments").str()) != want {
					t.Fatal("output_item.done disagrees")
				}
			}
			apply(t, r, `{"type":"response.output_item.added","output_index":2,"item":{"id":"text","type":"message"}}`)
			const prefix = `"output_index":2,"item_id":"text","content_index":0,`
			apply(t, r, `{"type":"response.output_text.delta",`+prefix+`"delta":`+quote(placeholder)+`}`)
			for _, raw := range []string{
				`{"type":"response.output_text.done",` + prefix + `"text":` + quote(placeholder) + `}`,
				`{"type":"response.content_part.done",` + prefix + `"part":{"type":"output_text","text":` + quote(placeholder) + `}}`,
			} {
				events := apply(t, r, raw)
				last, _ := parse([]byte(events[len(events)-1].Data), false)
				n := last.root.get("text")
				if n == nil {
					n = last.root.get("part").get("text")
				}
				if n.str() != sample {
					t.Fatal("text done copy disagrees")
				}
			}
			message := `{"type":"message","id":"text","content":[{"type":"output_text","text":` + quote(placeholder) + `}]}`
			apply(t, r, `{"type":"response.output_item.done","output_index":2,"item":`+message+`}`)
			events := apply(t, r, `{"type":"response.`+terminal+`","response":{"id":"resp_1","output":[`+
				responseDone(0, "safe", "call", raw)+","+responseDone(1, "blocked", "call", raw)+","+message+","+
				responseDone(3, "safe", "unknown", raw)+`]}}`)
			d, _ := parse([]byte(events[len(events)-1].Data), false)
			items := d.root.get("response").get("output").arr
			if toolValue(t, items[0].get("arguments").str()) != sample ||
				toolValue(t, items[1].get("arguments").str()) != placeholder ||
				toolValue(t, items[3].get("arguments").str()) != placeholder ||
				items[2].get("content").arr[0].get("text").str() != sample || src.reads != 2 {
				t.Fatal("terminal copies did not reuse immutable results")
			}
			if _, err := r.Finish(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConflictAbortAndResponseOwnerFailure(t *testing.T) {
	cases := []struct{ name, start, conflict string }{
		{Anthropic, anthropicStart(0, "safe", "call"), `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","name":"blocked","partial_json":""}}`},
		{Chat, chatArgs(0, "safe", "call", "{"), chatArgs(0, "safe", "other", "}")},
		{Responses, responseStart(0, "safe", "call"), responseStart(0, "blocked", "call")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := getAdapter(t, tc.name).NewResponseRestorer(restoreContext(&spySource{}))
			apply(t, r, tc.start)
			if out, err := r.Event(event(tc.conflict)); !errors.Is(err, ErrStream) || len(out) != 0 {
				t.Fatal("conflicting tool identity did not abort")
			}
			if out, err := r.Finish(); err == nil || len(out) != 0 {
				t.Fatal("unfinished tool was flushed")
			}
			assertAbortFrame(t, tc.name, r.Abort("aborted"))
		})
	}
	rc := restoreContext(&spySource{})
	rc.RegisterResponse = func(string) error { return ErrOwner }
	r := getAdapter(t, Responses).NewResponseRestorer(rc)
	if out, err := r.Event(event(`{"type":"response.created","response":{"id":"resp_1"}}`)); len(out) != 0 || !errors.Is(err, ErrOwner) {
		t.Fatal("stream returned unregistered id")
	}
	if out, err := r.Body([]byte(`{"id":"resp_1","output":[]}`)); len(out) != 0 || !errors.Is(err, ErrOwner) {
		t.Fatal("body returned unregistered id")
	}
}

func TestResponsePreservesInvalidUnicodeNode(t *testing.T) {
	r := getAdapter(t, Anthropic).NewResponseRestorer(restoreContext(&spySource{}))
	raw := `{"content":[{"type":"tool_use","name":"safe","input":{"x":"\ud800` + placeholder + `","y":` + quote(placeholder) + `}}]}`
	out, err := r.Body([]byte(raw))
	if err != nil || !strings.Contains(string(out), `"\ud800`+placeholder+`"`) || !strings.Contains(string(out), quote(sample)) {
		t.Fatal("invalid Unicode node or valid sibling was mishandled")
	}
}

// assertAbortFrame checks that an abort emits exactly the protocol's error
// frame and nothing a client could read as a normal end or a tool call.
func assertAbortFrame(t *testing.T, protocol string, out []SSEEvent) {
	t.Helper()
	if len(out) != 1 || !out[0].HasData {
		t.Fatalf("%s abort did not emit exactly one error frame", protocol)
	}
	var buf strings.Builder
	if err := WriteSSE(&buf, out[0]); err != nil {
		t.Fatal(err)
	}
	wire := buf.String()
	want := map[string]string{
		Anthropic: "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"gateway stream aborted\"}}\n\n",
		Chat:      "data: {\"error\":{\"type\":\"gateway_error\",\"message\":\"stream aborted safely\"}}\n\n",
		Responses: "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"gateway_error\",\"message\":\"stream aborted safely\"}}\n\n",
	}[protocol]
	if wire != want {
		t.Fatalf("%s abort frame is %q", protocol, wire)
	}
	for _, normal := range []string{"[DONE]", "message_stop", "response.completed", "arguments", "tool_calls"} {
		if strings.Contains(wire, normal) {
			t.Fatalf("%s abort frame contains %s", protocol, normal)
		}
	}
}

func TestAbortAfterBufferedToolArguments(t *testing.T) {
	cases := map[string][]string{
		Anthropic: {anthropicStart(0, "safe", "call"), anthropicArgs(0, `{"a":`)},
		Chat:      {chatArgs(0, "safe", "call", `{"a":`)},
		Responses: {responseStart(0, "safe", "call"), responseArg(0, "delta", "delta", `{"a":`)},
	}
	for name, frames := range cases {
		t.Run(name, func(t *testing.T) {
			r := getAdapter(t, name).NewResponseRestorer(restoreContext(&spySource{}))
			for _, f := range frames {
				apply(t, r, f)
			}
			assertAbortFrame(t, name, r.Abort("aborted"))
			if out, err := r.Finish(); err == nil || len(out) != 0 {
				t.Fatal("aborted stream finished normally")
			}
		})
	}
}
