<p align="center">
  <img src="app/build/appicon.png" alt="Rmask" width="112" height="112">
</p>

<h1 align="center">Rmask</h1>

<p align="center"><b>Local-first secret redaction &amp; restoration for AI coding agents.</b></p>

<p align="center">
  <a href="https://github.com/Handsomemikezzz/Rmask/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Handsomemikezzz/Rmask/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue.svg"></a>
  <img alt="Platform: macOS" src="https://img.shields.io/badge/platform-macOS%2011%2B-lightgrey.svg">
  <img alt="Go: 1.24 (core) | 1.26 (app)" src="https://img.shields.io/badge/Go-1.24%20%7C%201.26-00ADD8.svg">
  <img alt="Local-first · Zero Telemetry" src="https://img.shields.io/badge/privacy-local--first%20%7C%20zero%20telemetry-2ea44f.svg">
</p>

<p align="center">
  <b>English</b> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <a href="#before--after">Before / After</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="#how-it-works">How It Works</a> ·
  <a href="#install-build-from-source">Install</a> ·
  <a href="#security-model">Security</a> ·
  <a href="#architecture">Architecture</a>
</p>

---

Rmask replaces passwords, API keys, tokens, and personal information with deterministic placeholders **before** content leaves your machine for an AI model — and seamlessly restores the original values **when the reply comes back**, keeping every other edit the AI made intact. The model never sees your real secrets.

## Before / After

```env
# 1. Your input (synthetic example)
OPENAI_API_KEY=sk-proj-fakeDemoKey000000000000000000000000
GITHUB_TOKEN=ghp_0123456789abcdef0123456789abcdef0123
DATABASE_URL=postgres://admin:FakeDemoPass9876!@db.internal:5432/app
SUPPORT_EMAIL=alice@example.com
```

```env
# 2. What the AI sees (quotes, indentation, and comments stay untouched)
OPENAI_API_KEY=RMASK_API_KEY_ahmn7cfk
GITHUB_TOKEN=RMASK_TOKEN_0424vmyc
DATABASE_URL=postgres://admin:RMASK_PASSWORD_yd3sdcsj@db.internal:5432/app
SUPPORT_EMAIL=RMASK_EMAIL_nmae1tkj
```

```yaml
# 3. After the AI refactors it to YAML, Rmask restores only the placeholders
openai_api_key: "sk-proj-fakeDemoKey000000000000000000000000"
github_token: "ghp_0123456789abcdef0123456789abcdef0123"
database_url: "postgres://admin:FakeDemoPass9876!@db.internal:5432/app"
support_email: "alice@example.com"
```

## Why Rmask

- **Fail-closed by design**: If a detector errors, a self-check fails (`Restore(output) != Restore(input)` or a masked value remains), the rules file is unreadable, or mapping persistence fails — the app produces no output and copies nothing, and the proxy refuses the request before anything leaves your machine.
- **Prompt-cache friendly**: Four safeguards keep multi-turn LLM prompt caches hitting — in-place JSON byte patching (no re-serialization), deterministic HMAC placeholders per scope, passthrough of `cache_control` / `prompt_cache_retention` (with scoped pseudonym for `prompt_cache_key`), and a **Sent-Text Memo** that replays already-sent history nodes as they were sent.
- **Zero plaintext in logs, audits, or stats**: Audit records and the app's local SQLite statistics (`stats.db`) store only counts, built-in kind names (custom kinds collapse to `OTHER`), and fixed reason codes — never secret values, placeholders, or custom rule names.
- **One zero-dependency core, four ways to run**: `rmask/core` (stdlib only) powers the macOS desktop app, the `rmask serve` local CLI proxy, the embeddable `rmask/llm` Go library, and a multi-tenant Redis reference gateway.
- **100% local-first**: No analytics, no remote fonts or scripts (`default-src 'self'` CSP). With the local proxy turned off (default), the desktop app opens zero ports and makes zero network requests.

## Screenshots

| Unified Workbench (Auto Mask / Restore) | Built-in Local Proxy (SQLite Stats & SVG Trend) |
| :---: | :---: |
| <img src="docs/assets/workbench-en.png" alt="Rmask Workbench (English)" width="100%"> | <img src="docs/assets/proxy-en.png" alt="Rmask Local Proxy (English)" width="100%"> |
| Side-by-side input/output with live inline highlights, clickable keep/mask chips, contextual selection masking (`⌘M`), and automatic placeholder detection (`⌘1` / `⌘2`). | Optional `127.0.0.1:8787` proxy (off by default) with `Today` / `7 days` / `30 days` / `All time` counters, pure-SVG daily trend chart, and copyable client env vars. |

