package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"rmask/core/engine"
	"rmask/core/policy"
	"rmask/core/vault"
)

const version = "0.1.0"

type keyProvider = vault.KeyProvider

// App is what the UI calls. Error messages it returns never contain text,
// values or placeholders' values; nothing here logs content.
type App struct {
	ctx context.Context

	mu       sync.Mutex
	dataDir  string
	vault    *vault.Vault
	keys     keyProvider   // the key the vault opened with; the policy file uses it too
	policy   *policy.Store // nil until the vault is open, or when policy.bin cannot be read
	policyOK bool          // false: policy.bin exists but could not be read (fail closed)
	openErr  error
	errKind  string
	settings Settings

	// pending are placeholders made for a preview and not yet committed, so a
	// value keeps its placeholder while the user edits; in memory only.
	pending map[string]string // value → placeholder

	// the last restore, for revealing values without sending them earlier
	lastRestore *engine.RestoreResult

	clipCount int64
	clipTimer *time.Timer
	clipUntil time.Time

	proxy *proxyManager // the local proxy (proxy.go); has its own locks
	stats statsHandle   // fail-open SQLite stats store (stats.go)
}

// Settings are the app's preferences; they hold nothing sensitive.
type Settings struct {
	ClipboardClearSeconds int    `json:"clipboardClearSeconds"`
	Language              string `json:"language"` // "", "en" or "zh"; "" follows the system
	// The local proxy: whether it runs with the app, and its loopback port
	// (0 means defaultProxyPort). Set with StartProxy, StopProxy and
	// SetProxyPort, never with SetSettings.
	ProxyEnabled bool `json:"proxyEnabled"`
	ProxyPort    int  `json:"proxyPort"`
}

var errInvalidLanguage = errors.New("invalid language")

func NewApp() *App {
	return &App{pending: map[string]string{}, settings: Settings{ClipboardClearSeconds: 60}, proxy: newProxyManager()}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.mu.Lock()
	a.dataDir = dataDir()
	a.loadSettings()
	a.openVault(false)
	a.mu.Unlock()
	_ = a.statsStore()
	// in the background: the window should not wait for the proxy's key
	// and journal
	go a.resumeProxy()
}

func (a *App) shutdown(context.Context) {
	// before taking mu: a proxy start in progress may be waiting for it
	a.shutdownProxy()
	a.closeStats()
	a.mu.Lock()
	defer a.mu.Unlock()
	// a restored secret left on the clipboard by Rmask goes with it
	if a.clipTimer != nil {
		a.clipTimer.Stop()
		clipboardClearIf(a.clipCount)
	}
}

func dataDir() string {
	base, err := os.UserConfigDir() // ~/Library/Application Support
	if err != nil {
		base = os.TempDir()
	}
	name := "Rmask"
	if devMode {
		name = "Rmask-dev"
	}
	return filepath.Join(base, name)
}

func (a *App) vaultPath() string  { return filepath.Join(a.dataDir, "vault.bin") }
func (a *App) policyPath() string { return filepath.Join(a.dataDir, "policy.bin") }

// errPolicyUnreadable is all the UI is told when the detection rules cannot be
// used: masking refuses to run rather than run without the user's rules.
var errPolicyUnreadable = errors.New("detection rules could not be read")

// onceKey asks its provider once, so the vault and the policy file are opened
// with one Keychain read.
type onceKey struct {
	inner keyProvider
	key   []byte
	err   error
	done  bool
}

func (k *onceKey) Key() ([]byte, error) {
	if !k.done {
		k.key, k.err = k.inner.Key()
		k.done = k.err == nil
	}
	return k.key, k.err
}

// openVault opens the vault; called with mu held. A key is only created when
// there is no vault file yet (or on reset), so a missing key never silently
// orphans existing mappings.
func (a *App) openVault(reset bool) {
	a.vault, a.openErr, a.errKind = nil, nil, ""
	a.keys, a.policy, a.policyOK = nil, nil, true
	_, statErr := os.Stat(a.vaultPath())
	fresh := errors.Is(statErr, os.ErrNotExist)
	kp := &onceKey{inner: newKeyProvider(a.dataDir, fresh || reset)}
	v, err := vault.Open(a.vaultPath(), kp)
	switch {
	case err == nil:
		a.vault, a.keys = v, kp
		a.openPolicy()
	case errors.Is(err, vault.ErrUndecryptable), isKeyMissing(err):
		a.openErr, a.errKind = err, "undecryptable"
	default:
		a.openErr, a.errKind = err, "keychain"
	}
}

