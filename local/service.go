// Package local is Rmask's local service: an HTTP endpoint on the
// developer's own machine that LLM clients (Claude Code, Codex, the
// Anthropic and OpenAI SDKs) use as their base URL. Each request is masked by
// rmask/llm/filter, its mappings are committed to an encrypted journal in
// the data directory, and the masked request goes to the configured
// upstream with the client's own credential headers; the response comes
// back restored.
//
// The service is built to be embedded (the rmask CLI and the macOS app):
// New opens the data directory, Start listens, Shutdown stops, Stats
// reports counters. A Service is used once; create a new one to run again.
//
// Data directory (all files 0600; one instance at a time):
//
//	lock              flock held while the service runs
//	keys.json         key material: wrapped HMAC root and DEK (keys.go)
//	mappings.journal  encrypted mappings (internal/filestore)
//	sent.bin          encrypted sent-text memo (internal/filestore)
//	kek.key           the KEK, only with FileKeyProvider in this directory
package local

import (
	"context"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"rmask/core/policy"
	"rmask/llm/audit"
	"rmask/llm/authz"
	"rmask/llm/filter"
	"rmask/llm/identity"
	"rmask/llm/keys"
	"rmask/llm/known"
	"rmask/llm/store"
	"rmask/local/internal/filestore"
	"rmask/local/internal/fsutil"
)

const (
	DefaultListen            = "127.0.0.1:8787"
	DefaultAnthropicUpstream = "https://api.anthropic.com"
	DefaultOpenAIUpstream    = "https://api.openai.com"

	// The single local user. Scopes are still narrowed by session signals.
	tenant    = "local"
	principal = "local"

	lockName    = "lock"
	journalName = filestore.JournalFile
	sentName    = filestore.SentFile

	// maxConcurrent bounds requests in flight; more are answered 429.
	maxConcurrent = 64
)

var (
	ErrOptions     = errors.New("local: invalid options")
	ErrNonLoopback = errors.New("local: listen address is not a loopback address")
	ErrPolicy      = errors.New("local: the masking policy weakens credential masking")
	ErrLocked      = errors.New("local: the data directory is in use by another instance")
	ErrKeyMaterial = errors.New("local: the key material cannot be opened")
	ErrKeyMissing  = errors.New("local: the key material is missing but mappings exist")
	ErrStore       = errors.New("local: the mapping journal cannot be read")
	ErrStarted     = errors.New("local: the service was already started or shut down")
)

type Options struct {
	// DataDir holds the key material, journal and memo. Required; created
	// 0700 if missing.
	DataDir string
	// Listen is the TCP address (default DefaultListen). It must be a
	// loopback address unless AllowNonLoopback is set.
	Listen string
	// AllowNonLoopback permits listening on other interfaces. Anyone who can
	// reach the port can then use the service and its restore. Requests must
	// still name the service by an IP address or "localhost" in Host.
	AllowNonLoopback bool
	// AnthropicUpstream and OpenAIUpstream are upstream origins (with an
	// optional path prefix, without /v1): https, or http only on loopback.
	AnthropicUpstream string
	OpenAIUpstream    string
	// KeyProvider supplies the KEK. Required.
	KeyProvider KeyProvider
	// Policy is the masking policy (nil: core's default). Credential kinds
	// can never be weakened.
	Policy *policy.Compiled
	// RestoreDenyTools lists tools whose arguments are never restored.
	RestoreDenyTools []string
	// RejectUnscannedMedia refuses requests carrying media the filter cannot
	// scan (images, PDFs); by default they are forwarded and counted.
	RejectUnscannedMedia bool
	// Audit receives one JSON line per request without values (nil: none).
	Audit io.Writer
	// OnEvent receives a value-free audit.Event after each request finishes.
	// Panics are recovered so observers cannot disrupt proxying. Nil disables.
	OnEvent func(audit.Event)
	// Logger receives operational messages without values (nil: discard).
	Logger *slog.Logger
	// Client sends upstream requests (nil: a default client). Redirects are
	// never followed and cookies never kept.
	Client *http.Client
}

