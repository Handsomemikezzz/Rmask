package main

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"rmask/core/policy"
	"rmask/local"
)

// The local proxy is rmask/local's masking service run inside the app: LLM
// clients pointed at http://127.0.0.1:<port> have their requests masked
// before they go to the upstream API and the answers restored. It is off
// until the user turns it on; the choice and the port are kept in
// settings.json (nothing secret). Its data lives in <dataDir>/local/ and its
// key-encryption key in its own Keychain item (a file in development builds).
//
// Failures never crash the app or touch the proxy's files: the proxy stays
// off and ProxyStatus reports one of the stable codes below.

const (
	defaultProxyPort = 8787
	minProxyPort     = 1024
	maxProxyPort     = 65535
	proxyDirName     = "local"
	proxyStopTimeout = 10 * time.Second
)

// Stable error codes for the UI (i18n.tsx has a text for each).
const (
	proxyErrPortInUse         = "port_in_use"        // the port is taken by another program
	proxyErrListen            = "listen_failed"      // listening failed for another reason
	proxyErrLocked            = "locked"             // another Rmask instance uses the data folder
	proxyErrKeyUnavailable    = "key_unavailable"    // the KEK could not be read (Keychain refused or failed)
	proxyErrKeyMaterial       = "key_material"       // keys.json cannot be opened with the KEK
	proxyErrKeyMissing        = "key_missing"        // keys.json is gone but mappings exist
	proxyErrStore             = "store_unreadable"   // the mapping journal is damaged
	proxyErrPolicyUnavailable = "policy_unavailable" // the app's detection rules cannot be read
	proxyErrPolicyRejected    = "policy_rejected"    // the rules weaken credential masking
	proxyErrDataDir           = "data_dir"           // the data folder could not be opened
	proxyErrStart             = "start_failed"       // the service refused its options
	proxyErrStop              = "stop_failed"        // the journal did not close cleanly
)

var errInvalidPort = errors.New("invalid port")

// proxyManager owns the running service. op serializes start, stop and
// restart (they may take a while: a Keychain read, a journal replay);
// mu guards the state that ProxyStatus reads, so the UI never waits on op.
// Lock order: op, then App.mu, then mu; App.mu is never held while taking op.
type proxyManager struct {
	op sync.Mutex

	mu      sync.Mutex
	svc     *local.Service
	busy    bool
	errCode string
	prior   local.Stats // counters of the services stopped since launch

	// restart is set when the rules changed; one restart serves every change
	// made before it reads the rules.
	restart atomic.Bool

	// Fixed at construction; tests replace them.
	keys      func(dir string) local.KeyProvider
	anthropic string // "" → local.DefaultAnthropicUpstream
	openai    string // "" → local.DefaultOpenAIUpstream
	client    *http.Client
}

func newProxyManager() *proxyManager {
	return &proxyManager{keys: proxyKeyProvider, prior: emptyStats()}
}

func emptyStats() local.Stats {
	return local.Stats{Rejected: map[string]uint64{}, Masked: map[string]uint64{}}
}

// ProxyStatus is what the UI shows. It holds counts only: no value, no
// placeholder, no credential.
type ProxyStatus struct {
	Enabled bool       `json:"enabled"` // the saved choice: run while the app runs
	Running bool       `json:"running"`
	Busy    bool       `json:"busy"`    // starting, stopping or restarting
	Address string     `json:"address"` // host:port while running, else ""
	Port    int        `json:"port"`    // the configured port
	Error   string     `json:"error"`   // "" or a stable code (proxyErr…)
	Stats   ProxyStats `json:"stats"`   // since the app started
}

type ProxyStats struct {
	Requests  uint64            `json:"requests"`
	Forwarded uint64            `json:"forwarded"`
	Rejected  map[string]uint64 `json:"rejected"` // by stable code
	Masked    map[string]uint64 `json:"masked"`   // by kind
	Restored  uint64            `json:"restored"`
	NotFound  uint64            `json:"notFound"`
}

func addStats(a, b local.Stats) local.Stats {
	out := local.Stats{Requests: a.Requests + b.Requests, Forwarded: a.Forwarded + b.Forwarded,
		Restored: a.Restored + b.Restored, NotFound: a.NotFound + b.NotFound,
		Rejected: maps.Clone(a.Rejected), Masked: maps.Clone(a.Masked)}
	if out.Rejected == nil {
		out.Rejected = map[string]uint64{}
	}
	if out.Masked == nil {
		out.Masked = map[string]uint64{}
	}
	for k, n := range b.Rejected {
		out.Rejected[k] += n
	}
	for k, n := range b.Masked {
		out.Masked[k] += n
	}
	return out
}