## How It Works

```mermaid
flowchart LR
    subgraph Manual["Manual Workbench (macOS App)"]
        direction LR
        U1["Paste Text"] --> M1["Mask Locally"] --> C1["Copy (Save to Vault)"] --> AI1["AI Agent"] --> R1["Paste & Restore"]
    end

    subgraph Proxy["Local Proxy / rmask serve (127.0.0.1:8787)"]
        direction LR
        CLI["LLM Client / SDK"] --> F1["Decode & Mask"] --> J1["Commit Journal"] --> UP["Anthropic / OpenAI"] --> S1["Stream Restore"] --> CLI
    end
```

1. **Manual Workbench**: Paste secrets, code, or logs on the left. Rmask highlights detected items and previews `RMASK_<KIND>_<id>` placeholders live. Mappings are written to your encrypted Keychain-backed vault **only when you copy**. Paste an AI reply back to restore values (hidden behind `•••` until you reveal or copy, with clipboard Concealed marker and 60s auto-clear).
2. **Local Proxy**: Point `ANTHROPIC_BASE_URL` or `OPENAI_BASE_URL` at `http://127.0.0.1:8787`. Requests are decoded by protocol, masked by logical value (including nested JSON inside tool arguments), encrypted and fsynced to a local journal **before** forwarding upstream, and restored block-by-block (including SSE streams). Your own API key is passed through unchanged and never stored.

## Choose Your Mode

| Mode | Best For | How to Use | External Dependencies |
| --- | --- | --- | --- |
| **macOS App** (`app/`) | Individual developers | Paste-to-mask / paste-to-restore workbench, vault, custom rules, optional built-in local proxy | Wails v2 (system WKWebView), pure-Go SQLite (`stats.db`) |
| **Local CLI** `rmask serve` (`local/`) | Terminal / SDK workflows | Run `rmask serve`, then `eval "$(local/build/rmask env)"` | Go stdlib + `core` + `llm` only |
| **Go Library** `rmask/llm` (`llm/`) | Teams embedding redaction in their own app or gateway | Call `filter.Begin` → forward → `RestoreBody` / `RestoreStream` | Go stdlib + `core` only |
| **Reference Gateway** (`gateway/`) | Multi-tenant enterprise deployments | YAML config, virtual-key auth, per-tenant upstream credentials, Redis Lua atomic commits | Redis ≥ 7.4, `go-redis`, `yaml.v3` |

> **Design stance:** Rmask provides reusable **masking capabilities**, not plugins for Envoy, Higress, Kong, or other gateways. Teams integrate by importing `rmask/llm` or placing `rmask serve` / `rmask-gateway` in front of their gateway.

## Install (Build from Source)

There are no prebuilt GitHub Releases yet — build directly from source.

**Requirements**

