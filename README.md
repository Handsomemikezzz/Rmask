<p align="center">
  <img src="app/build/appicon.png" alt="Rmask" width="128" height="128">
</p>

<h1 align="center">Rmask</h1>

<p align="center"><b>Protect your secrets before sharing with AI.</b></p>

<p align="center">
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-blue.svg"></a>
  <img alt="Platform: macOS" src="https://img.shields.io/badge/platform-macOS-lightgrey.svg">
  <img alt="Go: 1.24 (core), 1.26 (app)" src="https://img.shields.io/badge/Go-1.24%20(core)%20%7C%201.26%20(app)-00ADD8.svg">
</p>

<p align="center"><b>English</b> | <a href="README.zh-CN.md">简体中文</a></p>

## Why Rmask

Rmask is a local-first tool for masking sensitive information. Before you hand configuration, code or logs to an AI agent, Rmask replaces passwords, tokens and API keys with placeholders. When the agent is done, you paste its reply back, and Rmask puts the original values back in place by placeholder; every other change the agent made is kept as written.

## How it works

```
Paste → Mask → Copy → AI Agent → Paste → Restore
```

1. **Mask**: paste configuration, code or logs. Passwords, tokens, API keys and the like are replaced with placeholders of the form `RMASK_<KIND>_<id>`. The mapping between placeholder and original value is written to an encrypted vault on your machine only when you copy.
2. **Give it to the agent**: hand the result to the AI agent. It only sees placeholders.
3. **Restore**: paste the agent's reply back. Rmask puts the original values back by placeholder, and the agent's changes to everything else are kept as written.

This release delivers three parts:

- **Rmask Core** (`core/`): a standalone Go module with no third-party dependencies. It contains detection, masking, restoring and the encrypted vault. It does not depend on the app, the gateway, the UI or macOS, and both product forms below share it.
- **Rmask App** (`app/`): a standalone macOS application (Wails v2 + React) for individuals, used offline.
- **Rmask Gateway** (`gateway/`): a multi-tenant outbound LLM masking gateway for deployment inside a team. It supports Anthropic Messages, OpenAI Chat Completions and OpenAI Responses. Clients connect by pointing their base URL at the gateway: requests are masked before they leave, and model replies are restored according to authorization. Mappings are isolated per tenant and user, encrypted and kept in Redis. It evolves alongside the personal app and shares `core/`. Design, security model and implementation status: [docs/gateway-plan.md](docs/gateway-plan.md) (in Chinese).

## Features

- Detects vendor credential formats, fields named like secrets, passwords in URLs, and personal information (phone numbers, email addresses, ID numbers, US SSNs, passport numbers, bank card numbers). Values that merely look random are only suggested.
- Placeholders have the form `RMASK_<KIND>_<id>` and contain only letters, digits and underscores. Only the value itself is replaced; quotes, indentation, comments and whitespace stay as they were.
- Restoring only recognises exact placeholders and keeps the agent's other changes. Placeholders that cannot be restored are reported one by one with a reason; nothing is guessed.
- Fails closed: if a detector fails or a self-check does not pass, there is no output and nothing is copied.
- An encrypted local vault (AES-256-GCM) whose key is kept in the macOS login Keychain; the retention limit can be chosen in Settings.
- Configurable detection rules: what to do per kind of value, "always mask" words, "never mask" values, and custom rules.
- Restored text is copied with the Concealed marker, and the clipboard is cleared after 60 seconds by default.
- Everything is processed on your machine; the app makes no network requests.
- The UI and native menu are available in Chinese and English.

## Install (build from source)

There are no prebuilt releases yet (no GitHub Release), so Rmask has to be built from source. Requirements (taken from `core/go.mod`, `app/go.mod`, `app/wails.json`, `app/build/darwin/Info.plist` and the `Makefile`):

- macOS. The app bundle declares 11.0 as its minimum system version (`LSMinimumSystemVersion`). Core itself is cross-platform; the app supports macOS only.
- Go: `core/` declares 1.24 and `app/` declares 1.26.0.
- Node.js and npm: the frontend uses Vite 7 and TypeScript. `wails build` runs `npm install` and `npm run build` by itself, as configured in `app/wails.json`.
- Wails CLI v2: `app/go.mod` depends on Wails v2.17.1. The `Makefile` uses `$(go env GOPATH)/bin/wails` by default; pass `make WAILS=/path/to/wails …` to use another location.
- A C toolchain that can build cgo code: the key is read and written through Security.framework via cgo (for example the Xcode command line tools).

