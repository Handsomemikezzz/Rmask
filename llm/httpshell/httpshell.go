// Package httpshell holds the HTTP pieces every shell around rmask/llm/filter
// writes the same way: the fixed error envelope, a response writer that
// remembers whether the response has started, the restored SSE frame writer
// and the restored JSON body writer. Nothing here sees a request body.
package httpshell

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"rmask/llm/protocol"
)

// WriteTimeout bounds each write of a restored body or SSE frame.
const WriteTimeout = 15 * time.Second

// Envelope is the shell's error body: {"error":{...}}.
type Envelope struct {
	Error Error `json:"error"`
}

// Error is a fixed-format error. Type names the shell (for example
// "gateway_error") or is a sanitized upstream type; Code is a stable code.
type Error struct {
	Status  int    `json:"status"`
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// WriteError answers with e as JSON, never cached.
func WriteError(w http.ResponseWriter, e Error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(Envelope{e})
}

// ResponseWriter remembers whether the response has started, so a shell
// knows whether it may still answer with an error.
type ResponseWriter struct {
	http.ResponseWriter
	written bool
}

func NewResponseWriter(w http.ResponseWriter) *ResponseWriter {
	return &ResponseWriter{ResponseWriter: w}
}

// Written reports whether the status line has been sent.
func (w *ResponseWriter) Written() bool { return w.written }

func (w *ResponseWriter) WriteHeader(n int) {
	if !w.written {
		w.written = true
		w.ResponseWriter.WriteHeader(n)
	}
}

func (w *ResponseWriter) Write(p []byte) (int, error) {
	if !w.written {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *ResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// WriteBody writes a restored JSON body with the upstream status.
func WriteBody(w *ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(WriteTimeout))
	defer controller.SetWriteDeadline(time.Time{})
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// FrameWriter writes restored SSE frames to the client, starting the
// response with the upstream status on the first frames and flushing each
// frame under a write deadline. Pass it to filter.Txn.RestoreStream.
func FrameWriter(w *ResponseWriter, status int) func([]protocol.SSEEvent) error {
	controller := http.NewResponseController(w)
	return func(frames []protocol.SSEEvent) error {
		if len(frames) == 0 {
			return nil
		}
		if !w.written {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Accel-Buffering", "no")
			w.WriteHeader(status)
		}
		for _, frame := range frames {
			_ = controller.SetWriteDeadline(time.Now().Add(WriteTimeout))
			err := protocol.WriteSSE(w, frame)
			if err == nil {
				err = controller.Flush()
			}
			_ = controller.SetWriteDeadline(time.Time{})
			if err != nil && !errors.Is(err, http.ErrNotSupported) {
				return err
			}
		}
		return nil
	}
}
