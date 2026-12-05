package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"rmask/core/engine"
	"rmask/gateway/internal/store"
)

func TestSDKReplay(t *testing.T) {
	python := os.Getenv("RMASK_SDK_PYTHON")
	if python == "" {
		t.Skip("set RMASK_SDK_PYTHON to Python with the Anthropic and OpenAI SDKs installed")
	}
	var counts [3]atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var idx int
		switch r.URL.Path {
		case "/v1/messages":
			idx = 0
		case "/v1/chat/completions":
			idx = 1
		case "/v1/responses":
			idx = 2
		default:
			t.Error("SDK used an unexpected route")
			w.WriteHeader(404)
			return
		}
		n := counts[idx].Add(1)
		raw, _ := io.ReadAll(r.Body)
		if bytes.Contains(raw, []byte("SDKvalue")) || bytes.Contains(raw, []byte(testKey)) {
			t.Error("SDK replay forwarded plaintext")
		}
		tokens := engine.FindPlaceholders(string(raw))
		if len(tokens) == 0 {
			t.Error("SDK request had no masked input")
			w.WriteHeader(400)
			return
		}
		if idx == 0 && n == 3 && !bytes.Contains(raw, []byte(`"signature":"signed-fixture"`)) {
			t.Error("SDK thinking replay lost its signature")
		}
		var request struct {
			Stream bool `json:"stream"`
		}
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Error("SDK upstream request was malformed")
			return
		}
		token := tokens[0].Canonical
		args := `{"password":` + quote(token) + `}`
		if request.Stream {
			writeSDKStream(w, idx, token, args)
		} else {
			writeResponse(w, routes[idx].name, token, args)
		}
	}))
	defer up.Close()
	cfg := testConfig(t, up.URL)
	var auditLog bytes.Buffer
	gateway := httptest.NewServer(handlerFor(t, cfg, store.NewMemory(cfg.Store), &auditLog))
	defer gateway.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "testdata/sdk_replay.py", gateway.URL, testKey)
	out, err := cmd.CombinedOutput()
	// The script reports only SDK versions and exception classes or source lines.
	if err != nil {
		t.Fatalf("SDK replay failed: %v\n%s", err, out)
	}
	t.Log(strings.TrimSpace(string(out)))
	for i, c := range []*atomic.Int32{&counts[0], &counts[1], &counts[2]} {
		want := int32(2)
		if i == 0 {
			want = 3
		}
		if c.Load() != want {
			t.Fatalf("wrong SDK request count for protocol %d", i)
		}
	}
	assertPrivate(t, auditLog.String())
}

func writeSDKStream(w http.ResponseWriter, idx int, token, args string) {
	switch idx {
	case 0:
		w.Header().Set("Content-Type", "text/event-stream")
		frames := []struct{ typ, fields string }{
			{"message_start", `"message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}`},
			{"content_block_start", `"index":0,"content_block":{"type":"thinking","thinking":"","signature":""}`},
			{"content_block_delta", `"index":0,"delta":{"type":"thinking_delta","thinking":"signed thought"}`},
			{"content_block_delta", `"index":0,"delta":{"type":"signature_delta","signature":"signed-fixture"}`},
			{"content_block_stop", `"index":0`},
			{"content_block_start", `"index":1,"content_block":{"type":"text","text":""}`},
			{"content_block_delta", `"index":1,"delta":{"type":"text_delta","text":` + quote(token) + `}`},
			{"content_block_stop", `"index":1`},
			{"content_block_start", `"index":2,"content_block":{"type":"tool_use","name":"write","id":"tool_1","input":{}}`},
			{"content_block_delta", `"index":2,"delta":{"type":"input_json_delta","partial_json":` + quote(args[:9]) + `}`},
			{"content_block_delta", `"index":2,"delta":{"type":"input_json_delta","partial_json":` + quote(args[9:]) + `}`},
			{"content_block_stop", `"index":2`},
			{"message_delta", `"delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":5}`},
			{"message_stop", ""},
		}
		for _, f := range frames {
			extra := ""
			if f.fields != "" {
				extra = "," + f.fields
			}
			_, _ = fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q%s}\n\n", f.typ, f.typ, extra)
		}
	case 1:
		const envelope = `{"id":"chat_1","object":"chat.completion.chunk","created":0,"model":"gpt-4o","choices":`
		stream(w, envelope+`[{"index":0,"delta":{"role":"assistant","content":`+quote(token)+`},"finish_reason":null}]}`,
			envelope+`[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"tool_1","type":"function","function":{"name":"write","arguments":`+quote(args)+`}}]},"finish_reason":null}]}`,
			envelope+`[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]")
	case 2:
		const envelope = `{"id":"resp_1","object":"response","model":"gpt-4o","created_at":0,`
		part := `{"type":"output_text","annotations":[],"text":` + quote(token) + `}`
		message := `{"type":"message","id":"message_1","role":"assistant","status":"completed","content":[` + part + `]}`
		tool := `{"type":"function_call","id":"item_1","name":"write","call_id":"tool_1","status":"completed","arguments":` + quote(args) + `}`
		stream(w,
			`{"type":"response.created","sequence_number":0,"response":`+envelope+`"status":"in_progress","output":[]}}`,
			`{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"type":"message","id":"message_1","role":"assistant","status":"in_progress","content":[]}}`,
			`{"type":"response.content_part.added","sequence_number":2,"output_index":0,"item_id":"message_1","content_index":0,"part":{"type":"output_text","annotations":[],"text":""}}`,
			`{"type":"response.output_text.delta","sequence_number":3,"output_index":0,"item_id":"message_1","content_index":0,"delta":`+quote(token)+`}`,
			`{"type":"response.output_text.done","sequence_number":4,"output_index":0,"item_id":"message_1","content_index":0,"text":`+quote(token)+`}`,
			`{"type":"response.content_part.done","sequence_number":5,"output_index":0,"item_id":"message_1","content_index":0,"part":`+part+`}`,
			`{"type":"response.output_item.done","sequence_number":6,"output_index":0,"item":`+message+`}`,
			`{"type":"response.output_item.added","sequence_number":7,"output_index":1,"item":{"type":"function_call","id":"item_1","name":"write","call_id":"tool_1","arguments":"","status":"in_progress"}}`,
			`{"type":"response.function_call_arguments.delta","sequence_number":8,"output_index":1,"item_id":"item_1","delta":`+quote(args)+`}`,
			`{"type":"response.function_call_arguments.done","sequence_number":9,"output_index":1,"item_id":"item_1","arguments":`+quote(args)+`}`,
			`{"type":"response.output_item.done","sequence_number":10,"output_index":1,"item":`+tool+`}`,
			`{"type":"response.completed","sequence_number":11,"response":`+envelope+`"status":"completed","output":[`+message+`,`+tool+`]}}`)
	}
}
