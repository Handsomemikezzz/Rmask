// Package audit emits bounded, structured gateway audit records.
package audit

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"os"
	"strings"
	"sync"
	"time"

	"rmask/core/engine"
	"rmask/core/policy"
	"rmask/gateway/internal/authn"
)

var ErrWrite = errors.New("audit: could not write event")

type Event struct {
	Time              time.Time
	Tenant            string
	ScopeID           string
	KeyID             string
	Endpoint          string
	Model             string
	Hits              map[string]int
	Restored          map[string]int
	NotFound          map[string]int
	Media             map[string]int
	FileIDs           int
	Decision          string
	Reason            string
	RestoreAuthorized int
	RestoreMasked     int
	ResponseFallback  int
	SentReplayed      int
	SentFallback      int
	Latency           time.Duration
}

type output struct {
	Time              time.Time      `json:"time"`
	Tenant            string         `json:"tenant"`
	ScopeID           string         `json:"scope_id"`
	KeyID             string         `json:"key_id"`
	Endpoint          string         `json:"endpoint"`
	Model             string         `json:"model"`
	Hits              map[string]int `json:"hits"`
	Restored          map[string]int `json:"restored"`
	NotFound          map[string]int `json:"not_found"`
	UnscannedMedia    int            `json:"unscanned_media_count"`
	MIME              map[string]int `json:"media_types"`
	FileIDs           int            `json:"file_id_count"`
	Decision          string         `json:"decision"`
	Reason            string         `json:"reason"`
	RestoreAuthorized int            `json:"restore_authorized"`
	RestoreMasked     int            `json:"restore_masked"`
	ResponseFallback  int            `json:"response_fallback"`
	SentReplayed      int            `json:"sent_replayed"`
	SentFallback      int            `json:"sent_fallback"`
	LatencyMS         int64          `json:"latency_ms"`
}
type Logger struct {
	mu     sync.Mutex
	out    *json.Encoder
	models map[string]bool
}

// New uses stdout when out is nil. Extra models must come from trusted configuration.
func New(out io.Writer, extraModels ...string) *Logger {
	if out == nil {
		out = os.Stdout
	}
	models := map[string]bool{
		"gpt-4o": true, "gpt-4o-mini": true, "gpt-5": true, "gpt-5.2": true,
		"claude-sonnet-4-6": true, "claude-opus-4-6": true,
	}
	for _, m := range extraModels {
		if authn.ValidLabel(m) {
			models[strings.ToLower(m)] = true
		}
	}
	return &Logger{out: json.NewEncoder(out), models: models}
}
func label(s string) string {
	if authn.ValidLabel(s) {
		return s
	}
	return "other"
}
func scope(s string) string {
	if len(s) == 64 && strings.ToLower(s) == s {
		if _, err := hex.DecodeString(s); err == nil {
			return s
		}
	}
	return "other"
}
func endpoint(s string) string {
	switch s {
	case "/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses":
		return s
	default:
		return "other"
	}
}
func reason(s string) string {
	switch s {
	case "", "ok", "unauthenticated", "forbidden", "bad_request", "unknown_field", "unscanned_media",
		"too_large", "policy", "store_unavailable", "mapping_conflict", "upstream_error", "aborted",
		"rate_limited", "not_found", "unsafe_render":
		return s
	default:
		return "other"
	}
}
func decision(s string) string {
	switch s {
	case "forward", "reject", "abort":
		return s
	default:
		return "other"
	}
}
func mimeType(raw string) string {
	m, _, err := mime.ParseMediaType(raw)
	if err == nil {
		switch m {
		case "image/jpeg", "image/png", "image/gif", "image/webp", "application/pdf", "audio/wav", "audio/mpeg",
			"audio/ogg", "video/mp4", "application/octet-stream":
			return m
		}
	}
	return "other"
}

// counts normalizes per-kind counters. Kinds that come from trusted sources
// (detection, tenant rules, the store) keep any valid placeholder Kind, so
// tenant custom rules stay visible. Kinds parsed from upstream text are
// limited to the built-in set, so a model cannot write arbitrary labels into
// the audit trail. Everything else is counted as OTHER.
func counts(in map[string]int, custom bool) map[string]int {
	builtin := make(map[string]bool)
	for _, kind := range policy.Kinds() {
		builtin[kind] = true
	}
	out := make(map[string]int)
	for kind, n := range in {
		if n <= 0 {
			continue
		}
		if !builtin[kind] && (!custom || !engine.ValidKind(kind)) {
			kind = "OTHER"
		}
		out[kind] += n
	}
	return out
}
func (l *Logger) Write(e Event) error {
	stamp := e.Time
	if stamp.IsZero() {
		stamp = time.Now()
	}
	model := strings.ToLower(strings.TrimSpace(e.Model))
	if !l.models[model] {
		model = "other"
	}
	o := output{Time: stamp.UTC(), Tenant: label(e.Tenant), ScopeID: scope(e.ScopeID), KeyID: label(e.KeyID),
		Endpoint: endpoint(e.Endpoint), Model: model, Hits: counts(e.Hits, true), Restored: counts(e.Restored, true),
		NotFound: counts(e.NotFound, false), MIME: make(map[string]int), FileIDs: max(0, e.FileIDs), Decision: decision(e.Decision),
		Reason: reason(e.Reason), RestoreAuthorized: max(0, e.RestoreAuthorized), RestoreMasked: max(0, e.RestoreMasked),
		ResponseFallback: max(0, e.ResponseFallback),
		SentReplayed:     max(0, e.SentReplayed), SentFallback: max(0, e.SentFallback),
		LatencyMS: max(0, e.Latency.Milliseconds())}
	for raw, n := range e.Media {
		if n > 0 {
			o.MIME[mimeType(raw)] += n
			o.UnscannedMedia += n
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.out.Encode(o) != nil {
		return ErrWrite
	}
	return nil
}
