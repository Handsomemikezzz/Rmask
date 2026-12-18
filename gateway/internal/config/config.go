// Package config loads and validates the gateway's static configuration.
package config

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"gopkg.in/yaml.v3"

	"rmask/core/engine"
	"rmask/core/policy"
	"rmask/gateway/internal/authn"
	"rmask/llm/authz"
	"rmask/llm/filter"
	"rmask/llm/identity"
	"rmask/llm/keys"
	"rmask/llm/known"
	"rmask/llm/store"
)

var (
	ErrConfig           = errors.New("config: invalid gateway configuration")
	ErrCredentialPolicy = errors.New("config: credential masking cannot be weakened")
)

const maxConfigBytes = 1 << 20

const (
	AllowWithAudit = "allow_with_audit"
	RejectMedia    = "reject"
)

type Limits struct {
	RequestBytes  int `yaml:"request_bytes"`
	DecodedBytes  int `yaml:"decoded_bytes"`
	NodeBytes     int `yaml:"node_bytes"`
	OutputBytes   int `yaml:"output_bytes"`
	ResponseBytes int `yaml:"response_bytes"`
	EventBytes    int `yaml:"event_bytes"`
	ToolBytes     int `yaml:"tool_bytes"`
	Concurrency   int `yaml:"concurrency"`
}

func defaults(l Limits) (Limits, error) {
	d := filter.DefaultLimits()
	for _, x := range []struct {
		field    *int
		fallback int
	}{
		{&l.RequestBytes, d.RequestBytes}, {&l.DecodedBytes, d.DecodedBytes}, {&l.NodeBytes, d.NodeBytes},
		{&l.OutputBytes, d.OutputBytes}, {&l.ResponseBytes, d.ResponseBytes}, {&l.EventBytes, d.EventBytes},
		{&l.ToolBytes, d.ToolBytes}, {&l.Concurrency, 32},
	} {
		if *x.field < 0 {
			return Limits{}, ErrConfig
		}
		if *x.field == 0 {
			*x.field = x.fallback
		}
	}
	if l.NodeBytes > engine.MaxInput || l.NodeBytes > l.DecodedBytes || l.EventBytes > l.ResponseBytes || l.ToolBytes > l.ResponseBytes {
		return Limits{}, ErrConfig
	}
	return l, nil
}

type redisFile struct {
	Network      string        `yaml:"network"`
	Addr         string        `yaml:"addr"`
	Username     string        `yaml:"username"`
	PasswordEnv  string        `yaml:"password_env"`
	DB           int           `yaml:"db"`
	TLS          bool          `yaml:"tls"`
	DialTimeout  time.Duration `yaml:"dial_timeout"`
	ReadTimeout  time.Duration `yaml:"read_timeout"`
	WriteTimeout time.Duration `yaml:"write_timeout"`
}
type knownFile struct {
	MaxEntries     int           `yaml:"max_entries"`
	MaxValueBytes  int           `yaml:"max_value_bytes"`
	TenantBytes    int64         `yaml:"tenant_bytes"`
	TotalBytes     int64         `yaml:"total_bytes"`
	SnapshotPage   int           `yaml:"snapshot_page"`
	ChangeLimit    int           `yaml:"change_limit"`
	LoadTimeout    time.Duration `yaml:"load_timeout"`
	ResyncInterval time.Duration `yaml:"resync_interval"`
}

// sentFile configures the sent-text memo (gateway-plan §8.2). Omitted fields
// take store.DefaultSentOptions; enabled defaults to true.
type sentFile struct {
	Enabled    *bool         `yaml:"enabled"`
	MaxEntries int           `yaml:"max_entries"`
	MaxBytes   int64         `yaml:"max_bytes"`
	TTL        time.Duration `yaml:"ttl"`
}
type routeFile struct {
	ID            string `yaml:"id"`
	URL           string `yaml:"url"`
	Protocol      string `yaml:"protocol"`
	CredentialEnv string `yaml:"credential_env"`
}