// openPolicy opens policy.bin with the vault's key; called with mu held and the
// vault open. A file that cannot be read is left as it is and masking refuses
// to run until the user resets it: starting over would silently drop the
// user's "always mask" words.
func (a *App) openPolicy() {
	p, err := policy.Open(a.policyPath(), a.keys)
	if err != nil {
		a.policy, a.policyOK = nil, false
		return
	}
	a.policy, a.policyOK = p, true
}

// ---- status ---------------------------------------------------------------

type Status struct {
	Ready      bool   `json:"ready"`
	Error      string `json:"error"`
	ErrorKind  string `json:"errorKind"` // keychain, undecryptable
	Count      int    `json:"count"`
	Limit      int    `json:"limit"`
	DataDir    string `json:"dataDir"`
	KeyStorage string `json:"keyStorage"`
	Version    string `json:"version"`
	DevMode    bool   `json:"devMode"`
	Language   string `json:"language"` // the UI language in use: "en" or "zh"
	// PolicyError is "" or a fixed description when the detection rules file
	// could not be read; masking is refused until ResetPolicy.
	PolicyError string `json:"policyError"`
}

func (a *App) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := Status{DataDir: a.dataDir, KeyStorage: keyStorageName(), Version: version, DevMode: devMode, Language: a.uiLanguage()}
	if a.vault == nil {
		s.ErrorKind = a.errKind
		if a.openErr != nil {
			s.Error = a.openErr.Error()
		}
		return s
	}
	s.Ready, s.Count, s.Limit = true, a.vault.Len(), a.vault.Limit()
	if !a.policyOK {
		s.PolicyError = errPolicyUnreadable.Error()
	}
	return s
}

// RetryOpen tries to open the vault again (after the user allowed Keychain access).
func (a *App) RetryOpen() Status {
	a.mu.Lock()
	a.openVault(false)
	a.mu.Unlock()
	_ = a.statsStore()
	go a.resumeProxy() // it needs the rules, which need the vault's key
	return a.Status()
}

// ResetVault moves an unreadable vault file aside and starts a new vault with
// a new key. The old file is kept, renamed, in case the old key comes back.
func (a *App) ResetVault() (Status, error) {
	a.mu.Lock()
	if _, err := os.Stat(a.vaultPath()); err == nil {
		if _, err := vault.MoveAside(a.vaultPath()); err != nil {
			a.mu.Unlock()
			return a.Status(), errors.New("couldn't move the unreadable vault aside")
		}
	}
	// the detection rules are encrypted with the key that is about to go
	if _, err := os.Stat(a.policyPath()); err == nil {
		if _, err := policy.MoveAside(a.policyPath()); err != nil {
			a.mu.Unlock()
			return a.Status(), errors.New("couldn't move the unreadable detection rules aside")
		}
	}
	if err := resetKey(a.dataDir); err != nil {
		a.mu.Unlock()
		return a.Status(), err
	}
	a.openVault(true)
	a.pending = map[string]string{}
	a.mu.Unlock()
	// the rules were set aside with the old key: a running proxy takes the
	// new ones, a proxy left on but not running may start now
	a.requestProxyRestart()
	go a.resumeProxy()
	return a.Status(), nil
}

// ---- unreadable old files -------------------------------------------------

// UnreadableFile is an old vault or rules file that ResetVault or ResetPolicy
// moved aside because it could not be opened.
type UnreadableFile struct {
	Name    string    `json:"name"` // the file name only, never a path
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// unreadable lists the regular files in the data folder that were set aside;
// called with mu held. Directories and symbolic links are never included.
func (a *App) unreadable() ([]string, []UnreadableFile) {
	var paths []string
	var files []UnreadableFile
	// ReadDir and a prefix test rather than filepath.Glob: the data folder's own
	// path may contain characters Glob treats as patterns.
	entries, err := os.ReadDir(a.dataDir)
	if err != nil {
		return nil, nil
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "vault.bin.unreadable-") && !strings.HasPrefix(name, "policy.bin.unreadable-") {
			continue
		}
		fi, err := os.Lstat(filepath.Join(a.dataDir, name))
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		paths = append(paths, filepath.Join(a.dataDir, name))
		files = append(files, UnreadableFile{Name: name, Size: fi.Size(), ModTime: fi.ModTime()})
	}
	return paths, files
}

// ListUnreadable lists the old files that were set aside because they could
// not be read. Nothing else in the data folder is looked at.
func (a *App) ListUnreadable() ([]UnreadableFile, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dataDir == "" {
		return nil, nil
	}
	_, files := a.unreadable()
	return files, nil
}