- **macOS 11+** for the desktop app (`core/`, `llm/`, and `local/` are OS-independent Go modules, though runtime verification so far has been on macOS only).
- **Go 1.24+** for `core/`, `llm/`, `local/`, `gateway/`; **Go 1.26.0** for `app/`.
- **Additional tools for `app/` only**: Node.js & npm (Vite 7 + TypeScript), [Wails CLI v2](https://wails.io/) (`v2.17.1`), and Xcode Command Line Tools (cgo for macOS `Security.framework` Keychain access).

```bash
git clone https://github.com/Handsomemikezzz/Rmask.git
cd Rmask

make local        # build standalone local proxy → local/build/rmask (Go only)
make app          # run core+app tests, then build universal app/build/bin/Rmask.app
```

## Quick Start

### 1. macOS App

```bash
make app
open app/build/bin/Rmask.app
```

| Shortcut | Action |
| --- | --- |
| `⌘1` / `⌘2` | Switch to **Mask** / **Restore** mode (auto-detects `RMASK_` placeholders on paste) |
| `⌘M` | Manually mask selected text (every occurrence in the input) |
| `⌘↵` | Copy result (writes mappings to encrypted vault only when copying) |
| `⌘3` / `⌘4` / `⌘,` | Open **Vault** / **Local Proxy** / **Rules & Settings** |

- The **Local Proxy** page (`⌘4`) is **off by default**. When turned on, it listens on `127.0.0.1:8787` (configurable `1024–65535`), applies the same custom rules configured in Settings, and tracks daily/7d/30d/all-time counts in `<appDataDir>/stats.db` (zero plaintext, zero custom rule names).
- UI and native menus support **English** and **简体中文** (switch in Settings or follow system locale).

### 2. Local Proxy CLI (`rmask serve`)

```bash
make local
local/build/rmask serve --data-dir "$(mktemp -d)"   # default listen: 127.0.0.1:8787
eval "$(local/build/rmask env)"                     # in another terminal
```

`rmask env` outputs:

```bash
export ANTHROPIC_BASE_URL=http://127.0.0.1:8787
export OPENAI_BASE_URL=http://127.0.0.1:8787/v1
```

Key flags: `--listen ADDR`, `--data-dir DIR`, `--anthropic-upstream URL`, `--openai-upstream URL` (`https`, or `http` on loopback only), `--deny-restore-tool NAME` (repeatable), `--reject-unscanned-media`, `--audit FILE|-` (JSONL with counts only), `--allow-non-loopback`.

> **Note:** Real Claude Code, Codex CLI, and SDK traffic through `rmask serve` has **not yet been verified** end-to-end. Use a synthetic canary test first (see **Development, Verification Status & Known Limitations** under [Architecture](#architecture)).

### 3. Reusable Go Library (`rmask/llm`)

```go
txn, rej := f.Begin(ctx, filter.Request{
    Principal: principal, // from your own authentication, never the request body
    Settings:  settings,  // key ring, policy, restore rules, limits
    Route:     filter.Route{ID: "anthropic", Memo: memo},
    Method: r.Method, URL: r.URL, Header: r.Header,
    ContentLength: r.ContentLength, Body: r.Body,
})
if rej != nil {
    // answer with rej.Status / rej.Code; nothing may be forwarded
    return
}
defer txn.Close()
// forward txn.Body() + txn.Header() under txn.Context() with your upstream credentials
if !txn.UpstreamStatus(res.StatusCode) {
    // relay filter.ReadUpstreamError(res.StatusCode, res.Header, res.Body)
}
out, rej := txn.RestoreBody(res.Header, res.Body) // or txn.RestoreStream for SSE
```

Full integration contract (fail closed, scopes, store contract tests): [docs/integration.md](docs/integration.md) (Chinese).

### 4. Multi-Tenant Reference Gateway (`gateway/`)

```bash
make gateway   # builds gateway/build/rmask-gateway
```

Requires **Redis ≥ 7.4** with `maxmemory-policy noeviction` and `appendonly yes` (refuses to start otherwise unless `storage.backend: memory` is set explicitly). Serves plain HTTP on `127.0.0.1:8080` by default — put TLS termination in front for production. See [docs/gateway-plan.md](docs/gateway-plan.md) (Chinese).

## Supported Protocols & Detection Coverage

| Protocol | Endpoints | Streaming & Tool Args |
| --- | --- | --- |
| **Anthropic Messages** | `POST /v1/messages`, `POST /v1/messages/count_tokens` (`?beta=true` on local service) | ✅ Bounded SSE restore + JSON tool input |
| **OpenAI Chat Completions** | `POST /v1/chat/completions` | ✅ Bounded SSE restore + JSON tool arguments |
| **OpenAI Responses** | `POST /v1/responses` | ✅ Bounded SSE restore + continuation ownership checks |

| Category | Examples | Behavior |
| --- | --- | --- |
| **Vendor credentials** | OpenAI `sk-`, GitHub `ghp_`, GitLab `glpat-`, Google `AIza`, Slack `xox`, Stripe, AWS, PEM, JWT, Cloudflare | High confidence, always masked (cannot be disabled) |
| **Secret fields & URLs** | `password`, `api_key`, `token`, `secret`, CJK `密码：`, `scheme://user:pass@host` (incl. unencoded `@`) | Quote/escape-aware value parsing across `.env`, JSON, YAML, TOML, XML, CLI, HTTP headers, K8s |
| **Personal information** | Mobile/phone (CN/US/`+code`), email, ID card (area/date/check digit), US SSN, passport, bank card / IBAN | Configurable (mask / suggest / off); guards against timestamps, IPs, SHAs, order IDs, `git@host:repo` |
| **Heuristics & custom rules** | High-entropy random strings; user-defined always-mask words, never-mask values, regex/literal rules | Random strings default to suggestion only (dashed underline); custom rules stored encrypted in `policy.bin` |

## Security Model

- **Zero remote resources or telemetry**: Desktop builds enforce `default-src 'self'` CSP. With the proxy off (default), no port is opened and no network request is made.
- **No plaintext in logs, errors, or settings**: Error-level logging only; `settings.json` holds only UI language, clipboard delay, proxy toggle, and port. Restored values are hidden behind `•••` until explicitly revealed or copied (with `org.nspasteboard.ConcealedType` and 60s default auto-clear).
- **Strict loopback & allowlist protection**: By default, `rmask serve` / the app proxy bind only to loopback, reject requests with an `Origin` header or non-loopback `Host` (`403`), reject unknown endpoints (`404`), and reject unknown protocol fields (`400`, fail closed).

**Documented boundaries (important)**

- **Detection is not exhaustive**: Unlabeled short passwords, names, addresses, internal hostnames, or company codenames are not detected by default. Review masked text before sharing and use `⌘M` when needed.
- **Only traffic routed through the proxy is protected**: Direct requests, agent shell commands (`curl`), and other services bypass Rmask.
- **Protocol allowlists are strict**: New request fields introduced by newer client versions are rejected with `400` until `llm/protocol` is updated; unknown upstream response events pass through masked.
- **Unscanned media** (images, PDFs) is forwarded as-is by default and counted; pass `--reject-unscanned-media` on `rmask serve` to refuse it.
- **Sent-text memo & short-value flowback**: To preserve prompt caching, already-sent text nodes are replayed to the **same** upstream account exactly as previously sent. Short restored values (`< 8` bytes or low distinctiveness) sent back in history without matching a rule go upstream unmasked.
- **Separate stores**: Mappings in the app's `vault.bin` and in the local proxy's `mappings.journal` are isolated and not interchangeable. `rmask serve` stores its KEK in `kek.key` inside its data directory; the release app stores its KEK in macOS Keychain (`local-kek-v1`).
- **Pre-release status**: There are no tagged releases or Developer ID notarization yet; ad-hoc signed builds trigger one Keychain prompt after upgrading from older builds.

## Architecture

```text
core/                      rmask/core (Go 1.24, stdlib only)
  detect/                  Detector interface, rules, PII, entropy heuristic
  engine/                  Analyze (mask + self-check), Restore, Redact, bounded streaming restore
  vault/                   AES-256-GCM encrypted single-file vault, KeyProvider, LRU retention
  policy/                  Detection rules & encrypted policy.bin storage
llm/                       rmask/llm (Go 1.24, stdlib + core only)
  protocol/                Anthropic Messages, OpenAI Chat & Responses adapters (allowlists, JSON patching)
  filter/                  Begin → Txn → RestoreBody/RestoreStream, CheckPolicy, sent-text memo
  store/                   Store & SentStore contracts, MemoryStore, storetest/ contract suite
  identity/ authz/ keys/ known/ audit/ httpshell/
local/                     rmask/local (Go 1.24, stdlib + core + llm only)
  service.go handler.go keys.go stats.go   Loopback HTTP service, Host/Origin checks, credential passthrough, OnEvent hook
  internal/filestore/      Append-only encrypted mapping journal + sent-text memo
  cmd/rmask/               CLI: rmask serve, rmask env
app/                       rmask/app (Go 1.26, Wails v2.17)
  app.go proxy.go stats.go menu.go keychain_darwin.go clipboard_darwin.go devkey.go
  internal/statsdb/        Pure-Go SQLite daily proxy stats (modernc.org/sqlite, fail-open, zero secrets)
  frontend/                React 19 + TypeScript + Vite 7 (strict CSP, bilingual EN/ZH UI)
gateway/                   rmask/gateway (Go 1.24, go-redis + yaml.v3)
  cmd/rmask-gateway/       Multi-tenant reference server (Redis ≥ 7.4 required)
  internal/proxy/ redisstore/ authn/ config/
```

Dependencies point strictly one way: `core` ← `llm` ← `local` / `gateway`; `app` depends on `core`, `llm`, and `local` (never `gateway`).

**Core principle:** *Detectors identify; deterministic code masks and restores.* `detect.Detector` only returns `Finding{Start, End, Kind, Confidence, …}` — any future local model only plugs into that interface and can never rewrite plaintext directly.

<details>
<summary><b>Local Storage Formats</b> (<code>vault.bin</code>, <code>policy.bin</code>, <code>stats.db</code>, <code>mappings.journal</code>, <code>sent.bin</code>)</summary>

**Desktop App (`~/Library/Application Support/Rmask/`, or `Rmask-dev/` with `make dev`)**
- `vault.bin`: `RMV1` + nonce + AES-256-GCM ciphertext (0700 dir, 0600 file, atomic write + fsync + rename; rollback on failure). Key stored in login Keychain under service `dev.rmask.vault`, account `vault-key-v1`. Default retention target: 2,000 entries (options: `200` / `2,000` / `200,000`); the most recent copy's mappings are never evicted.
- `policy.bin`: `RMP1` + nonce + AES-256-GCM ciphertext keyed via HMAC-SHA256 domain separation from the vault key. 5 credential kinds cannot be disabled. Corrupt/mismatched file fails closed (never auto-reset).
- `stats.db`: Pure-Go SQLite (`WAL`, `0600`, `PRAGMA quick_check(1)` on open). Stores only daily/breakdown counts (`requests`, `forwarded`, `rejected`, `masked`, `restored`, `not_found`, allowlisted built-in kinds with custom kinds collapsed to `OTHER`, and fixed reject reason codes). Fails open so stats errors never block masking or proxying.
- `settings.json`: Clipboard clear delay, UI language, `proxyEnabled`, `proxyPort` only. Unreadable legacy files are renamed to `*.unreadable-<time>` and never auto-deleted.

**Local Service & App Proxy (`~/Library/Application Support/rmask-local/` or `<appDataDir>/local/`)**
- `lock`: Single-instance `flock`.
- `keys.json`: HMAC root key & DEK wrapped by the KEK (`local-kek-v1` in Keychain for release app, `kek.key` for `rmask serve` and dev app).
- `mappings.journal`: Append-only `RMASKJ1\n` + length + CRC-32C + JSON change records (ciphertext, blind index, placeholder ID, timestamps only). Fsynced before forwarding; compacted past 32 MiB.
- `sent.bin`: `RMASKS1\n` + nonce + AES-256-GCM encrypted sent-text memo (saved every 30s if dirty and on shutdown).

</details>

<details>
<summary><b>Engine Behavior, Tech Choices &amp; Magpie Lineage</b></summary>

- **Placeholders**: `RMASK_<KIND>_<id>` (alphanumeric + underscore only, safe across JSON/YAML/`.env`/shell/URLs/Markdown). Every ID contains at least one digit to prevent glued-placeholder misparsing (discovered by fuzzing). App IDs are random; LLM-layer IDs are deterministic keyed HMAC per scope.
- **Repeated & cross-text values**: Distinct values (≥16 chars, or letters + digits/symbols) reuse the same placeholder across occurrences and across texts within the same vault/scope.
- **Restore reporting**: Exact placeholders only (case-insensitive, works glued to adjacent text). Unrestorable placeholders are left untouched with explicit reason codes (`not-found`, `kind-changed`, `damaged`).
- **Log redaction**: `engine.Redact` irreversibly outputs `[REDACTED:KIND]` without creating mappings.
- **Why Go + Wails v2 + single-file vault + append-only journal**: Single static binary for core/CLI; Wails v2 uses system WKWebView (~17 MB universal app, in-process Go calls without a UI HTTP port); atomic single-file vault hides even placeholders and field names; append-only journal avoids rewriting full state per proxy request; cgo calls `Security.framework` directly without spawning `security`.
- **Reuse of [yetone/magpie](https://github.com/yetone/magpie)** (`internal/redact`, MIT, see `third_party/MAGPIE_LICENSE`): Ported vendor credential patterns, URL userinfo rules, false-positive guards, secret field-name list, CJK `密码：` rules, and part of the corpus. Redesigned quote/escape-aware value parsing, `RMASK_<KIND>_<id>` placeholders, stateless `Mappings`/`Source` interfaces, independent PII detection (`core/detect/pii.go`), and the entire `llm/` protocol layer (streaming restore, tool-argument JSON, per-scope storage, sent-text memo idea credited in source).

</details>

<details>
<summary><b>Development, Verification Status &amp; Known Limitations</b></summary>

**Common Commands (`Makefile`)**
```bash
make dev            # run desktop app in dev mode (-tags rmaskdev, isolated Rmask-dev dir, no Keychain)
make test           # core + app + app (-tags rmaskdev) tests
make test-llm       # llm/ tests with -race (no Redis needed)
make test-local     # local/ tests with -race (offline httptest mock upstream)
make test-gateway   # gateway/ tests with -race (Redis tests require redis-server >= 7.4)
make fuzz           # 60s mask/restore round-trip fuzz test
make fuzz-stream    # 60s bounded streaming-restore fuzz test
make local          # build local/build/rmask
make app            # test + build universal app/build/bin/Rmask.app
make gateway        # build gateway/build/rmask-gateway
```

**Verified Locally (no claim of unrun checks)**
- **2026-12-20**: Offline isolated mock closed-loop test with `local/build/rmask` (temporary dir, loopback mock upstream, zero external traffic): upstream received only `RMASK_PASSWORD_*` / `RMASK_TOKEN_*` placeholders (no plaintext), client received exact restored response, `--audit -` logged counts only with zero secret or auth leakage; non-forwarding reject probe (`__rmask_probe__`) against `Rmask-dev` GUI proxy `127.0.0.1:8787` returned `400 unknown_field` and incremented `stats.db` (`requests +1`, `rejected +1`, `forwarded +0`).
- **2026-12-17**: `go test -race ./...` passed for `core`, `llm`, `local`, `gateway` (182 tests, Redis 8.0.1), and `app` (release + `rmaskdev`); `make fuzz-stream` 60s (~12.95M execs, 0 failures); `FuzzRoundTrip` (~500k execs, 0 failures); 200k-mapping scope benchmark (cold cache ~1.2s, warm cache p50 2.07 ms); `npx tsc --noEmit` passed; universal `Rmask.app` built.
- **2026-12-20 (UI & SQLite stats)**: Redesigned Workbench and Local Proxy pages visually verified in headless Chromium (`1280×800`) in both Chinese and English; `make test` and `make test-local` passed.

**Not Verified Yet**
- Real Claude Code / Codex CLI / Anthropic & OpenAI SDK traffic through `rmask serve` or `rmask-gateway` (offline Codex `0.174.0` ChatGPT-subscription probe identified protocol allowlist gaps on `client_metadata`, `namespace` tools, and `web_search`).
- Launching the release-signed `Rmask.app` with real Keychain item `local-kek-v1`, re-measuring "zero network sockets while proxy is off" on the packaged build, native window click tests, Redis failover injection, and 8,192-reuse limit load test.
- Module paths (`rmask/core`, `rmask/llm`) are local modules (`replace` in `go.mod`), not yet published for `go get`.

See [docs/architecture.md](docs/architecture.md), [docs/engineering-standards.md](docs/engineering-standards.md), [docs/integration.md](docs/integration.md), and [docs/gateway-plan.md](docs/gateway-plan.md) (in Chinese) for full details.

</details>

## Roadmap

- **Outbound LLM calls as the primary defense line**: Intercepting at the outbound LLM layer protects against secrets pulled from files, shell output, or prior context — regardless of entry point.
- **Windows desktop support** (planned later; `core/`, `llm/`, and `local/` are already OS-independent).
- **Codex / newer client protocol compatibility**: Expand `llm/protocol` allowlists safely for newer OpenAI Responses tool types and fields.
- **Reference gateway ideas** (unscheduled): KMS / Vault Transit keys, optional Postgres backend, OIDC/admin API, Gemini / Bedrock / Vertex protocols.
- **Local model detector plugin**: Optional on-device model implementing `detect.Detector` (positions & confidence only; deterministic masking remains in `engine`).

## Contributing

Contributions are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md). Please run the relevant checks for the modules you touch and report honestly what was verified and what was not.

## Security

Please report vulnerabilities privately through GitHub's **Security → Report a vulnerability** tab. Never paste real keys, tokens, or vault files into public issues. See [SECURITY.md](SECURITY.md).

## License

Released under the [MIT License](LICENSE).

## Acknowledgements

Part of the detection rules and corpus were adapted from [yetone/magpie](https://github.com/yetone/magpie) `internal/redact` (MIT, see [third_party/MAGPIE_LICENSE](third_party/MAGPIE_LICENSE)).