type route struct {
	id     string
	url    *url.URL
	target string // normalized upstream target, part of the memo identity
}

type Service struct {
	listen      string
	anyIP       bool
	logger      *slog.Logger
	audit       *audit.Logger
	onEvent     func(audit.Event)
	client      *http.Client
	db          *filestore.Store
	filter      *filter.Filter
	settings    filter.Settings
	routes      map[string]*route
	credentials keys.Key // keys the credential digest in the memo identity
	slots       chan struct{}
	stats       counters
	lock        *os.File

	mu       sync.Mutex
	started  bool
	stopped  bool
	server   *http.Server
	listener net.Listener
	served   chan struct{}
	// draining is set once the server has stopped; requests that still
	// arrive are refused, so inflight only grows before Wait.
	draining bool
	inflight sync.WaitGroup
	closeErr error
}

// New validates options, takes the data directory's lock, opens (or on
// first run creates) the key material, and replays the journal. It does not
// listen; call Start or Serve. On error nothing is left locked or open.
func New(o Options) (*Service, error) {
	if o.DataDir == "" || o.KeyProvider == nil {
		return nil, ErrOptions
	}
	if o.Listen == "" {
		o.Listen = DefaultListen
	}
	if err := checkListen(o.Listen, o.AllowNonLoopback); err != nil {
		return nil, err
	}
	if o.AnthropicUpstream == "" {
		o.AnthropicUpstream = DefaultAnthropicUpstream
	}
	if o.OpenAIUpstream == "" {
		o.OpenAIUpstream = DefaultOpenAIUpstream
	}
	anthropic, err := upstream("anthropic", o.AnthropicUpstream)
	if err != nil {
		return nil, err
	}
	openai, err := upstream("openai", o.OpenAIUpstream)
	if err != nil {
		return nil, err
	}
	if o.Policy == nil {
		if o.Policy, err = policy.Compile(policy.Default()); err != nil {
			return nil, ErrOptions
		}
	}
	if err := filter.CheckPolicy(o.Policy); err != nil {
		if errors.Is(err, filter.ErrCredentialPolicy) {
			return nil, ErrPolicy
		}
		return nil, ErrOptions
	}
	restore := authz.Config{Default: authz.ActionRestore}
	if len(o.RestoreDenyTools) != 0 {
		restore.Rules = []authz.Rule{{Match: authz.Match{Tool: authz.Values(o.RestoreDenyTools)}, Where: authz.PositionToolArgs,
			Action: authz.ActionMasked}}
	}
	restorePolicy, err := authz.Compile(restore)
	if err != nil {
		return nil, ErrOptions
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	if err := os.MkdirAll(o.DataDir, 0o700); err != nil {
		return nil, err
	}
	lock, err := fsutil.Lock(filepath.Join(o.DataDir, lockName))
	if err != nil {
		if errors.Is(err, fsutil.ErrLocked) {
			return nil, ErrLocked
		}
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = lock.Close()
		}
	}()
	ring, err := openKeys(context.Background(), o.DataDir, o.KeyProvider)
	if err != nil {
		return nil, err
	}
	sentKey := [32]byte(ring.PurposeKey("rmask-local-sent-file-v1"))
	knownOptions := known.DefaultOptions()
	storeOptions := store.Options{MaxValueBytes: knownOptions.MaxValueBytes}
	db, err := filestore.Open(o.DataDir, filestore.Options{Store: storeOptions, SentKey: &sentKey, Logger: o.Logger})
	clear(sentKey[:])
	if err != nil {
		if errors.Is(err, filestore.ErrCorrupt) {
			return nil, ErrStore
		}
		return nil, err
	}
	f, err := filter.New(filter.Options{Store: db, Sent: db, Known: known.New(db, knownOptions), MaxValueBytes: knownOptions.MaxValueBytes})
	if err != nil {
		_ = db.Close()
		return nil, ErrOptions
	}
	client := http.Client{}
	if o.Client != nil {
		client = *o.Client
	}
	// Credentials and masked inputs may only go to the configured origin.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Jar = nil
	var auditLog *audit.Logger
	if o.Audit != nil {
		auditLog = audit.New(o.Audit)
	}
	s := &Service{listen: o.Listen, anyIP: o.AllowNonLoopback, logger: o.Logger, audit: auditLog, onEvent: o.OnEvent, client: &client,
		db: db, filter: f, lock: lock, slots: make(chan struct{}, maxConcurrent),
		routes: map[string]*route{"anthropic": anthropic, "openai": openai},
		settings: filter.Settings{Keys: ring, Policy: o.Policy, Restore: restorePolicy, AllowUnscannedMedia: !o.RejectUnscannedMedia,
			RetentionTTL: storeOptions.Normalized().Default.TTL, Limits: filter.DefaultLimits()},
		credentials: ring.PurposeKey("rmask-local-credential-memo-v1")}
	s.stats.init()
	ok = true
	return s, nil
}