// ProxyStatus reports the proxy's state and counters.
func (a *App) ProxyStatus() ProxyStatus {
	a.mu.Lock()
	enabled, port := a.settings.ProxyEnabled, a.settings.proxyPort()
	a.mu.Unlock()
	p := a.proxy
	p.mu.Lock()
	defer p.mu.Unlock()
	st := ProxyStatus{Enabled: enabled, Port: port, Busy: p.busy, Error: p.errCode}
	s := p.prior
	if p.svc != nil {
		st.Running, st.Address = true, p.svc.Addr()
		s = addStats(p.prior, p.svc.Stats())
	}
	st.Stats = ProxyStats{Requests: s.Requests, Forwarded: s.Forwarded, Rejected: maps.Clone(s.Rejected),
		Masked: maps.Clone(s.Masked), Restored: s.Restored, NotFound: s.NotFound}
	return st
}

// StartProxy turns the proxy on. Once it runs, the choice is saved so it
// starts with the app; if it cannot start, the status says why.
func (a *App) StartProxy() ProxyStatus {
	a.proxy.op.Lock()
	ok := a.startProxyLocked()
	a.proxy.op.Unlock()
	if ok {
		a.setProxyEnabled(true)
	}
	return a.ProxyStatus()
}

// StopProxy turns the proxy off and saves that choice.
func (a *App) StopProxy() ProxyStatus {
	a.proxy.op.Lock()
	a.stopProxyLocked()
	a.proxy.op.Unlock()
	a.setProxyEnabled(false)
	return a.ProxyStatus()
}

// SetProxyPort saves the port; a running proxy moves to it.
func (a *App) SetProxyPort(port int) (ProxyStatus, error) {
	if port < minProxyPort || port > maxProxyPort {
		return a.ProxyStatus(), errInvalidPort
	}
	a.proxy.op.Lock()
	defer a.proxy.op.Unlock()
	a.mu.Lock()
	changed := a.settings.proxyPort() != port
	a.settings.ProxyPort = port
	a.saveSettings()
	a.mu.Unlock()
	switch {
	case changed && a.proxyRunning():
		a.stopProxyLocked()
		a.startProxyLocked()
	case changed:
		a.proxy.fail("") // an error about the old port no longer applies
	}
	return a.ProxyStatus(), nil
}

// ProxyEnv returns the two lines that point LLM clients at the proxy. They
// hold no secret.
func (a *App) ProxyEnv() string {
	st := a.ProxyStatus()
	addr := st.Address
	if addr == "" {
		addr = proxyListen(st.Port)
	}
	return "export ANTHROPIC_BASE_URL=http://" + addr + "\nexport OPENAI_BASE_URL=http://" + addr + "/v1\n"
}

func proxyListen(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }

func (s Settings) proxyPort() int {
	if s.ProxyPort == 0 {
		return defaultProxyPort
	}
	return s.ProxyPort
}

func (a *App) setProxyEnabled(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.settings.ProxyEnabled != on {
		a.settings.ProxyEnabled = on
		a.saveSettings()
	}
}

func (a *App) proxyRunning() bool {
	a.proxy.mu.Lock()
	defer a.proxy.mu.Unlock()
	return a.proxy.svc != nil
}

func (p *proxyManager) setBusy(b bool) {
	p.mu.Lock()
	p.busy = b
	p.mu.Unlock()
}

// kekProbe tells a KEK that could not be read (the Keychain refused) from
// key material the KEK cannot open; local reports both as ErrKeyMaterial.
type kekProbe struct {
	inner  local.KeyProvider
	failed bool
}

func (k *kekProbe) KEK(create bool) ([]byte, error) {
	b, err := k.inner.KEK(create)
	if err != nil {
		k.failed = true
	}
	return b, err
}

