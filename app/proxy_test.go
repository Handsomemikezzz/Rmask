package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"rmask/core/engine"
	"rmask/core/vault"
	"rmask/local"
)

// Synthetic fixtures: none of these is a real secret or credential.
const (
	proxySecret    = "Zq7-synthetic-Secret-91x"
	proxyClientKey = "sk-client-credential-fixture-0001"
	proxyWord      = "ProjectNebulaFixture"
)

// staticKEK stands in for the Keychain item: tests never touch the real one.
type staticKEK []byte

func (k staticKEK) KEK(bool) ([]byte, error) { return bytes.Clone(k), nil } // the caller clears the copy

type failingKEK struct{}

func (failingKEK) KEK(bool) ([]byte, error) { return nil, errors.New("keychain refused") }

var kekA = staticKEK(bytes.Repeat([]byte{2}, 32))

// echoAPI is a mock Anthropic API: it records each masked request and
// answers with the request's text, placeholders and all.
type echoAPI struct {
	mu     sync.Mutex
	bodies []string
	keys   []string
}

func (u *echoAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(body, &req)
	u.mu.Lock()
	u.bodies = append(u.bodies, string(body))
	u.keys = append(u.keys, r.Header.Get("X-Api-Key"))
	u.mu.Unlock()
	text := ""
	if len(req.Messages) > 0 {
		text = req.Messages[0].Content
	}
	out, _ := json.Marshal(text)
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"content":[{"type":"text","text":%s}]}`, out)
}

func (u *echoAPI) last(t *testing.T) (body, key string) {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.bodies) == 0 {
		t.Fatal("the upstream was not called")
	}
	return u.bodies[len(u.bodies)-1], u.keys[len(u.keys)-1]
}

// proxyApp is an app over dir with a static vault key and a static KEK whose
// proxy sends to upstream. Settings are read from dir, as at launch.
func proxyApp(t *testing.T, dir, upstream string, kek local.KeyProvider) *App {
	t.Helper()
	key := vault.StaticKey(bytes.Repeat([]byte{1}, 32))
	v, err := vault.Open(filepath.Join(dir, "vault.bin"), key)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.dataDir = dir
	a.loadSettings()
	a.vault, a.keys = v, key
	a.openPolicy()
	a.proxy.keys = func(string) local.KeyProvider { return kek }
	a.proxy.anthropic, a.proxy.openai = upstream, upstream
	t.Cleanup(a.shutdownProxy)
	return a
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func mockUpstream(t *testing.T) (*echoAPI, string) {
	t.Helper()
	u := &echoAPI{}
	s := httptest.NewServer(u)
	t.Cleanup(s.Close)
	return u, s.URL
}

var directClient = &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 10 * time.Second}

// ask sends one Anthropic Messages request through the proxy and returns the
// restored reply text.
func ask(t *testing.T, address, text string) string {
	t.Helper()
	content, _ := json.Marshal(text)
	body := `{"model":"claude-sonnet-4-6","max_tokens":10,"messages":[{"role":"user","content":` + string(content) + `}]}`
	req, err := http.NewRequest(http.MethodPost, "http://"+address+"/v1/messages", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", proxyClientKey)
	res, err := directClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 {
		t.Fatalf("proxy answered %d: %s", res.StatusCode, out)
	}
	var reply struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(out, &reply); err != nil || len(reply.Content) == 0 {
		t.Fatalf("unreadable reply: %s", out)
	}
	return reply.Content[0].Text
}

func mustRun(t *testing.T, st ProxyStatus) {
	t.Helper()
	if !st.Running || st.Error != "" || st.Address == "" {
		t.Fatalf("the proxy is not running: %+v", st)
	}
}

// waitRestart waits until a requested restart has been carried out.
func waitRestart(t *testing.T, a *App) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		a.proxy.op.Lock()
		pending := a.proxy.restart.Load()
		a.proxy.op.Unlock()
		if !pending {
			return
		}
	}
	t.Fatal("the restart did not happen")
}

func TestProxyMasksRestoresAndStops(t *testing.T) {
	up, url := mockUpstream(t)
	dir := t.TempDir()
	a := proxyApp(t, dir, url, kekA)
	port := freePort(t)
	if _, err := a.SetProxyPort(port); err != nil {
		t.Fatal(err)
	}
	if st := a.ProxyStatus(); st.Running || st.Enabled {
		t.Fatalf("the proxy is on by default: %+v", st)
	}
	st := a.StartProxy()
	mustRun(t, st)
	if st.Address != fmt.Sprintf("127.0.0.1:%d", port) || !st.Enabled {
		t.Fatalf("status: %+v", st)
	}

	got := ask(t, st.Address, "password: "+proxySecret)
	body, key := up.last(t)
	if strings.Contains(body, proxySecret) || len(engine.FindPlaceholders(body)) != 1 {
		t.Fatalf("the upstream did not get a masked request: %s", body)
	}
	if key != proxyClientKey {
		t.Fatal("the client's own API key was not passed through")
	}
	if got != "password: "+proxySecret {
		t.Fatalf("the reply was not restored: %q", got)
	}
	// the proxy's data is in <dataDir>/local, apart from the app's vault
	for _, name := range []string{"keys.json", "mappings.journal"} {
		if _, err := os.Stat(filepath.Join(dir, proxyDirName, name)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	s := a.ProxyStatus().Stats
	if s.Requests != 1 || s.Forwarded != 1 || s.Restored != 1 || len(s.Masked) == 0 {
		t.Fatalf("counters: %+v", s)
	}
	b, _ := json.Marshal(a.ProxyStatus())
	if bytes.Contains(b, []byte(proxySecret)) || bytes.Contains(b, []byte(proxyClientKey)) || bytes.Contains(b, []byte("RMASK_")) {
		t.Fatalf("the status holds a value: %s", b)
	}
	if env := a.ProxyEnv(); env != fmt.Sprintf("export ANTHROPIC_BASE_URL=http://127.0.0.1:%d\nexport OPENAI_BASE_URL=http://127.0.0.1:%d/v1\n", port, port) {
		t.Fatalf("env: %q", env)
	}

	st = a.StopProxy()
	if st.Running || st.Enabled || st.Error != "" || st.Stats.Requests != 1 {
		t.Fatalf("after stop: %+v", st)
	}
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second); err == nil {
		c.Close()
		t.Fatal("the port is still open after stop")
	}
}

func TestProxyRestartsWhenRulesChange(t *testing.T) {
	up, url := mockUpstream(t)
	a := proxyApp(t, t.TempDir(), url, kekA)
	if _, err := a.SetProxyPort(freePort(t)); err != nil {
		t.Fatal(err)
	}
	st := a.StartProxy()
	mustRun(t, st)
	ask(t, st.Address, "codename "+proxyWord)
	if body, _ := up.last(t); !strings.Contains(body, proxyWord) {
		t.Fatal("the word was masked before it was a rule")
	}
	before := a.proxy.svc

	cfg, err := a.GetPolicy()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Terms = append(cfg.Terms, proxyWord)
	if _, err := a.SetPolicy(cfg); err != nil {
		t.Fatal(err)
	}
	waitRestart(t, a)
	st = a.ProxyStatus()
	mustRun(t, st)
	if a.proxy.svc == before {
		t.Fatal("the service was not restarted")
	}
	if got := ask(t, st.Address, "codename "+proxyWord); got != "codename "+proxyWord {
		t.Fatalf("not restored: %q", got)
	}
	if body, _ := up.last(t); strings.Contains(body, proxyWord) {
		t.Fatal("the new rule does not apply to the proxy")
	}
	if st.Stats.Requests != 1 { // counters survive the restart (the 2nd request came after this status)
		t.Fatalf("counters after restart: %+v", st.Stats)
	}

	// rules the proxy refuses (an allowed value that is a credential) stop
	// it, with a code; they are not applied by keeping the old service
	cfg.Allow = append(cfg.Allow, "sk-proj-Qm7vT2xLk9RbW4nZpE6sJc8YhD3fGa5uKiN1oVr0")
	if _, err := a.SetPolicy(cfg); err != nil {
		t.Fatal(err)
	}
	waitRestart(t, a)
	if st := a.ProxyStatus(); st.Running || st.Error != proxyErrPolicyRejected || !st.Enabled {
		t.Fatalf("after refused rules: %+v", st)
	}
}

func TestProxyPortInUse(t *testing.T) {
	_, url := mockUpstream(t)
	dir := t.TempDir()
	a := proxyApp(t, dir, url, kekA)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if _, err := a.SetProxyPort(taken.Addr().(*net.TCPAddr).Port); err != nil {
		t.Fatal(err)
	}
	st := a.StartProxy()
	if st.Running || st.Error != proxyErrPortInUse || st.Enabled {
		t.Fatalf("status: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(dir, proxyDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the proxy's data folder was touched: %v", err)
	}
	// another port clears the error and starts
	if _, err := a.SetProxyPort(freePort(t)); err != nil {
		t.Fatal(err)
	}
	if st := a.ProxyStatus(); st.Error != "" {
		t.Fatalf("stale error: %+v", st)
	}
	mustRun(t, a.StartProxy())
	// a running proxy moved onto a taken port stops and says so
	st, err = a.SetProxyPort(taken.Addr().(*net.TCPAddr).Port)
	if err != nil || st.Running || st.Error != proxyErrPortInUse {
		t.Fatalf("move to a taken port: %+v, %v", st, err)
	}
	for _, bad := range []int{0, 80, 70000} {
		if _, err := a.SetProxyPort(bad); err == nil {
			t.Fatalf("port %d accepted", bad)
		}
	}
}

func TestProxyKeyFailuresLeaveFilesAlone(t *testing.T) {
	_, url := mockUpstream(t)
	dir := t.TempDir()
	a := proxyApp(t, dir, url, kekA)
	if _, err := a.SetProxyPort(freePort(t)); err != nil {
		t.Fatal(err)
	}
	mustRun(t, a.StartProxy())
	a.shutdownProxy()
	keysPath := filepath.Join(dir, proxyDirName, "keys.json")
	before, err := os.ReadFile(keysPath)
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		kek  local.KeyProvider
		code string
	}{
		{failingKEK{}, proxyErrKeyUnavailable},                        // the Keychain refused
		{staticKEK(bytes.Repeat([]byte{3}, 32)), proxyErrKeyMaterial}, // another key
	} {
		a.proxy.keys = func(string) local.KeyProvider { return c.kek }
		if st := a.StartProxy(); st.Running || st.Error != c.code {
			t.Fatalf("want %s: %+v", c.code, st)
		}
		if after, _ := os.ReadFile(keysPath); !bytes.Equal(before, after) {
			t.Fatal("the key material was changed")
		}
	}

	// key material gone while mappings exist: refused, not replaced
	if err := os.Remove(keysPath); err != nil {
		t.Fatal(err)
	}
	a.proxy.keys = func(string) local.KeyProvider { return kekA }
	if st := a.StartProxy(); st.Running || st.Error != proxyErrKeyMissing {
		t.Fatalf("want key_missing: %+v", st)
	}
	if _, err := os.Stat(keysPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("new key material was made over existing mappings")
	}
}

func TestProxyNeedsReadableRules(t *testing.T) {
	_, url := mockUpstream(t)
	dir := t.TempDir()
	a := proxyApp(t, dir, url, kekA)
	if _, err := a.SetProxyPort(freePort(t)); err != nil {
		t.Fatal(err)
	}
	a.policy, a.policyOK = nil, false // as when policy.bin cannot be read
	if st := a.StartProxy(); st.Running || st.Error != proxyErrPolicyUnavailable {
		t.Fatalf("status: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(dir, proxyDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the proxy's data folder was touched")
	}
}

// The on/off choice and the port survive a restart of the app; quitting
// stops the proxy without changing the choice.
func TestProxyChoiceSurvivesRestart(t *testing.T) {
	_, url := mockUpstream(t)
	dir := t.TempDir()
	port := freePort(t)
	a := proxyApp(t, dir, url, kekA)
	if _, err := a.SetProxyPort(port); err != nil {
		t.Fatal(err)
	}
	mustRun(t, a.StartProxy())
	a.shutdownProxy() // the app quits

	b := proxyApp(t, dir, url, kekA)
	if st := b.ProxyStatus(); !st.Enabled || st.Running || st.Port != port {
		t.Fatalf("after relaunch, before resume: %+v", st)
	}
	b.resumeProxy()
	st := b.ProxyStatus()
	mustRun(t, st)
	if st.Address != fmt.Sprintf("127.0.0.1:%d", port) {
		t.Fatalf("address: %s", st.Address)
	}
	b.StopProxy()

	c := proxyApp(t, dir, url, kekA)
	c.resumeProxy()
	if st := c.ProxyStatus(); st.Enabled || st.Running || st.Port != port {
		t.Fatalf("after turning it off: %+v", st)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
	var saved map[string]any
	if err := json.Unmarshal(raw, &saved); err != nil || saved["proxyPort"] != float64(port) || saved["proxyEnabled"] != false {
		t.Fatalf("settings.json: %s", raw)
	}
}

func TestBadProxyPortInSettingsFallsBack(t *testing.T) {
	a := NewApp()
	a.dataDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(a.dataDir, "settings.json"), []byte(`{"clipboardClearSeconds":30,"proxyPort":22}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a.loadSettings()
	if a.settings.ClipboardClearSeconds != 30 || a.ProxyStatus().Port != defaultProxyPort {
		t.Fatalf("settings: %+v", a.settings)
	}
}
