package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProxyStatsPersistAndReset(t *testing.T) {
	_, upURL := mockUpstream(t)
	dir := t.TempDir()

	a := proxyApp(t, dir, upURL, kekA)
	a.settings.ProxyPort = freePort(t)
	t.Cleanup(a.closeStats)
	st := a.StartProxy()
	if !st.Running {
		t.Fatalf("proxy failed to start: %+v", st)
	}
	body := fmt.Sprintf(`{"model":"claude-sonnet-4-6","max_tokens":10,"messages":[{"role":"user","content":"password=%s"}]}`, proxySecret)
	req, _ := http.NewRequest(http.MethodPost, "http://"+st.Address+"/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", proxyClientKey)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("proxy returned %d", res.StatusCode)
	}

	h, err := a.ProxyStatsHistory("today")
	if err != nil {
		t.Fatal(err)
	}
	if !h.Available || h.Totals.Requests != 1 || h.Totals.Forwarded != 1 || h.Totals.Masked["PASSWORD"] != 1 || h.Totals.Restored != 1 {
		t.Fatalf("unexpected today history: %+v", h)
	}
	a.shutdownProxy()
	a.closeStats()

	// Confirm raw stats.db contains no secret or client key.
	raw, err := os.ReadFile(filepath.Join(dir, statsDBFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), proxySecret) || strings.Contains(string(raw), proxyClientKey) {
		t.Fatal("stats.db leaked secret or client key")
	}

	// Reopen a fresh App on the same dataDir: counts must persist.
	a2 := proxyApp(t, dir, upURL, kekA)
	a2.settings.ProxyPort = freePort(t)
	t.Cleanup(a2.closeStats)
	w7, err := a2.ProxyStatsHistory("7d")
	if err != nil {
		t.Fatal(err)
	}
	if !w7.Available || w7.Totals.Requests != 1 || len(w7.Daily) != 7 {
		t.Fatalf("unexpected persisted 7d history: %+v", w7)
	}
	all, err := a2.ProxyStatsHistory("all")
	if err != nil {
		t.Fatal(err)
	}
	if all.Totals.Requests != 1 {
		t.Fatalf("unexpected persisted all history: %+v", all)
	}
	if err := a2.ResetProxyStats(); err != nil {
		t.Fatal(err)
	}
	after, err := a2.ProxyStatsHistory("all")
	if err != nil {
		t.Fatal(err)
	}
	if after.Totals.Requests != 0 || len(after.Daily) != 0 {
		t.Fatalf("expected reset history, got %+v", after)
	}
}

func TestCorruptStatsDBFailsOpen(t *testing.T) {
	_, upURL := mockUpstream(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, statsDBFile), []byte("corrupt garbage"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := proxyApp(t, dir, upURL, kekA)
	a.settings.ProxyPort = freePort(t)
	t.Cleanup(a.closeStats)
	st := a.StartProxy()
	if !st.Running {
		t.Fatalf("proxy must start even when stats.db is corrupt: %+v", st)
	}
	body := fmt.Sprintf(`{"model":"claude-sonnet-4-6","max_tokens":10,"messages":[{"role":"user","content":"password=%s"}]}`, proxySecret)
	req, _ := http.NewRequest(http.MethodPost, "http://"+st.Address+"/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", proxyClientKey)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("proxy request failed despite fail-open stats: %d", res.StatusCode)
	}
	h, err := a.ProxyStatsHistory("today")
	if err != nil {
		t.Fatal(err)
	}
	if h.Available {
		t.Fatalf("expected Available=false for corrupt stats.db, got %+v", h)
	}
}