// startProxyLocked starts the service with the app's current detection rules;
// called with op held. It reports whether the proxy runs afterwards.
func (a *App) startProxyLocked() bool {
	p := a.proxy
	if a.proxyRunning() {
		return true
	}
	p.setBusy(true)
	defer p.setBusy(false)

	a.mu.Lock()
	dir, port := filepath.Join(a.dataDir, proxyDirName), a.settings.proxyPort()
	var rules *policy.Compiled
	var err error
	if a.policy != nil && a.dataDir != "" {
		rules, err = policy.Compile(a.policy.Get())
	}
	a.mu.Unlock()
	if rules == nil || err != nil {
		// the user's rules are not available: refuse rather than mask with
		// the defaults (the same fail-closed rule as masking in the app)
		p.fail(proxyErrPolicyUnavailable)
		return false
	}

	// A port that is taken is found before the data folder is opened, so
	// this common failure creates and reads nothing. Start still handles the
	// port being taken in between.
	if code := checkPort(port); code != "" {
		p.fail(code)
		return false
	}
	probe := &kekProbe{inner: p.keys(dir)}
	svc, err := local.New(local.Options{DataDir: dir, Listen: proxyListen(port), KeyProvider: probe, Policy: rules,
		AnthropicUpstream: p.anthropic, OpenAIUpstream: p.openai, Client: p.client, OnEvent: a.recordProxyEvent})
	if err != nil {
		p.fail(newErrorCode(err, probe.failed))
		return false
	}
	if err := svc.Start(); err != nil {
		_ = svc.Shutdown(context.Background())
		p.fail(listenErrorCode(err))
		return false
	}
	p.mu.Lock()
	p.svc, p.errCode = svc, ""
	p.mu.Unlock()
	return true
}

func checkPort(port int) string {
	ln, err := net.Listen("tcp", proxyListen(port))
	if err != nil {
		return listenErrorCode(err)
	}
	_ = ln.Close()
	return ""
}

func listenErrorCode(err error) string {
	if errors.Is(err, syscall.EADDRINUSE) {
		return proxyErrPortInUse
	}
	return proxyErrListen
}

func (p *proxyManager) fail(code string) {
	p.mu.Lock()
	p.errCode = code
	p.mu.Unlock()
}

func newErrorCode(err error, kekFailed bool) string {
	switch {
	case errors.Is(err, local.ErrLocked):
		return proxyErrLocked
	case errors.Is(err, local.ErrKeyMissing):
		return proxyErrKeyMissing
	case errors.Is(err, local.ErrKeyMaterial) && kekFailed:
		return proxyErrKeyUnavailable
	case errors.Is(err, local.ErrKeyMaterial):
		return proxyErrKeyMaterial
	case errors.Is(err, local.ErrStore):
		return proxyErrStore
	case errors.Is(err, local.ErrPolicy):
		return proxyErrPolicyRejected
	case errors.Is(err, local.ErrOptions), errors.Is(err, local.ErrNonLoopback):
		return proxyErrStart
	}
	return proxyErrDataDir
}

// stopProxyLocked shuts the service down, waiting for requests in flight up
// to proxyStopTimeout; called with op held.
func (a *App) stopProxyLocked() {
	p := a.proxy
	p.mu.Lock()
	svc := p.svc
	p.mu.Unlock()
	if svc == nil {
		p.fail("")
		return
	}
	p.setBusy(true)
	defer p.setBusy(false)
	ctx, cancel := context.WithTimeout(context.Background(), proxyStopTimeout)
	defer cancel()
	err := svc.Shutdown(ctx)
	p.mu.Lock()
	p.prior = addStats(p.prior, svc.Stats())
	p.svc, p.errCode = nil, ""
	if err != nil {
		p.errCode = proxyErrStop
	}
	p.mu.Unlock()
}

// requestProxyRestart applies changed detection rules to a running proxy in
// the background, so saving rules never waits for requests in flight.
func (a *App) requestProxyRestart() {
	a.proxy.restart.Store(true)
	go a.restartProxy()
}

// restartProxy applies new detection rules to a running proxy (Shutdown, New,
// Start). A proxy that is not running is left off. A failure leaves it off
// and is reported to the UI.
func (a *App) restartProxy() {
	a.proxy.op.Lock()
	defer a.proxy.op.Unlock()
	if !a.proxy.restart.Swap(false) || !a.proxyRunning() {
		return
	}
	a.stopProxyLocked()
	if !a.startProxyLocked() {
		a.emitProxyError()
	}
}

// resumeProxy starts the proxy when the user left it on (at launch, and after
// the vault opens late); a failure is reported to the UI.
func (a *App) resumeProxy() {
	a.mu.Lock()
	on := a.settings.ProxyEnabled
	a.mu.Unlock()
	if !on {
		return
	}
	a.proxy.op.Lock()
	defer a.proxy.op.Unlock()
	if !a.startProxyLocked() {
		a.emitProxyError()
	}
}

// emitProxyError tells the UI that the proxy stopped or could not start
// without the user asking (a rules change, launch).
func (a *App) emitProxyError() {
	if a.ctx == nil {
		return
	}
	runtime.EventsEmit(a.ctx, "proxy:error", a.ProxyStatus().Error)
}

// shutdownProxy stops the proxy when the app quits, keeping the user's choice.
func (a *App) shutdownProxy() {
	a.proxy.op.Lock()
	defer a.proxy.op.Unlock()
	a.stopProxyLocked()
}