// checkListen requires host:port with a numeric port, and a loopback host
// unless non-loopback listening is allowed explicitly.
func checkListen(address string, allowAny bool) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return ErrOptions
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return ErrOptions
	}
	if !allowAny && !loopbackName(host) {
		return ErrNonLoopback
	}
	return nil
}

// loopbackName is "localhost" or a loopback IP literal.
func loopbackName(host string) bool {
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// upstream validates an upstream origin like the gateway does: https, or
// http on a loopback host; no credentials, query or fragment in the URL.
func upstream(id, raw string) (*route, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" ||
		(u.Scheme != "https" && (u.Scheme != "http" || !loopbackName(u.Hostname()))) {
		return nil, ErrOptions
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = "80"
		if scheme == "https" {
			port = "443"
		}
	}
	target := scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port) + strings.TrimRight(u.EscapedPath(), "/")
	return &route{id: id, url: u, target: target}, nil
}

// Start listens and serves in the background.
func (s *Service) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.stopped {
		return ErrStarted
	}
	ln, err := net.Listen("tcp", s.listen)
	if err != nil {
		return err
	}
	s.started, s.listener, s.served = true, ln, make(chan struct{})
	s.server = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		// Server errors can quote request bytes; they are dropped.
		ErrorLog: log.New(io.Discard, "", 0)}
	go func() {
		defer close(s.served)
		if err := s.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error("listener stopped")
		}
	}()
	s.logger.Info("listening", "address", ln.Addr().String())
	return nil
}

// Addr is the address the service listens on ("" before Start).
func (s *Service) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// Serve starts the service (unless Start was called) and runs until ctx is
// done or the listener stops, then shuts down, waiting up to 10 seconds for
// requests in flight.
func (s *Service) Serve(ctx context.Context) error {
	s.mu.Lock()
	started := s.started
	s.mu.Unlock()
	if !started {
		if err := s.Start(); err != nil {
			_ = s.Shutdown(context.Background())
			return err
		}
	}
	select {
	case <-ctx.Done():
	case <-s.served:
	}
	stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.Shutdown(stop)
}

// Shutdown stops listening, waits for requests in flight until ctx is done
// (then cuts them off), saves the memo, closes the journal and releases the
// data directory. It is safe to call more than once.
func (s *Service) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return s.closeErr
	}
	s.stopped = true
	server := s.server
	s.mu.Unlock()
	if server != nil {
		if err := server.Shutdown(ctx); err != nil {
			_ = server.Close()
		}
		<-s.served
	}
	// Cut-off requests see their contexts cancelled and return promptly.
	s.mu.Lock()
	s.draining = true
	s.mu.Unlock()
	s.inflight.Wait()
	s.filter.Wait()
	err := s.db.Close()
	_ = s.lock.Close()
	s.mu.Lock()
	s.closeErr = err
	s.mu.Unlock()
	return err
}

// localPrincipal is the trusted identity of every request.
var localPrincipal = identity.Principal{Tenant: tenant, PrincipalID: principal, KeyID: "local"}
