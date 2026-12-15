package config

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"rmask/gateway/internal/authn"
	"rmask/gateway/internal/authz"
	"rmask/gateway/internal/keys"
	"rmask/gateway/internal/known"
	"rmask/gateway/internal/store"
)

func fixture(t *testing.T) string {
	t.Helper()
	raw := []byte("01234567890123456789012345678901")
	t.Setenv("RMASK_CFG_TEST_KEK", string(raw))
	t.Setenv("RMASK_CFG_TEST_UPSTREAM", "synthetic-upstream-key")
	provider, err := keys.NewLocalKeyProvider(raw)
	if err != nil {
		t.Fatal(err)
	}
	wrap := func(aad []byte) string {
		out, err := provider.Wrap(context.Background(), raw, aad)
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(out)
	}
	hashed := authn.HashKey("virtual-test-key")
	return fmt.Sprintf(`kek:
  env: RMASK_CFG_TEST_KEK
redis:
  addr: 127.0.0.1:6379
tenants:
  - id: sample
    keys:
      wrapped_hmac_root: %s
      wrapped_deks:
        1: %s
    upstreams:
      - id: primary
        url: https://example.test
        protocol: openai-chat
        credential_env: RMASK_CFG_TEST_UPSTREAM
    virtual_keys:
      - key_id: first
        hash: %s
        principal_id: person@example.test
        roles: [ci-bot]
    restore:
      rules:
        - match: { role: ci-bot }
          action: masked
        - match: { tool: [web_fetch, send_email] }
          where: tool_args
          action: masked
`, wrap(keys.RootAAD("sample")), wrap(keys.DEKAAD("sample", 1)), hex.EncodeToString(hashed[:]))
}
func TestDefaultConfiguration(t *testing.T) {
	cfg, err := Load(context.Background(), strings.NewReader(fixture(t)))
	if err != nil {
		t.Fatal(err)
	}
	x := cfg.Tenants["sample"]
	if x.OnUnscannedMedia != AllowWithAudit || x.RemaskRestoredShortValues || x.Retention != store.DefaultRetention() ||
		cfg.Known != known.DefaultOptions() || x.Limits.RequestBytes == 0 || x.Policy == nil || x.Keys == nil {
		t.Fatal("static configuration defaults not applied")
	}
	if x.Restore.Decide(authz.RestoreQuery{Position: authz.PositionText, Principal: authn.Principal{Roles: []string{"ci-bot"}}}) != authz.ActionMasked {
		t.Fatal("static roles did not affect restore authorization")
	}
}
func TestRejectCredentialDowngradesAndUnknownConfig(t *testing.T) {
	original := fixture(t)
	for _, action := range []string{"suggest", "off"} {
		data := original + "    policy:\n      kinds: { PASSWORD: " + action + " }\n"
		if _, err := Load(context.Background(), strings.NewReader(data)); err != ErrCredentialPolicy {
			t.Fatalf("%s: %v", action, err)
		}
	}
	token := "ghp_" + strings.Repeat("Aa1", 12)
	data := original + "    policy:\n      allow: [" + token + "]\n"
	if _, err := Load(context.Background(), strings.NewReader(data)); err != ErrCredentialPolicy {
		t.Fatalf("credential Allow did not fail: %v", err)
	}
	for _, suffix := range []string{"    unrecognized: true\n", "    ttl: -1s\n", "    on_unscanned_media: permit\n", "---\n{}\n"} {
		if _, err := Load(context.Background(), strings.NewReader(original+suffix)); err == nil {
			t.Fatal("accepted invalid static config")
		}
	}
}

func TestJSONConfigurationAndOverrides(t *testing.T) {
	original := fixture(t)
	var payload map[string]any
	if err := yaml.Unmarshal([]byte(original), &payload); err != nil {
		t.Fatal(err)
	}
	tenant := payload["tenants"].([]any)[0].(map[string]any)
	keySpec := tenant["keys"].(map[string]any)
	deks := make(map[string]any)
	for version, wrap := range keySpec["wrapped_deks"].(map[any]any) {
		deks[fmt.Sprint(version)] = wrap
	}
	keySpec["wrapped_deks"] = deks
	tenant["capacity"] = 17
	tenant["ttl"] = "5m"
	tenant["on_unscanned_media"] = "reject"
	tenant["remask_restored_short_values"] = true
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Load(context.Background(), strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	got := out.Tenants["sample"]
	if got.Retention.Capacity != 17 || got.Retention.TTL != 5*time.Minute ||
		got.OnUnscannedMedia != RejectMedia || !got.RemaskRestoredShortValues {
		t.Fatal("JSON overrides did not apply")
	}
}

func TestStorageBackendMustBeExplicit(t *testing.T) {
	original := fixture(t)
	withoutRedis := strings.Replace(original, "redis:\n  addr: 127.0.0.1:6379\n", "", 1)
	if _, err := Load(context.Background(), strings.NewReader(withoutRedis)); err != ErrConfig {
		t.Fatalf("missing Redis configuration fell back silently: %v", err)
	}
	cfg, err := Load(context.Background(), strings.NewReader(original))
	if err != nil || cfg.Backend != BackendRedis || cfg.Redis == nil || cfg.Redis.Addr != "127.0.0.1:6379" {
		t.Fatalf("Redis is not the default backend: %v", err)
	}
	memory := "storage:\n  backend: memory\n" + withoutRedis
	cfg, err = Load(context.Background(), strings.NewReader(memory))
	if err != nil || cfg.Backend != BackendMemory || cfg.Redis != nil {
		t.Fatalf("explicit memory backend was rejected: %v", err)
	}
	for _, bad := range []string{
		"storage:\n  backend: memory\n" + original,
		"storage:\n  backend: sqlite\n" + original,
		strings.Replace(original, "addr: 127.0.0.1:6379", "addr: \"\"", 1),
	} {
		if _, err := Load(context.Background(), strings.NewReader(bad)); err != ErrConfig {
			t.Fatalf("invalid storage configuration accepted: %v", err)
		}
	}
}

func TestSentMemoConfiguration(t *testing.T) {
	original := fixture(t)
	cfg, err := Load(context.Background(), strings.NewReader(original))
	if err != nil || cfg.Store.Sent != store.DefaultSentOptions() || cfg.Store.Sent.Disabled {
		t.Fatalf("sent memo defaults not applied: %v", err)
	}
	custom := "sent:\n  max_entries: 1000\n  max_bytes: 4194304\n  ttl: 2h\n" + original
	cfg, err = Load(context.Background(), strings.NewReader(custom))
	if err != nil || cfg.Store.Sent.MaxEntries != 1000 || cfg.Store.Sent.MaxBytes != 4<<20 || cfg.Store.Sent.TTL != 2*time.Hour {
		t.Fatalf("sent memo overrides did not apply: %v", err)
	}
	cfg, err = Load(context.Background(), strings.NewReader("sent:\n  enabled: false\n"+original))
	if err != nil || !cfg.Store.Sent.Disabled {
		t.Fatalf("sent memo could not be disabled: %v", err)
	}
	for _, bad := range []string{"max_entries: -1", "max_entries: 1", "max_entries: 99999999", "max_bytes: 1024",
		"max_bytes: -5", "max_bytes: 4294967296", "ttl: -1s", "ttl: 10ms", "unknown: 1"} {
		if _, err := Load(context.Background(), strings.NewReader("sent:\n  "+bad+"\n"+original)); err != ErrConfig {
			t.Fatalf("invalid sent memo configuration %q accepted: %v", bad, err)
		}
	}
}