// DeleteUnreadable deletes exactly the files ListUnreadable shows and returns
// how many went. It takes no path or name from the UI. Files already deleted
// stay deleted if a later one fails.
func (a *App) DeleteUnreadable() (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.dataDir == "" {
		return 0, nil
	}
	paths, _ := a.unreadable()
	n, failed := 0, false
	for _, p := range paths {
		if err := os.Remove(p); err != nil {
			failed = true
			continue
		}
		n++
	}
	if failed {
		return n, errors.New("couldn't delete some of the unreadable files")
	}
	return n, nil
}

// ---- masking --------------------------------------------------------------

// mappings is the vault with this window's uncommitted placeholders over it.
type mappings struct {
	v       *vault.Vault
	pending map[string]string
	byP     map[string]string
}

func (m mappings) PlaceholderFor(value string) (string, bool) {
	if p, ok := m.v.PlaceholderFor(value); ok {
		return p, true
	}
	p, ok := m.pending[value]
	return p, ok
}

func (m mappings) ValueOf(p string) (string, bool) {
	if v, ok := m.v.ValueOf(p); ok {
		return v, true
	}
	v, ok := m.byP[p]
	return v, ok
}

func (m mappings) PlaceholderByID(id string) (string, bool) {
	if p, ok := m.v.PlaceholderByID(id); ok {
		return p, true
	}
	for p := range m.byP {
		if len(p) > len(id) && p[len(p)-len(id):] == id {
			return p, true
		}
	}
	return "", false
}

// run analyzes text under the current policy and the vault; it changes nothing.
func (a *App) run(text string, ignore, include []string) (*engine.Analysis, error) {
	if a.vault == nil {
		return nil, errors.New("the vault is not available")
	}
	if a.policy == nil {
		return nil, errPolicyUnreadable
	}
	cfg := a.policy.Get()
	byP := make(map[string]string, len(a.pending))
	for v, p := range a.pending {
		byP[p] = v
	}
	var known []engine.Known
	for _, k := range a.vault.Known() {
		known = append(known, engine.Known{Value: k.Value, Placeholder: k.Placeholder, Kind: k.Kind})
	}
	res, err := engine.Analyze(text, engine.Options{Ignore: ignore, Include: include, Known: known, Policy: &cfg},
		mappings{v: a.vault, pending: a.pending, byP: byP})
	if err != nil {
		return nil, err
	}
	for i := range res.Items {
		it := &res.Items[i]
		if it.Selected {
			// "new" means: not in the vault yet (a preview's placeholder is
			// remembered, but saved only on copy)
			_, inVault := a.vault.ValueOf(it.Placeholder)
			it.New = !inVault
		}
	}
	return res, nil
}

func (a *App) analyze(text string, ignore, include []string) (*engine.Analysis, error) {
	res, err := a.run(text, ignore, include)
	if err != nil {
		return nil, err
	}
	for _, it := range res.Items {
		if it.Selected && it.New {
			a.pending[it.Value] = it.Placeholder
		}
	}
	if len(a.pending) > 2000 {
		a.pending = map[string]string{}
	}
	return res, nil
}

// Analyze previews masking; nothing is stored.
func (a *App) Analyze(text string, ignore, include []string) (*engine.Analysis, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.analyze(text, ignore, include)
}

// Preview masks text under the current rules for the settings page's "try it":
// it remembers no placeholder and writes nothing, so what is typed there leaves
// no trace.
func (a *App) Preview(text string) (*engine.Analysis, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.run(text, nil, nil)
}

type CopyMaskedResult struct {
	Analysis *engine.Analysis `json:"analysis"`
	Masked   int              `json:"masked"`
	Added    int              `json:"added"`
	Reused   int              `json:"reused"`
	Evicted  []vault.Summary  `json:"evicted"`
	Count    int              `json:"count"`
}