// restoreFile is the YAML form of authz.Config (gateway-plan §5.4). A match
// value may be a single string or a non-empty list of strings.
type restoreFile struct {
	Default authz.Action `yaml:"default"`
	Rules   []ruleFile   `yaml:"rules"`
}
type ruleFile struct {
	Match  matchFile      `yaml:"match"`
	Where  authz.Position `yaml:"where"`
	Action authz.Action   `yaml:"action"`
}
type matchFile struct {
	Role      values `yaml:"role"`
	Principal values `yaml:"principal"`
	KeyID     values `yaml:"key_id"`
	Endpoint  values `yaml:"endpoint"`
	Tool      values `yaml:"tool"`
}

// values permits either a scalar or a non-empty sequence in YAML and JSON.
type values []string

func (v *values) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!str" {
		*v = values{n.Value}
		return nil
	}
	if n.Kind != yaml.SequenceNode || len(n.Content) == 0 {
		return authz.ErrRules
	}
	out := make(values, len(n.Content))
	for i, item := range n.Content {
		if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
			return authz.ErrRules
		}
		out[i] = item.Value
	}
	*v = out
	return nil
}

func (r restoreFile) config() authz.Config {
	c := authz.Config{Default: r.Default, Rules: make([]authz.Rule, len(r.Rules))}
	for i, rule := range r.Rules {
		m := rule.Match
		c.Rules[i] = authz.Rule{Where: rule.Where, Action: rule.Action, Match: authz.Match{
			Role: authz.Values(m.Role), Principal: authz.Values(m.Principal), KeyID: authz.Values(m.KeyID),
			Endpoint: authz.Values(m.Endpoint), Tool: authz.Values(m.Tool)}}
	}
	return c
}

type credentialFile struct {
	KeyID       string   `yaml:"key_id"`
	Hash        string   `yaml:"hash"`
	PrincipalID string   `yaml:"principal_id"`
	Roles       []string `yaml:"roles"`
}
type tenantFile struct {
	ID   string `yaml:"id"`
	Keys struct {
		Root string            `yaml:"wrapped_hmac_root"`
		DEKs map[string]string `yaml:"wrapped_deks"`
	} `yaml:"keys"`
	VirtualKeys               []credentialFile `yaml:"virtual_keys"`
	Upstreams                 []routeFile      `yaml:"upstreams"`
	Policy                    yaml.Node        `yaml:"policy"`
	Restore                   restoreFile      `yaml:"restore"`
	OnUnscannedMedia          string           `yaml:"on_unscanned_media"`
	RemaskRestoredShortValues bool             `yaml:"remask_restored_short_values"`
	Capacity                  int              `yaml:"capacity"`
	TTL                       time.Duration    `yaml:"ttl"`
	ReplayTTL                 time.Duration    `yaml:"replay_ttl"`
	Limits                    Limits           `yaml:"limits"`
}
type fileConfig struct {
	Listen string `yaml:"listen"`
	KEK    struct {
		File string `yaml:"file"`
		Env  string `yaml:"env"`
	} `yaml:"kek"`
	Storage struct {
		Backend string `yaml:"backend"`
	} `yaml:"storage"`
	Redis   *redisFile   `yaml:"redis"`
	Known   knownFile    `yaml:"known"`
	Sent    sentFile     `yaml:"sent"`
	Tenants []tenantFile `yaml:"tenants"`
}

// Storage backends. Redis is the default; the in-process store loses every
// mapping on restart and must be chosen explicitly (development and tests).
const (
	BackendRedis  = "redis"
	BackendMemory = "memory"
)

type Upstream struct {
	ID       string
	URL      string
	Protocol string
	// CredentialEnv names the environment variable holding the credential;
	// it identifies the account without exposing the credential.
	CredentialEnv string
	credential    string
}

func (u Upstream) Credential() string { return u.credential }