```bash
git clone https://github.com/Handsomemikezzz/Rmask.git
cd Rmask
make app          # builds app/build/bin/Rmask.app (universal) once the tests pass
open app/build/bin/Rmask.app
```

## Usage

The window has two panes: input on the left (with a Mask / Restore switch above it) and the result on the right, with Copy at the top right.

1. **Mask** (⌘1): paste your content. The left pane highlights the sensitive values it found and the right pane shows the masked result live.
   - Click a highlight in the result to "keep the original"; click again to mask it again. A dashed blue underline is a low-confidence suggestion, not masked by default; click it to mask it.
   - Select text on the left and press ⌘M to mask it by hand (every occurrence in the text).
   - The mapping is **written to the vault only when you copy** (⌘↵); if writing fails, nothing is copied.
2. Hand the result to the agent.
3. **Restore** (⌘2): paste the agent's reply (outside an input box, just press ⌘V; content containing placeholders goes to Restore automatically). A red frame on the right pane means it contains real credentials. Real values are shown as `••• field •••` by default and only appear when you click the eye icon. Placeholders that cannot be restored are marked red and left as they are; hover to see why.
4. The **vault** (⌘3) and **Settings** (⌘,) open from the menu; Esc or "Back" returns to the main view. The vault shows only hints such as `sk-•••• (48)`. You can delete a single mapping, one masking run, or clear everything, and you are told "the related content can no longer be restored" before deleting.
5. **Language**: the UI and the native menu support Chinese and English. Switch in Settings or follow the system; the choice is saved in `settings.json`. The placeholder format does not depend on the language.

