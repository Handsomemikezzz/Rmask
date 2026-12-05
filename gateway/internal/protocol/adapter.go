package protocol

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"rmask/core/engine"
	"rmask/gateway/internal/authz"
)

const (
	Anthropic = "anthropic-messages"
	Chat      = "openai-chat"
	Responses = "openai-responses"
)

var (
	ErrStream = errors.New("protocol: invalid response stream")
	ErrOwner  = errors.New("protocol: response ownership unavailable")
)

type Endpoint struct {
	Path     string
	MaskOnly bool
}

type Adapter interface {
	Name() string
	Match(method, path string) (Endpoint, bool)
	DecodeRequest(body []byte) (*Request, error)
	EncodeRequest(r *Request) ([]byte, error)
	NewResponseRestorer(rc RestoreContext) ResponseRestorer
}

type ValueNode struct {
	Value    string
	KeyName  string
	Path     string
	RawSpan  Span
	JSONType string
	Writable bool
	// ScanOnly identifies request-only fields such as schema annotations.
	ScanOnly bool
	doc      *document
	node     *node
}

type MediaBlock struct {
	Path, MIME string
	FileID     bool
}

type SessionHints struct {
	UserID, User, SafetyIdentifier, PromptCacheKey string
	Present                                        bool
}

func (s SessionHints) Key() string {
	for _, value := range []string{s.UserID, s.PromptCacheKey, s.SafetyIdentifier, s.User} {
		if value != "" {
			return value
		}
	}
	return ""
}

type UpstreamRef struct{ ID string }

type innerJSON struct {
	outer *node
	doc   *document
}

type Request struct {
	Nodes     []ValueNode
	Media     []MediaBlock
	Session   SessionHints
	Refs      []UpstreamRef
	Unknown   []string
	Model     string
	doc       *document
	inner     []innerJSON
	hints     []*node
	pseudonym *string
	limitErr  error
}

func (r *Request) SetPseudonym(value string) { r.pseudonym = &value }

func (r *Request) VerifyPseudonym(decoded *Request) bool {
	if len(r.hints) != len(decoded.hints) {
		return false
	}
	for i, original := range r.hints {
		expected := original.text
		if r.pseudonym != nil {
			expected = *r.pseudonym
		}
		if decoded.hints[i].text != expected {
			return false
		}
	}
	return true
}

type RestoreContext struct {
	Source           engine.Source
	Authorize        func(position authz.Position, tool string) bool
	OnDecision       func(allowed bool)
	RegisterResponse func(id string) error
	OnToolFallback   func()
	ToolBytes        int
	CopyBytes        int
	TotalBytes       int
}

type ResponseRestorer interface {
	Event(ev SSEEvent) ([]SSEEvent, error)
	Body(b []byte) ([]byte, error)
	Finish() ([]SSEEvent, error)
	Abort(reason string) []SSEEvent
}

type adapter struct{ name string }

func Adapters() []Adapter {
	return []Adapter{adapter{Anthropic}, adapter{Chat}, adapter{Responses}}
}

func (a adapter) Name() string { return a.name }

func (a adapter) Match(method, path string) (Endpoint, bool) {
	if method != http.MethodPost {
		return Endpoint{}, false
	}
	switch {
	case a.name == Anthropic && path == "/v1/messages/count_tokens":
		return Endpoint{path, true}, true
	case a.name == Anthropic && path == "/v1/messages",
		a.name == Chat && path == "/v1/chat/completions",
		a.name == Responses && path == "/v1/responses":
		return Endpoint{Path: path}, true
	}
	return Endpoint{}, false
}

func (a adapter) EncodeRequest(r *Request) ([]byte, error) {
	if r == nil || r.doc == nil {
		return nil, ErrJSON
	}
	// Encoding is repeatable across commit retries.
	clear(r.doc.edits)
	for _, inner := range r.inner {
		clear(inner.doc.edits)
	}
	for _, v := range r.Nodes {
		if v.Writable {
			v.doc.put(v.node, v.Value)
		} else if v.Value != v.node.text {
			return nil, ErrJSON
		}
	}
	for _, inner := range r.inner {
		if len(inner.doc.edits) > 0 {
			r.doc.put(inner.outer, string(inner.doc.encode()))
		}
	}
	if r.pseudonym != nil {
		for _, hint := range r.hints {
			r.doc.put(hint, *r.pseudonym)
		}
	}
	return r.doc.encode(), nil
}

var pathEscape = strings.NewReplacer("~", "~0", "/", "~1")

func child(path, key string) string     { return path + "/" + pathEscape.Replace(key) }
func element(path string, i int) string { return child(path, strconv.Itoa(i)) }