type Tenant struct {
	ID                        string
	Keys                      *keys.TenantKeys
	Upstreams                 map[string]Upstream
	Policy                    *policy.Compiled
	Restore                   *authz.Policy
	OnUnscannedMedia          string
	RemaskRestoredShortValues bool
	Retention                 store.Retention
	Limits                    Limits
}
type Config struct {
	Listen        string
	Backend       string // BackendRedis or BackendMemory
	Authenticator *authn.Authenticator
	Redis         *redis.Options
	Known         known.Options
	Store         store.Options
	Tenants       map[string]Tenant
}

func LoadFile(ctx context.Context, path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrConfig
	}
	defer f.Close()
	return Load(ctx, f)
}

// Load accepts a single YAML or JSON object and rejects unknown fields.
func Load(ctx context.Context, in io.Reader) (*Config, error) {
	data, err := io.ReadAll(io.LimitReader(in, maxConfigBytes+1))
	if err != nil || len(data) > maxConfigBytes {
		return nil, ErrConfig
	}
	defer clear(data)
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var spec fileConfig
	var trailing yaml.Node
	if dec.Decode(&spec) != nil || dec.Decode(&trailing) != io.EOF || len(spec.Tenants) == 0 {
		return nil, ErrConfig
	}
	provider, err := keys.LoadLocalKeyProvider(spec.KEK.File, spec.KEK.Env)
	if err != nil {
		return nil, err
	}
	var redisOptions *redis.Options
	switch spec.Storage.Backend {
	case "", BackendRedis:
		// Redis must be configured explicitly; there is no implicit address
		// and no silent fallback to the in-process store.
		if spec.Redis == nil || spec.Redis.Addr == "" {
			return nil, ErrConfig
		}
		if redisOptions, err = redisConfig(*spec.Redis); err != nil {
			return nil, err
		}
		spec.Storage.Backend = BackendRedis
	case BackendMemory:
		if spec.Redis != nil {
			return nil, ErrConfig
		}
	default:
		return nil, ErrConfig
	}
	k, err := knownConfig(spec.Known)
	if err != nil {
		return nil, err
	}
	sent, err := sentConfig(spec.Sent)
	if err != nil {
		return nil, err
	}
	cfg := &Config{Listen: spec.Listen, Backend: spec.Storage.Backend, Redis: redisOptions, Known: k, Tenants: make(map[string]Tenant),
		Store: store.Options{Tenants: make(map[string]store.Retention), MaxValueBytes: k.MaxValueBytes, Sent: sent}}
	var credentials []authn.Credential
	for _, src := range spec.Tenants {
		if !identity.ValidLabel(src.ID) || len(src.VirtualKeys) == 0 || len(src.Upstreams) == 0 {
			return nil, ErrConfig
		}
		if _, exists := cfg.Tenants[src.ID]; exists {
			return nil, ErrConfig
		}
		tenant, err := loadTenant(ctx, provider, src)
		if err != nil {
			return nil, err
		}
		cfg.Tenants[src.ID] = tenant
		cfg.Store.Tenants[src.ID] = tenant.Retention
		seen := make(map[string]bool)
		for _, v := range src.VirtualKeys {
			hash, err := hex.DecodeString(v.Hash)
			if err != nil || len(hash) != 32 || seen[v.KeyID] {
				return nil, ErrConfig
			}
			seen[v.KeyID] = true
			principal, e := identity.NormalizeIdentity(v.PrincipalID)
			if e != nil {
				return nil, ErrConfig
			}
			credentials = append(credentials, authn.Credential{Hash: [32]byte(hash), Principal: authn.Principal{
				Tenant: src.ID, PrincipalID: principal, KeyID: v.KeyID, Roles: v.Roles}})
		}
	}
	cfg.Authenticator, err = authn.New(credentials)
	if err != nil {
		return nil, ErrConfig
	}
	return cfg, nil
}
func loadTenant(ctx context.Context, p keys.KeyProvider, src tenantFile) (Tenant, error) {
	t := Tenant{ID: src.ID, Upstreams: make(map[string]Upstream), OnUnscannedMedia: src.OnUnscannedMedia,
		RemaskRestoredShortValues: src.RemaskRestoredShortValues}
	if t.OnUnscannedMedia == "" {
		t.OnUnscannedMedia = AllowWithAudit
	}
	if t.OnUnscannedMedia != AllowWithAudit && t.OnUnscannedMedia != RejectMedia {
		return Tenant{}, ErrConfig
	}
	ret := store.DefaultRetention()
	if src.Capacity < 0 || src.TTL < 0 || src.ReplayTTL < 0 ||
		(src.TTL > 0 && src.TTL < time.Millisecond) || (src.ReplayTTL > 0 && src.ReplayTTL < time.Millisecond) {
		return Tenant{}, ErrConfig
	}
	if src.Capacity > 0 {
		ret.Capacity = src.Capacity
	}
	if src.TTL > 0 {
		ret.TTL = src.TTL
	}
	if src.ReplayTTL > 0 {
		ret.ReplayTTL = src.ReplayTTL
	}
	t.Retention = ret
	var err error
	if t.Limits, err = defaults(src.Limits); err != nil {
		return Tenant{}, err
	}
	if t.Restore, err = authz.Compile(src.Restore.config()); err != nil {
		return Tenant{}, err
	}
	if t.Policy, err = compilePolicy(src.Policy); err != nil {
		return Tenant{}, err
	}
	root, err := base64.StdEncoding.DecodeString(src.Keys.Root)
	if err != nil {
		return Tenant{}, ErrConfig
	}
	deks := make(map[uint32][]byte, len(src.Keys.DEKs))
	for version, text := range src.Keys.DEKs {
		v, versionErr := strconv.ParseUint(version, 10, 32)
		raw, e := base64.StdEncoding.DecodeString(text)
		if e != nil || versionErr != nil || v == 0 || strconv.FormatUint(v, 10) != version {
			return Tenant{}, ErrConfig
		}
		deks[uint32(v)] = raw
	}
	if t.Keys, err = keys.OpenTenantKeys(ctx, p, t.ID, root, deks); err != nil {
		return Tenant{}, err
	}
	protocols := make(map[string]bool)
	for _, r := range src.Upstreams {
		u, err := url.Parse(r.URL)
		if err != nil || !identity.ValidLabel(r.ID) || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			(u.Scheme != "https" && (u.Scheme != "http" || !localHost(u.Hostname()))) {
			return Tenant{}, ErrConfig
		}
		switch r.Protocol {
		case "anthropic-messages", "openai-chat", "openai-responses":
		default:
			return Tenant{}, ErrConfig
		}
		credential, ok := os.LookupEnv(r.CredentialEnv)
		if !ok || credential == "" || len(credential) > 4096 || strings.ContainsAny(credential, "\r\n\x00") {
			return Tenant{}, ErrConfig
		}
		if _, ok := t.Upstreams[r.ID]; ok || protocols[r.Protocol] {
			return Tenant{}, ErrConfig
		}
		protocols[r.Protocol] = true
		t.Upstreams[r.ID] = Upstream{ID: r.ID, URL: u.String(), Protocol: r.Protocol, CredentialEnv: r.CredentialEnv,
			credential: credential}
	}
	return t, nil
}
func localHost(host string) bool { return host == "127.0.0.1" || host == "::1" || host == "localhost" }
func compilePolicy(node yaml.Node) (*policy.Compiled, error) {
	cfg := policy.Default()
	if node.Kind != 0 {
		if node.Kind != yaml.MappingNode {
			return nil, ErrConfig
		}
		var data map[string]any
		if node.Decode(&data) != nil {
			return nil, ErrConfig
		}
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, ErrConfig
		}
		defer clear(raw)
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&cfg) != nil {
			return nil, ErrConfig
		}
	}
	cfg = cfg.Normalize()
	for _, kind := range policy.Kinds() {
		if policy.IsCredential(kind) && cfg.ActionFor(kind) != policy.Mask {
			return nil, ErrCredentialPolicy
		}
	}
	compiled, err := policy.Compile(cfg)
	if err != nil {
		return nil, ErrConfig
	}
	switch err := filter.CheckPolicy(compiled); {
	case errors.Is(err, filter.ErrCredentialPolicy):
		return nil, ErrCredentialPolicy
	case err != nil:
		return nil, ErrConfig
	}
	return compiled, nil
}
func redisConfig(r redisFile) (*redis.Options, error) {
	if r.Network == "" {
		r.Network = "tcp"
	}
	if r.Addr == "" {
		r.Addr = "127.0.0.1:6379"
	}
	if (r.Network != "tcp" && r.Network != "unix") || r.DB < 0 || r.DialTimeout < 0 || r.ReadTimeout < 0 || r.WriteTimeout < 0 ||
		(r.Network == "unix" && r.TLS) {
		return nil, ErrConfig
	}
	o := &redis.Options{Network: r.Network, Addr: r.Addr, Username: r.Username, DB: r.DB,
		DialTimeout: r.DialTimeout, ReadTimeout: r.ReadTimeout, WriteTimeout: r.WriteTimeout}
	if r.PasswordEnv != "" {
		password, ok := os.LookupEnv(r.PasswordEnv)
		if !ok || password == "" {
			return nil, ErrConfig
		}
		o.Password = password
	}
	if r.TLS {
		o.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return o, nil
}
func knownConfig(k knownFile) (known.Options, error) {
	o := known.DefaultOptions()
	if k.MaxValueBytes < 0 || k.MaxValueBytes > engine.MaxInput || k.MaxEntries < 0 || k.TenantBytes < 0 || k.TotalBytes < 0 ||
		k.SnapshotPage < 0 || k.SnapshotPage > 1024 || k.ChangeLimit < 0 || k.ChangeLimit > 1024 ||
		k.LoadTimeout < 0 || k.ResyncInterval < 0 {
		return known.Options{}, ErrConfig
	}
	if k.MaxEntries > 0 {
		o.MaxEntries = k.MaxEntries
	}
	if k.MaxValueBytes > 0 {
		o.MaxValueBytes = k.MaxValueBytes
	}
	if k.TenantBytes > 0 {
		o.TenantBytes = k.TenantBytes
	}
	if k.TotalBytes > 0 {
		o.TotalBytes = k.TotalBytes
	}
	if k.SnapshotPage > 0 {
		o.SnapshotPage = k.SnapshotPage
	}
	if k.ChangeLimit > 0 {
		o.ChangeLimit = k.ChangeLimit
	}
	if k.LoadTimeout > 0 {
		o.LoadTimeout = k.LoadTimeout
	}
	if k.ResyncInterval > 0 {
		o.ResyncInterval = k.ResyncInterval
	}
	return o, nil
}

// Bounds for the sent-text memo: a scope must hold at least a few full-size
// entries per generation; the upper bounds keep one scope's memo from
// dominating Redis.
const (
	minSentBytes   = 2 * 4 * (store.SentKeyLen + store.MaxSentValue)
	maxSentBytes   = 1 << 30
	maxSentEntries = 1 << 22
)

func sentConfig(f sentFile) (store.SentOptions, error) {
	o := store.DefaultSentOptions()
	if f.MaxEntries < 0 || f.MaxEntries == 1 || f.MaxEntries > maxSentEntries || f.MaxBytes < 0 ||
		f.MaxBytes > 0 && (f.MaxBytes < minSentBytes || f.MaxBytes > maxSentBytes) || f.TTL < 0 ||
		f.TTL > 0 && f.TTL < time.Second {
		return store.SentOptions{}, ErrConfig
	}
	if f.Enabled != nil && !*f.Enabled {
		o.Disabled = true
	}
	if f.MaxEntries > 0 {
		o.MaxEntries = f.MaxEntries
	}
	if f.MaxBytes > 0 {
		o.MaxBytes = f.MaxBytes
	}
	if f.TTL > 0 {
		o.TTL = f.TTL
	}
	return o, nil
}