// CopyMasked masks text, saves the new mappings, and only then puts the masked
// text on the clipboard. If any step fails, nothing is copied.
func (a *App) CopyMasked(text string, ignore, include []string) (*CopyMaskedResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	res, err := a.analyze(text, ignore, include)
	if err != nil {
		return nil, err
	}
	var add []vault.New
	var reuse []string
	n := 0
	for _, it := range res.Items {
		if !it.Selected {
			continue
		}
		n++
		if _, ok := a.vault.ValueOf(it.Placeholder); ok {
			reuse = append(reuse, it.Placeholder)
			continue
		}
		add = append(add, vault.New{Placeholder: it.Placeholder, Value: it.Value, Kind: it.Kind, Field: it.Field, Hint: it.Hint})
	}
	cr, err := a.vault.Commit(add, reuse)
	if err != nil {
		return nil, errors.New("couldn't save the mappings, so nothing was copied")
	}
	for _, x := range add {
		delete(a.pending, x.Value)
	}
	for i := range res.Items {
		res.Items[i].New = false // saved now
	}
	if _, err := clipboardSet(res.Output, false); err != nil {
		return nil, err
	}
	a.cancelClipboardClear() // the clipboard no longer holds a restored secret
	return &CopyMaskedResult{Analysis: res, Masked: n, Added: cr.Added, Reused: cr.Reused, Evicted: cr.Evicted, Count: a.vault.Len()}, nil
}

// Discard forgets uncommitted placeholders (the user cleared the input).
func (a *App) Discard() {
	a.mu.Lock()
	a.pending = map[string]string{}
	a.lastRestore = nil
	a.mu.Unlock()
}

// ---- restoring ------------------------------------------------------------

// RestoreView is a restore result without the restored values: the UI shows
// where values go back and asks for them only when the user reveals them.
type RestoreView struct {
	Segments []engine.RestoreSegment `json:"segments"`
	Restored []RestoredInfo          `json:"restored"`
	Problems []engine.Problem        `json:"problems"`
	Length   int                     `json:"length"`
}

type RestoredInfo struct {
	engine.Restored
	Field string `json:"field"`
	Hint  string `json:"hint"`
}

func (a *App) Restore(text string) (*RestoreView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return nil, errors.New("the vault is not available")
	}
	r := engine.Restore(text, a.vault)
	a.lastRestore = &r
	info := map[string]vault.Summary{}
	for _, s := range a.vault.List() {
		info[s.Placeholder] = s
	}
	view := &RestoreView{Problems: r.Problems, Length: len(r.Output)}
	for _, x := range r.Restored {
		s := info[x.Placeholder]
		view.Restored = append(view.Restored, RestoredInfo{Restored: x, Field: s.Field, Hint: s.Hint})
	}
	for _, seg := range r.Segments {
		if seg.Kind == "restored" {
			seg.Text = "" // the value stays in Go until revealed or copied
		}
		view.Segments = append(view.Segments, seg)
	}
	return view, nil
}

// RevealRestored returns the values of the last restore, by placeholder.
func (a *App) RevealRestored() (map[string]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lastRestore == nil {
		return nil, errors.New("nothing to reveal")
	}
	out := map[string]string{}
	for _, seg := range a.lastRestore.Segments {
		if seg.Kind == "restored" {
			out[a.lastRestore.Restored[seg.Ref].Placeholder] = seg.Text
		}
	}
	return out, nil
}

type CopyRestoredResult struct {
	Restored     int `json:"restored"`
	ClearSeconds int `json:"clearSeconds"`
}

// CopyRestored restores text and copies it, marked concealed so clipboard
// managers skip it, and clears it after the configured delay unless the user
// copied something else meanwhile.
func (a *App) CopyRestored(text string) (*CopyRestoredResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return nil, errors.New("the vault is not available")
	}
	r := engine.Restore(text, a.vault)
	n, err := clipboardSet(r.Output, true)
	if err != nil {
		return nil, err
	}
	total := 0
	for _, x := range r.Restored {
		total += x.Count
	}
	a.cancelClipboardClear()
	secs := a.settings.ClipboardClearSeconds
	if total > 0 && secs > 0 {
		a.clipCount = n
		a.clipUntil = time.Now().Add(time.Duration(secs) * time.Second)
		a.clipTimer = time.AfterFunc(time.Duration(secs)*time.Second, func() {
			a.mu.Lock()
			defer a.mu.Unlock()
			if clipboardClearIf(a.clipCount) && a.ctx != nil {
				runtime.EventsEmit(a.ctx, "clipboard:cleared")
			}
			a.clipTimer = nil
		})
	} else {
		secs = 0
	}
	return &CopyRestoredResult{Restored: total, ClearSeconds: secs}, nil
}

func (a *App) cancelClipboardClear() {
	if a.clipTimer != nil {
		a.clipTimer.Stop()
		a.clipTimer = nil
	}
}

// ---- vault ----------------------------------------------------------------

func (a *App) ListVault() ([]vault.Summary, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return nil, errors.New("the vault is not available")
	}
	return a.vault.List(), nil
}

func (a *App) DeleteMappings(placeholders []string) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return 0, errors.New("the vault is not available")
	}
	n, err := a.vault.Delete(placeholders...)
	if err != nil {
		return 0, errors.New("couldn't delete the mappings")
	}
	return n, nil
}