Other commands: `make dev` (UI development, see [Development](#development)), `make test`, `make fuzz`.

## Security model

- Everything is processed on your machine. The app makes no network requests and has no analytics or remote resources (the build ships a `default-src 'self'` CSP).
- The log level is Error, and no text or value is ever logged.
- Masked and restored results are clearly different in the UI (green placeholders versus a red frame and a red copy button). Restored values are hidden by default, and the Go side hands a value to the UI only when you click to show or copy it.
- When a restored result is copied: it is marked with types such as `org.nspasteboard.ConcealedType` (mainstream clipboard managers skip it), and the clipboard is cleared after 60 seconds by default (unless something else was copied in the meantime). It is also cleared when the app quits.
- Placeholders made during the preview exist only in memory; they are written to the vault when you copy.

**Detection boundary (important)**: the rules cannot recognise all sensitive information. Short passwords without a field name, names, addresses, other business data, internal hostnames, company code names and the like are not detected by default; numbers that have no field name and no specific format (for example landline numbers without separators, or card numbers with a wrong check digit) are not detected either. Check the result before you share it, and mask by hand with ⌘M when needed.

Where the data lives and how it is protected is described in [Local storage](#local-storage); the limits of the current release are in [Known limitations](#known-limitations).

## Local storage

- `~/Library/Application Support/Rmask/vault.bin`: `RMV1` + nonce + AES-256-GCM ciphertext (the AAD binds the version). The folder is 0700 and the file 0600; writes are atomic (temporary file + fsync + rename); if a write fails, the in-memory state is rolled back.
- The key is 32 random bytes kept in the login Keychain (service `dev.rmask.vault`). The item can be read by programs running as you without a prompt, so updating or rebuilding the app does not ask for the login password. If the vault file exists but the key is missing or does not match, the file is **not overwritten**: the app offers to retry or to "start a new vault" (the old file is renamed and kept).
- Old files that cannot be opened: "start a new vault" or "reset rules" renames an unreadable `vault.bin` / `policy.bin` to `*.unreadable-<time>` and keeps it; it is never deleted automatically. In Settings you can see how many such files there are and how big they are, and delete them by hand. Deleting cannot be undone, and the placeholders that belong to them can then never be restored.
- Not persisted: the pasted original text, the agent's reply, the restored result. `settings.json` holds only the clipboard clear delay and the UI language.
- **Detection rules** `policy.bin` (in the same folder as `vault.bin`): what to do for each kind of value (mask / suggest only / off), the "always mask" words, the "never mask" values, and custom rules. These word lists can themselves be sensitive, so they are not kept in `settings.json` but encrypted separately: `RMP1` + nonce + AES-256-GCM ciphertext (the AAD binds the version). The key is derived from the vault's 32-byte key with HMAC-SHA256 (domain separation; the vault key is not reused directly), and writes are atomic with mode 0600. The 5 credential kinds (password, API key, token, secret, private key) cannot be turned off; words and rules have length and count limits, and the error messages from a failed check contain no word or rule content. When the file does not exist, the default rules are used (everything masked, heuristic suggestions on). **If the file is corrupt or the key does not match, it fails closed**: masking, preview and copy are all refused, the status carries a fixed `policyError`, and the file is left as it is. Only when the user chooses "Reset" in Settings is it renamed to `policy.bin.unreadable-<time>` and started again from the defaults (losing the "always mask" words would mean leaking, so it is never rebuilt automatically). "Start a new vault" changes the key, and renames the old `policy.bin` and keeps it too.
- **Retention**: a new vault targets 2000 entries by default; Settings offers 200 / 2000 / 200000 (the upper limit is 200000). Entries are evicted by least recent use, and **the mappings involved in the most recent copy are never evicted**, so a single masking run with more values than the target can still be fully restored (the vault then temporarily exceeds the target). The target is saved in `vault.bin`; an existing vault keeps its target until you choose another one in Settings. Values already in the vault are grouped by length and found with a rolling hash in a single scan of the text, so preview time grows with the text length and the number of distinct lengths, and hardly at all with the number of entries; but every copy rewrites the whole vault file. Measured with 200000 entries: the vault file is about 36 MB, a copy takes about 0.3 seconds, and previewing 7 KB / 100 KB / 1 MB of text takes about 0.06 / 0.14 / 0.9 seconds. The number of evicted entries is reported in the notice after copying.

## Engine behavior

- **Detection**: vendor formats → high confidence; fields named like secrets → high or medium confidence depending on the shape of the value; the random-string heuristic → low confidence (suggestion only).
- **Personal information**: mobile and telephone numbers (Chinese mobile numbers, `+country code`, US numbers), email addresses, ID card numbers, US SSNs, passport numbers, bank card numbers (including IBAN); the placeholders are `RMASK_PHONE_` / `EMAIL` / `ID_NUMBER` / `BANK_CARD`. Without a field name, only sufficiently specific formats are recognised: Chinese mobile numbers, ID card numbers with a valid area code and birth date (a correct check digit gives high confidence), and card numbers with a card-scheme prefix that pass the Luhn check. Under field names such as `mobile`, `idCard`, `bank_card`, `手机号`, `身份证号` and `银行卡号`, only the shape is checked, so test data with a wrong check digit is masked too. Timestamps, snowflake IDs, order numbers, IPs, version numbers, `git@host:repo` and the like are not masked.
- **URL passwords**: when the password in `scheme://user:pass@host` contains an unencoded `@`, the last `@` is taken as the host separator and the whole password is masked together.
- **Repeated values**: once a value is masked, its other occurrences in the same text are replaced too (with the same placeholder); a value that was masked earlier and is still in the vault is also replaced with its original placeholder in new text. This is done only for "sufficiently distinctive" values (letters plus digits/symbols, or 16 characters or more), so that `password: sunshine` does not replace every "sunshine" in the body text.
- **Format preservation**: only the value itself is replaced; quotes, indentation, comments and whitespace stay as they were. Overlapping findings are merged into one range, so no half of a value is left behind.
- **Restoring**: only exact placeholders are restored (letter case may change and they may be glued to other text); everything outside placeholders is kept as the agent wrote it. Cases that cannot be restored are reported one by one and left as they are; nothing is guessed:
  - `not-found`: it is not in the vault (deleted, cleaned up by the retention policy, or from another machine)
  - `kind-changed`: the id exists but the kind label was changed
  - `damaged`: it starts with `RMASK_` but is incomplete
- **Fail closed**: if any detector reports an error, the whole run fails with no output. After the result is produced, two self-checks run: no masked value may remain in the output, and `Restore(output) == Restore(input)`. If either fails, `ErrUnsafe` is returned and the app copies nothing. Error messages contain neither the original text nor values.
- **Log redaction**: `engine.Redact` irreversibly replaces values with `[REDACTED:KIND]`, creates no mapping, and returns a stand-in text for the whole input if scanning fails.

## Architecture

```
core/                      rmask/core (Go 1.24, standard library only)
  detect/   Detector interface + rule detector + entropy heuristic detector (return positions only, never change the text)
  engine/   Analyze (mask + self-check), Restore, Redact (log redaction), placeholder format
  vault/    AES-256-GCM encrypted single-file vault, KeyProvider interface, retention policy
  policy/   detection rules (per-kind action, always-mask words, never-mask values, custom rules) + encrypted storage
app/                       rmask/app (Wails v2.17)
  app.go            the API the UI calls; preview placeholder cache; automatic clipboard clearing
  menu.go           native menu (rebuilt for the UI language); locale_darwin.go reads the system's preferred language
  keychain_darwin.go  the vault key lives in the macOS Keychain (cgo / Security.framework)
  clipboard_darwin.go NSPasteboard; restored results carry Concealed/Transient markers
  devkey.go         only with -tags rmaskdev: the key lives in Rmask-dev/dev.key + a separate Rmask-dev folder
  frontend/         React + TypeScript, no remote resources at runtime, a strict CSP injected at build time; i18n.tsx holds the Chinese and English strings
gateway/                   rmask/gateway (Go 1.24; depends on go-redis, yaml.v3)
  cmd/rmask-gateway/  entry point: loads configuration, checks the Redis deployment, serves HTTP (listens on 127.0.0.1:8080 by default)
  internal/protocol/  adapters for the three protocols: field allowlists, logical-value decoding, per-block streaming restore
  internal/proxy/     request flow: authenticate → mask → atomic commit → forward → restore
  internal/store/     Redis (atomic commits in Lua) and an explicitly enabled in-memory store
  internal/known/ keys/ authn/ authz/ config/ audit/  known-value matcher, key derivation, identity, restore authorization, configuration, plaintext-free audit
```

**Design principle: detectors identify, deterministic code masks and restores.** `detect.Detector` only returns `Finding{Start, End, Kind, Confidence, …}`; replacing, de-duplicating, assigning placeholders and restoring all happen deterministically in `engine`. A future Decision Model or local model only has to implement the same interface; it cannot rewrite the original text directly.

The architecture ownership and engineering standards in `docs/` are written in Chinese: [docs/architecture.md](docs/architecture.md) and [docs/engineering-standards.md](docs/engineering-standards.md).

### Technology choices

| Choice | Conclusion |
|---|---|
| **Go Core** | Magpie is itself written in Go, so its rules and validation logic can be ported directly; a single static binary is a very good fit for a future MCP server; the standard library ships AES-GCM and crypto/rand. |
| **Wails v2** (instead of Electron) | Uses the system WKWebView, so the package is about 17 MB (universal); the backend is in the same language as Core and is called in-process, with no local HTTP port; supports a native menu, a hidden title bar and a frosted-glass sidebar. |
| **Single-file encrypted storage** (instead of SQLite) | The data is a few dozen key-value pairs, and one atomically written encrypted file is enough; no extra dependency and no service, and the whole file (placeholders and field names included) is inside the ciphertext. |
| **Keychain** (calling Security.framework directly through cgo) | Does not go through the `security` command line (so the key never shows up in process arguments). |

### Reuse of Magpie and what was redesigned

Based on [yetone/magpie](https://github.com/yetone/magpie) `internal/redact` (MIT, see `third_party/MAGPIE_LICENSE`; the ported files say so in their headers).

- **Ported directly**: the table of vendor credential formats (sk-, ghp_, glpat-, AIza, xox, Stripe, AWS, PEM, JWT, Cloudflare and others), the URL userinfo password rule and `hiddenInURL`, false-positive guards such as `notASlug` / `notAVariable`, the secret field-name list with exceptions such as `sort_key` / `public_key`, the CJK "密码：" style rules, and part of the evaluation cases (see `core/engine/corpus_test.go`).
- **Redesigned**:
  - **Field value parsing**: Magpie matches "name + value" with one regular expression whose value character set is fixed, so a value like `"p@ss w0rd;$x"` is cut off and partly leaks. Rmask finds the field name first and then parses the value by its quoting and escaping rules (JSON-escaped strings, YAML, .env, TOML, XML, CLI arguments, HTTP headers, K8s `name/value`, connection strings).
  - **Placeholders**: Magpie designed `{{KIND_hash}}` for a gateway (deterministic through HMAC, kept in memory). Rmask uses `RMASK_<KIND>_<id>`: a random id, stored in the encrypted vault; it contains only letters, digits and underscores, so it is safe in YAML / JSON / .env / shell / URLs / template engines / Markdown; the id always contains a digit, so that two glued placeholders are not misparsed (a problem found by fuzzing).
  - **No global state**: Magpie's redact package has a global mapping table; Rmask Core gets mappings through the `Mappings` / `Source` interfaces and can serve several callers at once.
  - Gateway-related capabilities (streaming restore, tool-call JSON, routing cache, models) are not implemented; personal-information detection is Rmask's own (`core/detect/pii.go`), and Magpie's PII part was not ported.

## Verified

These results come from runs on a local machine; there is no CI.

- `core`: the detection corpus (.env / YAML / JSON / escaped JSON / Python / JS / Go / curl / HTTP headers / logs / Chinese / PEM / XML / TOML / connection strings / vendor tokens / Chinese and English personal information, plus a set of samples that must not be masked, including timestamps, snowflake IDs, order numbers, IPs, `git@host:repo` and `pkg@version`: git SHAs, sha256, UUIDs, version numbers, `max_tokens`, placeholder examples and so on), with every case checked for a byte-for-byte identical round trip; repeated values, known values across texts, ignore / manual, suggestions, existing placeholders, placeholder uniqueness, detector failure, out-of-range results, mapping inconsistency triggering the safety check, overlap merging, restore tolerance and problem reports, vault encryption / reopening / wrong key / retention policy / delete / clear / rollback on write failure. `FuzzRoundTrip` ran about 500,000 executions with no failure.
- The packaged app (real Keychain): mask and copy → quit completely → relaunch → paste a reply in which a field name was changed and a line added → all 7 placeholders were restored, byte for byte as expected; none of the original values, placeholders or field names can be found in `vault.bin`; after restoring, the clipboard carries the Concealed marker and was cleared after 60 seconds; the running process has no network socket at all.
- `gateway` (local machine, Redis 8.0.1): `make test-gateway` (`go test -race`, 9 packages) passed. The tests cover:
  - round trips through a mock upstream for all three protocols (streaming and non-streaming);
  - logical-value identity and double escaping;
  - per-block tool authorization, including the final copies in `response.failed` / `response.incomplete`;
  - Responses continuation ownership;
  - six gateway instances sharing one Redis scope and converging on one mapping;
  - one request reusing 640 earlier values;
  - a lease keeping an open stream's mappings from eviction;
  - lost-acknowledgement injection and a Redis process restart;
  - no plaintext in audit records or in the store.

  `FuzzStreamRestore` ran for 10 seconds and `FuzzRoundTrip` for 15 seconds, with no failure.

  A scope of 200,000 mappings (same machine, unix socket, timed in process):
  - first request on a cold cache: 1.18–1.40 s;
  - warm reuse-only requests: p50 2.31 ms, p95 4.32 ms, p99 6.54 ms;
  - four tenants concurrently: 759 requests/s, p99 82.32 ms.

  Full numbers: [docs/gateway-plan.md §8.3](docs/gateway-plan.md#83-本机实测20-万条作用域真实-redis-8).
- **Not yet verified for the gateway**: replay with the real Anthropic / OpenAI SDKs (`TestSDKReplay` is skipped by default), per-model compatibility of extended thinking, Redis failover injection, and a load test at the 8192-reuse limit.

## Development

`make dev` runs with `-tags rmaskdev`: it uses a separate `Rmask-dev` data folder and never touches the Keychain or the real vault (otherwise every rebuild would trigger a Keychain authorisation prompt because the code signature changes). The key is kept in `Rmask-dev/dev.key` and survives a restart; that file sits in the same folder as the vault, so a development vault is not protected by encryption in any meaningful way and is for development only. After upgrading from an older version (random in-process key), the first launch needs one new vault again. Open `http://localhost:34115` in a browser to debug the same backend.

Common commands (see the `Makefile`):

- `make test`: Go tests for core and app, including the app tests with the `rmaskdev` tag (no frontend type check).
- `cd app/frontend && npx tsc --noEmit`: frontend type check (run `npm install` in `app/frontend` first; `make app` also runs it).
- `make fuzz`: the mask/restore round-trip fuzz test for 60 seconds.
- `make dev`: see above.
- `make app`: runs `make test`, then builds the universal `Rmask.app`.
- `make test-gateway`: gateway tests (`go test -race`); the Redis tests need a local `redis-server` 7.4 or later. `make test` does not include the gateway.
- `make fuzz-stream`: the bounded streaming-restore fuzz test for 60 seconds.
- `make gateway`: builds `gateway/build/rmask-gateway`. At run time Redis must be 7.4 or later with `maxmemory-policy noeviction` and `appendonly yes`, or the gateway refuses to start. The in-memory store is used only when `storage.backend: memory` is set explicitly, and it loses every mapping on restart. The gateway serves plain HTTP only; in production, put TLS termination in front of it and keep it on an isolated network.
- 200,000-mapping load test: `cd gateway && RMASK_BENCH_200K=1 go test ./internal/proxy -run TestBench200kScope -v -timeout 30m`.

## Known limitations

- The app is ad-hoc signed, and the Keychain identifies an app by its code signature. A key item written by an older version trusts only the build that wrote it, so the first launch after upgrading still asks for the login password once; after that Rmask rewrites the item with the same key (delete, then write, without a prompt) and does not ask again. Proper distribution needs Developer ID signing and notarization.
- While the app runs, the vault is decrypted and held in memory (for value → placeholder reuse and restoring).
- When an agent moves a value into another format (for example YAML → JSON), values that contain quotes, backslashes or spaces may need their escaping adjusted by hand; the UI flags such entries.
- Cases such as `kind-changed` are not repaired automatically; the user has to change the placeholder back.
- macOS only; Core itself is cross-platform.

## Roadmap: models and MCP

- **The main line of defense is now the outbound LLM gateway**: an MCP server can only mask at tool entry points, so it cannot stop plaintext the agent obtains by reading files, running terminal commands or from context it already holds. The gateway intercepts that plaintext at the moment it would leave in an LLM request. It covers only the LLM path; other network requests the agent makes on its own (for example `curl` in a terminal) still need company egress controls. See [docs/gateway-plan.md](docs/gateway-plan.md).
- **What comes next for the gateway**:
  - V1: keys held in a KMS or Vault Transit, optional PG storage, OIDC and an admin API;
  - V2: more protocols (Gemini, Bedrock, Vertex) and protocol-independent `/v1/mask` and `/v1/restore` (also bound by restore permissions).
- **Model integration**: implement `detect.Detector`; a model only returns positions and confidence, and replacing and restoring are still done by the engine. If a detector reports an error, the whole run fails; it never degrades to "unmasked output". A model should run locally by default; if a remote or user-hosted model service is connected, that service has to be made an explicit trust boundary, and the original text should not be sent to a remote by default.
- **MCP server**: no longer the main path. If one is built later, it can use `rmask/core` directly (`engine` + `vault`, with `vault.StaticKey` or a custom `KeyProvider`), and it still has to meet these requirements: the vault is not exposed to the agent through any tool, and restoring happens in a trusted execution layer that does not return plaintext to the agent. Not implemented in this release.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). The project rules and acceptance requirements are in [AGENTS.md](AGENTS.md) and [docs/engineering-standards.md](docs/engineering-standards.md).

## Security

Please report vulnerabilities privately through GitHub's private vulnerability reporting, and do not paste real secrets into public issues. See [SECURITY.md](SECURITY.md).

## License

Rmask is released under the [MIT License](LICENSE).

## Acknowledgements

Part of the detection rules is ported from [yetone/magpie](https://github.com/yetone/magpie) `internal/redact` (MIT; see [third_party/MAGPIE_LICENSE](third_party/MAGPIE_LICENSE); the ported files say so in their headers). What was ported and what was redesigned is described under [Reuse of Magpie and what was redesigned](#reuse-of-magpie-and-what-was-redesigned) in the Architecture section.
