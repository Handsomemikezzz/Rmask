package protocol

import (
	"strings"
	"testing"
)

func TestChatTerminalDeltaOrder(t *testing.T) {
	r := getAdapter(t, Chat).NewResponseRestorer(restoreContext(&spySource{}))
	apply(t, r, `{"choices":[{"index":0,"delta":{"content":"first "},"finish_reason":null}]}`)
	events := apply(t, r, `{"choices":[{"index":0,"delta":{"content":`+quote("last "+placeholder)+`},"finish_reason":"stop"}]}`)
	var gathered strings.Builder
	finished := false
	for _, ev := range events {
		d, err := parse([]byte(ev.Data), false)
		if err != nil {
			t.Fatal(err)
		}
		c := d.root.get("choices").arr[0]
		gathered.WriteString(c.get("delta").get("content").str())
		if c.get("finish_reason").str() != "" {
			if gathered.String() != "last "+sample {
				t.Fatal("finish reason preceded the final restored delta")
			}
			finished = true
		}
	}
	if !finished {
		t.Fatal("finish reason was dropped")
	}
}

func TestResponsesItemIDOnlyLateNameRemainsMasked(t *testing.T) {
	src := &spySource{}
	r := getAdapter(t, Responses).NewResponseRestorer(restoreContext(src))
	apply(t, r, `{"type":"response.created","response":{"id":"resp_1"}}`)
	raw := `{"x":` + quote(placeholder) + `}`
	early := `{"type":"response.function_call_arguments.delta","item_id":"item_0","delta":` + quote(raw) + `}`
	if frames := apply(t, r, early); len(frames) != 0 {
		t.Fatal("early delta escaped buffering")
	}
	apply(t, r, responseStart(0, "safe", "call"))
	events := apply(t, r, responseArg(0, "done", "arguments", raw))
	for _, event := range events {
		d, err := parse([]byte(event.Data), false)
		if err != nil {
			t.Fatal(err)
		}
		n := d.root.get("arguments")
		if n == nil {
			n = d.root.get("delta")
		}
		if n.str() != raw {
			t.Fatal("late identity changed the authorization")
		}
	}
	if len(events) != 2 || src.reads != 0 {
		t.Fatal("late identity caused decryption or lost a delta")
	}
}

func TestToolOverflowPreservesMaskedArguments(t *testing.T) {
	src := &spySource{}
	rc := restoreContext(src)
	var fallback int
	rc.ToolBytes = 16
	rc.OnToolFallback = func() { fallback++ }
	r := getAdapter(t, Anthropic).NewResponseRestorer(rc)
	apply(t, r, anthropicStart(0, "safe", "call"))
	raw := `{"x":` + quote(placeholder) + `}`
	apply(t, r, anthropicArgs(0, raw[:8]))
	events := apply(t, r, anthropicArgs(0, raw[8:]))
	var out strings.Builder
	for _, event := range events {
		d, err := parse([]byte(event.Data), false)
		if err != nil {
			t.Fatal(err)
		}
		out.WriteString(d.root.get("delta").get("partial_json").str())
	}
	apply(t, r, `{"type":"content_block_stop","index":0}`)
	if out.String() != raw || fallback != 1 || src.reads != 0 {
		t.Fatal("overflow did not preserve original arguments without decryption")
	}
}