func (a *App) ClearVault() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return errors.New("the vault is not available")
	}
	if err := a.vault.Clear(); err != nil {
		return errors.New("couldn't clear the vault")
	}
	a.pending = map[string]string{}
	return nil
}

func (a *App) SetLimit(n int) ([]vault.Summary, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return nil, errors.New("the vault is not available")
	}
	return a.vault.SetLimit(n)
}

// ---- detection rules ------------------------------------------------------

// GetPolicy returns the current detection rules.
func (a *App) GetPolicy() (policy.Config, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return policy.Config{}, errors.New("the vault is not available")
	}
	if a.policy == nil {
		return policy.Config{}, errPolicyUnreadable
	}
	return a.policy.Get(), nil
}

// SetPolicy cleans up, checks and saves the rules, then returns what was
// saved. If anything fails nothing changes. A running local proxy is
// restarted in the background with the saved rules.
func (a *App) SetPolicy(c policy.Config) (policy.Config, error) {
	saved, err := a.setPolicy(c)
	if err == nil {
		a.requestProxyRestart()
	}
	return saved, err
}

func (a *App) setPolicy(c policy.Config) (policy.Config, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return policy.Config{}, errors.New("the vault is not available")
	}
	if a.policy == nil {
		return policy.Config{}, errPolicyUnreadable
	}
	n := c.Normalize()
	if err := n.Validate(); err != nil {
		return policy.Config{}, err // fixed text, never the user's words
	}
	if err := a.policy.Save(n); err != nil {
		return policy.Config{}, errors.New("couldn't save the detection rules")
	}
	return a.policy.Get(), nil
}

// ResetPolicy moves an unreadable policy.bin aside (kept, renamed) and starts
// again from the defaults.
func (a *App) ResetPolicy() (policy.Config, error) {
	saved, err := a.resetPolicy()
	if err == nil {
		a.requestProxyRestart()
		go a.resumeProxy() // a proxy left on could not start without rules
	}
	return saved, err
}

func (a *App) resetPolicy() (policy.Config, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return policy.Config{}, errors.New("the vault is not available")
	}
	if _, err := os.Stat(a.policyPath()); err == nil {
		if _, err := policy.MoveAside(a.policyPath()); err != nil {
			return policy.Config{}, errors.New("couldn't move the unreadable detection rules aside")
		}
	}
	p, err := policy.Open(a.policyPath(), a.keys)
	if err != nil {
		return policy.Config{}, errPolicyUnreadable
	}
	if err := p.Save(policy.Default()); err != nil {
		return policy.Config{}, errors.New("couldn't save the detection rules")
	}
	a.policy, a.policyOK = p, true
	return p.Get(), nil
}

// ---- settings and clipboard -----------------------------------------------

func (a *App) GetSettings() Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.settings
}

// SetSettings saves the clipboard delay; the language is set with SetLanguage.
func (a *App) SetSettings(s Settings) (Settings, error) {
	if s.ClipboardClearSeconds < 0 || s.ClipboardClearSeconds > 3600 {
		return Settings{}, errors.New("invalid clipboard delay")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.settings.ClipboardClearSeconds = s.ClipboardClearSeconds
	a.saveSettings()
	return a.settings, nil
}

// saveSettings writes settings.json; called with mu held.
func (a *App) saveSettings() {
	b, _ := json.MarshalIndent(a.settings, "", "  ")
	if err := os.MkdirAll(a.dataDir, 0o700); err == nil {
		_ = os.WriteFile(filepath.Join(a.dataDir, "settings.json"), b, 0o600)
	}
}

func (a *App) loadSettings() {
	b, err := os.ReadFile(filepath.Join(a.dataDir, "settings.json"))
	if err != nil {
		return
	}
	var s Settings
	if json.Unmarshal(b, &s) == nil && s.ClipboardClearSeconds >= 0 && s.ClipboardClearSeconds <= 3600 {
		if !validLanguage(s.Language) {
			s.Language = ""
		}
		if s.ProxyPort != 0 && (s.ProxyPort < minProxyPort || s.ProxyPort > maxProxyPort) {
			s.ProxyPort = 0
		}
		a.settings = s
	}
}

// ReadClipboard returns the clipboard's text, for the Paste buttons.
func (a *App) ReadClipboard() string { return clipboardGet() }

// CopyText copies a non-secret string (a placeholder name).
func (a *App) CopyText(s string) error {
	_, err := clipboardSet(s, false)
	return err
}
