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

Rmask is a local-first tool for masking sensitive information. Before content goes to an AI, Rmask replaces passwords, tokens, API keys and personal information with placeholders; when the AI's reply comes back, Rmask puts the original values back by placeholder, and every other change the AI made is kept as written. The model never sees the original values.

What Rmask provides is a **masking capability**: an engine that detects, masks and restores, a reusable masking library for LLM protocols, a masking service that runs on your own machine, and a macOS app (Windows is not supported yet). Rmask does not build plugins for other companies' gateways. Teams that want Rmask in their own gateway can import the library directly, or put the local service (or a service they deploy themselves) in front of their gateway, and choose the integration that suits them.

## Three ways to use Rmask

| Way | For whom | How |
|---|---|---|
| **macOS app** (`app/`) | Individual developers | Manual "paste to mask / paste to restore"; the app can also run a built-in local proxy (off by default) |
| **Local service** `rmask serve` (`local/`) | Developers using Claude Code, Codex or the Anthropic / OpenAI SDKs | Point `ANTHROPIC_BASE_URL` / `OPENAI_BASE_URL` at `http://127.0.0.1:8787`; requests are masked before they leave, and answers are restored before they reach the client |
| **Library** `rmask/llm` (`llm/`) | Integrators who need masking inside their own program or gateway | Call the filter transaction `filter.Begin` → forward → restore in your own code; or, without code, put the local service in front of your gateway |

In addition, `gateway/` is a **multi-tenant reference deployment** built on `rmask/llm`: virtual-key authentication, YAML configuration, Redis storage and upstream credentials held per tenant, for Anthropic Messages, OpenAI Chat Completions and OpenAI Responses. It shows how an enterprise deployment can use the library; its design, security model and implementation status are in [docs/gateway-plan.md](docs/gateway-plan.md).

All four share `core/` (detection, masking, restoring and the encrypted vault, standard library only) and the placeholder contract `RMASK_<KIND>_<id>`.

## How it works

The app's manual flow:

```
Paste → Mask → Copy → AI Agent → Paste → Restore
```

1. **Mask**: paste configuration, code or logs. Passwords, tokens, API keys and the like are replaced with placeholders of the form `RMASK_<KIND>_<id>`. The mapping between placeholder and original value is written to an encrypted vault on your machine only when you copy.
2. **Give it to the agent**: hand the result to the AI agent. It only sees placeholders.
3. **Restore**: paste the agent's reply back. Rmask puts the original values back by placeholder, and the agent's changes to everything else are kept as written.

The flow of the local service and the local proxy:

```
LLM client → 127.0.0.1:8787 (mask → mappings written to disk first → forward) → Anthropic / OpenAI → restore → LLM client
```

Requests from the client are decoded by protocol on your machine, sensitive values in text fields are replaced with placeholders, and the request is forwarded upstream only after the mappings are encrypted and written locally; the upstream's answer (streaming included) is restored block by block before it goes back to the client. The client's own API key is passed on unchanged; Rmask does not store it.

## Features

- Detects vendor credential formats, fields named like secrets, passwords in URLs, and personal information (mobile and telephone numbers, email addresses, ID card numbers, US SSNs, passport numbers, bank card numbers); values that merely look random are offered as suggestions only.
- Placeholders have the form `RMASK_<KIND>_<id>` and contain only letters, digits and underscores. Only the value itself is replaced; quotes, indentation, comments and whitespace stay as they were.
- Restoring recognises exact placeholders only and keeps the agent's other edits; every placeholder that cannot be restored is reported with a reason, and nothing is guessed.
- Fails closed: if a detector reports an error or the self-check does not pass, the app produces no output and copies nothing; the local service refuses the request and sends nothing upstream.
- The app's encrypted local vault (AES-256-GCM), with its key in the macOS login Keychain; how many entries to keep can be chosen in Settings.
- Configurable detection rules: what to do for each kind of value, words that are always masked, values that are never masked, and custom rules. The app's local proxy uses the same rules.
- Restored results are copied with a Concealed marker, and the clipboard is cleared after 60 seconds by default.
- The local service supports Anthropic Messages (including `count_tokens`), OpenAI Chat Completions and OpenAI Responses, streaming and non-streaming; JSON inside tool arguments is masked and restored by its logical value.
- Everything is processed on your machine. The app itself has no analytics and loads no remote resources; only after you turn the local proxy on does the app listen on a loopback address and forward masked requests to the configured upstreams.
- The UI and the native menu are available in Chinese and English.

## Install (build from source)

There are no prebuilt releases yet (no GitHub Release), so Rmask has to be built from source. Requirements (taken from each module's `go.mod`, `app/wails.json`, `app/build/darwin/Info.plist` and the `Makefile`):

- macOS. The app bundle declares 11.0 as its minimum system version (`LSMinimumSystemVersion`). `core/`, `llm/` and `local/` do not depend on macOS themselves; the app supports macOS only. The local service has so far been run and verified on macOS only.
- Go: `core/`, `llm/`, `local/` and `gateway/` declare 1.24; `app/` declares 1.26.0.
- Building only the local service needs nothing but Go. Building the app also needs:
  - Node.js and npm: the frontend uses Vite 7 and TypeScript. `wails build` runs `npm install` and `npm run build` by itself, as configured in `app/wails.json`.
  - Wails CLI v2: `app/go.mod` depends on Wails v2.17.1. The `Makefile` uses `$(go env GOPATH)/bin/wails` by default; pass `make WAILS=/path/to/wails …` to use another location.
  - A C toolchain that can build cgo code: keys are read and written through Security.framework via cgo (for example the Xcode command line tools).

```bash
git clone https://github.com/Handsomemikezzz/Rmask.git
cd Rmask
make app          # builds app/build/bin/Rmask.app (universal) once the tests pass
make local        # builds the local service, local/build/rmask
```

## Usage

### macOS app: paste to mask and restore

```bash
make app          # builds app/build/bin/Rmask.app (universal) once the tests pass
open app/build/bin/Rmask.app
```

The window has two panes: input on the left (with a Mask / Restore switch above it) and the result on the right, with Copy at the top right.

1. **Mask** (⌘1): paste your content. The left pane highlights the sensitive values it found and the right pane shows the masked result live.
   - Click a highlight in the result to "keep the original"; click again to mask it again. A dashed blue underline is a low-confidence suggestion, not masked by default; click it to mask it.
   - Select text on the left and press ⌘M to mask it by hand (every occurrence in the text).
   - The mapping is **written to the vault only when you copy** (⌘↵); if writing fails, nothing is copied.
2. Hand the result to the agent.
3. **Restore** (⌘2): paste the agent's reply (outside an input box, just press ⌘V; content containing placeholders goes to Restore automatically). A red frame on the right pane means it contains real credentials. Real values are shown as `••• field •••` by default and only appear when you click the eye icon. Placeholders that cannot be restored are marked red and left as they are; hover to see why.
4. The **vault** (⌘3), the **local proxy** (⌘4) and **Settings** (⌘,) open from the menu; Esc or "Back" returns to the main view. The vault shows only hints such as `sk-•••• (48)`. You can delete a single mapping, one masking run, or clear everything, and you are told "the related content can no longer be restored" before deleting.
5. **Language**: the UI and the native menu support Chinese and English. Switch in Settings or follow the system; the choice is saved in `settings.json`. The placeholder format does not depend on the language.

### macOS app: built-in local proxy

The "Local proxy" page (⌘4) has a switch that is **off by default**. Once you turn it on, the app listens on `127.0.0.1:<port>` (8787 by default; any port from 1024 to 65535) and behaves like `rmask serve` below, with these differences:

- It uses the detection rules set in the app. If the rules cannot be read, the proxy does not start; it never falls back to the default rules. When you change the rules in Settings, a running proxy restarts with the new rules; if the new rules weaken credential masking (for example, a "never mask" value would be matched by a credential rule), the proxy stops.
- The upstreams are fixed to `https://api.anthropic.com` and `https://api.openai.com` and cannot be changed in the UI.
- Its data lives in `local/` inside the app's data folder; in the release build its key-encryption key (KEK) is in the Keychain item `local-kek-v1` (see [Local storage](#local-storage)).
- The page shows the listening address, the environment variables to copy, and counters since the app started (requests, forwarded and restored, refused or failed, values masked, placeholders restored and not found); counts only.
- The switch and the port are saved in `settings.json`; a proxy that is on starts with the app and stops when the app quits.
- When it fails to start (port in use, Keychain access refused, the data folder in use by another instance, a damaged mapping journal and so on), the page shows why, the proxy stays off, and the data files are left as they are.

The app and `rmask serve` both use port 8787 by default; to run both at once, give one of them another port. Their data folders are different and their mappings are not shared.

### Local service: `rmask serve`

```bash
make local                      # builds local/build/rmask
local/build/rmask serve         # listens on 127.0.0.1:8787 by default
eval "$(local/build/rmask env)" # in another terminal, sets the two variables below
```

`rmask env` prints:

```bash
export ANTHROPIC_BASE_URL=http://127.0.0.1:8787
export OPENAI_BASE_URL=http://127.0.0.1:8787/v1
```

After that, clients that read these variables (Claude Code, Codex, the Anthropic / OpenAI SDKs and so on) send their requests to the local service. **Note: real Claude Code, Codex and SDK runs through the local service have not been verified yet**; see [Verified](#verified) and [Known limitations](#known-limitations).

- **Endpoints**: only `POST /v1/messages`, `/v1/messages/count_tokens`, `/v1/chat/completions` and `/v1/responses` are accepted; any other path gets 404 and is not forwarded. On the Anthropic endpoints, `?beta=true` (added by the Anthropic SDKs' beta client) is forwarded as is; any other query gets 400.
- **Credentials**: the client's own `x-api-key` or `Authorization` (bearer tokens included) is passed to the upstream unchanged and never written to logs, audit records or disk. A request without credentials is forwarded as it is, and the upstream answers 401.
- **Local requests only**: by default the service listens on a loopback address only; requests whose `Host` is not `localhost` or a loopback IP, and requests with an `Origin` header (cross-site requests from a browser), get 403.
- **Restoring**: placeholders in text and tool arguments are restored by default; `--deny-restore-tool NAME` (repeatable) keeps the named tool's arguments masked.
- **Media that cannot be scanned** (images, PDFs and the like): forwarded as is and counted by default; `--reject-unscanned-media` refuses such requests instead.
- **Detection rules**: `rmask serve` uses the built-in default rules; there is currently no flag for custom rules.
- **Other flags**: `--listen ADDR`, `--data-dir DIR`, `--anthropic-upstream URL`, `--openai-upstream URL` (https, or http on a loopback address; without `/v1`), `--audit FILE|-` (one JSON line per request, without values), `--allow-non-loopback` (allows listening on non-loopback addresses: anyone who can reach the port can use the service and receive restored values).
- **Data folder**: `os.UserConfigDir()/rmask-local` by default (`~/Library/Application Support/rmask-local` on macOS), separate from the app's data folder; only one process can use a data folder at a time.
- Stop it with Ctrl-C or SIGTERM; requests in flight get up to 10 seconds to finish.

### Integrating with your own program or gateway

When you don't want to run a service on your machine and need masking inside your own program or gateway, there are two ways:

1. **Import the library `rmask/llm`** (Go, depends only on the standard library and `rmask/core`). Its core is the filter transaction in `llm/filter`: `Begin` decodes, masks, commits the mappings and verifies, and only once it returns a transaction may anything be forwarded; the response is then restored according to the upstream status, and finally the transaction is closed. Authentication, routing, upstream credentials and the error format are all the caller's job; the filter makes no network requests:

   ```go
   txn, rej := f.Begin(ctx, filter.Request{
       Principal: principal, // from your own authentication, never from the request body
       Settings:  settings,  // key ring, detection policy, restore rules, limits
       Route:     filter.Route{ID: "anthropic", Memo: memo},
       Method: r.Method, URL: r.URL, Header: r.Header,
       ContentLength: r.ContentLength, Body: r.Body,
   })
   if rej != nil {
       // answer with rej.Status / rej.Code; no part of the request may be forwarded
       return
   }
   defer txn.Close()
   // send txn.Body() with txn.Header() upstream under txn.Context(), adding your own credentials
   if !txn.UpstreamStatus(res.StatusCode) {
       // relay filter.ReadUpstreamError(res.StatusCode, res.Header, res.Body)
   }
   out, rej := txn.RestoreBody(res.Header, res.Body) // for SSE use txn.RestoreStream
   ```

   The full contract (fail closed, scopes and identity, the store interface and its contract tests, the security boundaries you inherit) is in [docs/integration.md](docs/integration.md) (in Chinese). `local/` and `gateway/` are two callers you can compare against.

2. **Put the service in front of your gateway**: without changing code, run the local service (or your own deployment of `rmask serve` / `rmask-gateway`) as one hop between the clients and your gateway. Note that `rmask serve` handles only the four endpoints above, accepts only loopback requests by default, and passes client credentials unchanged to the configured upstream.

### Multi-tenant reference deployment: `gateway/`

```bash
make gateway      # builds gateway/build/rmask-gateway
```

At run time Redis must be 7.4 or later with `maxmemory-policy noeviction` and `appendonly yes`, or the gateway refuses to start. The in-memory store is used only when `storage.backend: memory` is set explicitly, and it loses every mapping on restart. The gateway listens on `127.0.0.1:8080` by default and serves plain HTTP only; in production, put TLS termination in front of it and keep it on an isolated network. Configuration and the security model are in [docs/gateway-plan.md](docs/gateway-plan.md).

## Security model

- Everything is processed on your machine, with no analytics and no remote resources (the app build ships a `default-src 'self'` CSP).
- **The app's only network activity is the local proxy**: while the proxy is off (the default), the app listens on no port and makes no network requests; once you turn the proxy on, the app listens on `127.0.0.1:<port>` and forwards masked requests to the configured upstreams (`https://api.anthropic.com`, `https://api.openai.com`).
- The log level is Error, and no text or value is ever logged; the local service's logs and audit records hold only counts and fixed reason codes.
- Masked and restored results are clearly different in the UI (green placeholders versus a red frame and a red copy button). Restored values are hidden by default, and the Go side hands a value to the UI only when you click to show or copy it.
- When a restored result is copied: it is marked with types such as `org.nspasteboard.ConcealedType` (mainstream clipboard managers skip it), and the clipboard is cleared after 60 seconds by default (unless something else was copied in the meantime). It is also cleared when the app quits.
- Placeholders made during the preview exist only in memory; they are written to the vault when you copy.

**Detection boundary (important)**: the rules cannot recognise all sensitive information. Short passwords without a field name, names, addresses, other business data, internal hostnames, company code names and the like are not detected by default; numbers that have no field name and no specific format (for example landline numbers without separators, or card numbers with a wrong check digit) are not detected either. Check the result before you share it, and mask by hand with ⌘M when needed.

**Boundaries of the local service and the local proxy**:

- **Only traffic sent to the proxy is protected.** Requests a client does not send through the proxy, other network requests the agent makes on its own (for example `curl` in a terminal), and content sent to other services are not protected.
- **Unknown fields are always refused**: a request carrying a field or block type outside the protocol allowlist gets 400 and is not forwarded. Fields added by a newer client version are refused until the allowlist is updated. New response event types from the upstream reach the client in masked form and are not restored.
- **Unknown endpoints get 404**; they are neither forwarded nor passed through.
- **Client credentials are only passed through, never stored**: the sent-text memo tells upstream accounts apart by "route + upstream address + keyed HMAC of the credential"; the credential itself never reaches the disk.
- **Local mappings and the app's `vault.bin` are not shared**: placeholders produced by the proxy cannot be restored on the app's Restore page, and the vault's mappings are not used by the proxy.
- **Media that cannot be scanned** is forwarded as is by default (a key inside an image or PDF reaches the upstream); use `--reject-unscanned-media` to refuse it.
- **Sent text is resent as it was sent**: so that the prompt cache hits, a text node already sent within the same scope and the same upstream account is resent as it was the first time; a value that went out in plain text then and was only recognised later keeps going in plain text to **the same** upstream.
- **Short values flowing back**: when a short value restored to the client (under 8 bytes, or not distinctive enough) goes out again as history in the next request and the rules do not recognise it there, it goes to the upstream in plain text.
- These points are the same as for the gateway; see [docs/gateway-plan.md §2.4](docs/gateway-plan.md#24-已知安全边界).
- `rmask serve` keeps its KEK in `kek.key` in the data folder, so anyone who can read that folder can decrypt its mappings; the release build of the app keeps its KEK in the Keychain.
- `--allow-non-loopback` lets anyone who can reach the port use the service and receive restored values; use it only on a trusted network.

## Local storage

The app's vault:

- `~/Library/Application Support/Rmask/vault.bin`: `RMV1` + nonce + AES-256-GCM ciphertext (the AAD binds the version). The folder is 0700 and the file 0600; writes are atomic (temporary file + fsync + rename); if a write fails, the in-memory state is rolled back.
- The key is 32 random bytes kept in the login Keychain: service `dev.rmask.vault`, account `vault-key-v1` for the vault key and account `local-kek-v1` for the local proxy's KEK; neither item stands in for the other. The items can be read by programs running as you without a prompt, so updating or rebuilding the app does not ask for the login password. If the vault file exists but the key is missing or does not match, the file is **not overwritten**: the app offers to retry or to "start a new vault" (the old file is renamed and kept); "start a new vault" deletes only the vault key and leaves the local proxy's KEK alone.
- Old files that cannot be opened: "start a new vault" or "reset rules" renames an unreadable `vault.bin` / `policy.bin` to `*.unreadable-<time>` and keeps it; it is never deleted automatically. In Settings you can see how many such files there are and how big they are, and delete them by hand. Deleting cannot be undone, and the placeholders that belong to them can then never be restored.
- Not persisted: the pasted original text, the agent's reply, the restored result. `settings.json` holds only the clipboard clear delay, the UI language, and the local proxy's switch `proxyEnabled` and port `proxyPort`; it holds no key and no rule.
- **Detection rules** `policy.bin` (in the same folder as `vault.bin`): what to do for each kind of value (mask / suggest only / off), the "always mask" words, the "never mask" values, and custom rules. These word lists can themselves be sensitive, so they are not kept in `settings.json` but encrypted separately: `RMP1` + nonce + AES-256-GCM ciphertext (the AAD binds the version). The key is derived from the vault's 32-byte key with HMAC-SHA256 (domain separation; the vault key is not reused directly), and writes are atomic with mode 0600. The 5 credential kinds (password, API key, token, secret, private key) cannot be turned off; words and rules have length and count limits, and the error messages from a failed check contain no word or rule content. When the file does not exist, the default rules are used (everything masked, heuristic suggestions on). **If the file is corrupt or the key does not match, it fails closed**: masking, preview and copy are all refused, the local proxy does not start either, the status carries a fixed `policyError`, and the file is left as it is. Only when the user chooses "Reset" in Settings is it renamed to `policy.bin.unreadable-<time>` and started again from the defaults (losing the "always mask" words would mean leaking, so it is never rebuilt automatically). "Start a new vault" changes the key, and renames the old `policy.bin` and keeps it too.
- **Retention**: a new vault targets 2000 entries by default; Settings offers 200 / 2000 / 200000 (the upper limit is 200000). Entries are evicted by least recent use, and **the mappings involved in the most recent copy are never evicted**, so a single masking run with more values than the target can still be fully restored (the vault then temporarily exceeds the target). The target is saved in `vault.bin`; an existing vault keeps its target until you choose another one in Settings. Values already in the vault are grouped by length and found with a rolling hash in a single scan of the text, so preview time grows with the text length and the number of distinct lengths, and hardly at all with the number of entries; but every copy rewrites the whole vault file. Measured with 200000 entries: the vault file is about 36 MB, a copy takes about 0.3 seconds, and previewing 7 KB / 100 KB / 1 MB of text takes about 0.06 / 0.14 / 0.9 seconds. The number of evicted entries is reported in the notice after copying.

The data folder of the local service and of the app's local proxy (`~/Library/Application Support/rmask-local` by default for `rmask serve`; `<app data folder>/local/` for the app). The folder is 0700 and the files 0600; none of them holds plaintext:

| File | Contents |
|---|---|
| `lock` | Single-instance lock, held while the service runs; another process opening the same folder is refused |
| `keys.json` | The HMAC root key and data key, wrapped by the KEK (`rmask-local-keys-v1`) |
| `mappings.journal` | Append-only mapping journal: `RMASKJ1\n` + records (length + CRC-32C + the JSON of one change), holding only ciphertext, blind indices, placeholder ids and times. A commit that adds or evicts mappings is fsynced before the request is forwarded; on start the journal is replayed, a torn tail is truncated, and any other damage refuses to start and leaves the file alone; past 32 MiB it is rewritten from the current state |
| `sent.bin` | The sent-text memo: `RMASKS1\n` + nonce + AES-256-GCM ciphertext, saved every 30 seconds (when changed) and on shutdown; ignored if it cannot be read |
| `kek.key` | The 32-byte KEK, only for `rmask serve` and the app's development build; the release build of the app keeps its KEK in the Keychain item `local-kek-v1` |

The local service has a single user; mappings are scoped more narrowly by session signals (for example the `X-Rmask-Session` request header). Each scope holds at most 200000 entries by default and expires 21 days after it was last used. If the key material is missing while mappings exist, or the KEK cannot open the key material, the service refuses to start, makes no new key and changes no file.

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
- **LLM requests** (`llm/`): on top of the engine above, request bodies are decoded by protocol into "logical values" (JSON escapes undone, JSON nested in tool arguments decoded recursively) before detection; within one scope the same value always gets the same placeholder (deterministic ids from a keyed HMAC) so that the prompt cache hits; streaming answers are restored piece by piece by a bounded restorer that buffers at most 47 bytes, and tool arguments are buffered whole before they are restored.

## Architecture

```
core/                      rmask/core (Go 1.24, standard library only)
  detect/   Detector interface + rule detector + entropy heuristic detector (return positions only, never change the text)
  engine/   Analyze (mask + self-check), Restore, Redact (log redaction), placeholder format; two-phase plans and bounded streaming restore
  vault/    AES-256-GCM encrypted single-file vault, KeyProvider interface, retention policy
  policy/   detection rules (per-kind action, always-mask words, never-mask values, custom rules) + encrypted storage
llm/                       rmask/llm (Go 1.24, standard library + rmask/core only): the reusable LLM-protocol masking layer
  protocol/   adapters for the three protocols: field allowlists, logical-value decoding, per-block streaming restore
  filter/     the filter transaction: Begin (decode → scope → mask → commit → verify) → Txn (what to forward, restore, Close); CheckPolicy
  store/      Store / SentStore interfaces, the in-memory implementation and its durability hooks; storetest/ holds the contract tests every store implementation shares
  identity/ authz/ keys/ known/ audit/ httpshell/   identity and scopes, restore authorization, key derivation, known-value matcher, plaintext-free audit, error envelope and SSE writing
local/                     rmask/local (Go 1.24, standard library + core + llm only): the embeddable local service
  service.go handler.go keys.go stats.go   Options/New/Start/Serve/Shutdown/Stats; loopback and Host/Origin checks; credential passthrough
  internal/filestore/  append-only journal store (implements the llm/store interfaces)
  cmd/rmask/           CLI: rmask serve, rmask env
app/                       rmask/app (Wails v2.17)
  app.go            the API the UI calls; preview placeholder cache; automatic clipboard clearing
  proxy.go          the embedded local proxy (rmask/local): start/stop, port, restart when rules change, stable error codes
  menu.go           native menu (rebuilt for the UI language); locale_darwin.go reads the system's preferred language
  keychain_darwin.go  the vault key and the local proxy's KEK live in the macOS Keychain (cgo / Security.framework)
  clipboard_darwin.go NSPasteboard; restored results carry Concealed/Transient markers
  devkey.go         only with -tags rmaskdev: the vault key in Rmask-dev/dev.key, the proxy's KEK in Rmask-dev/local/kek.key
  frontend/         React + TypeScript, no remote resources at runtime, a strict CSP injected at build time; ProxyView.tsx is the local proxy page; i18n.tsx holds the Chinese and English strings
gateway/                   rmask/gateway (Go 1.24; depends on go-redis, yaml.v3): the multi-tenant reference deployment on top of llm
  cmd/rmask-gateway/      entry point: loads configuration, checks the Redis deployment, serves HTTP (listens on 127.0.0.1:8080 by default)
  internal/proxy/         virtual-key authentication → tenant → route → filter.Begin → forward with the tenant's credential → restore → audit
  internal/redisstore/    Redis implementation of the llm/store interfaces (atomic commits in Lua)
  internal/authn/ config/ virtual-key authentication, YAML configuration
```

Dependencies point one way: `core` ← `llm` ← `local` / `gateway`; `app` uses `core`, `llm` and `local`, never `gateway`.

**Design principle: detectors identify, deterministic code masks and restores.** `detect.Detector` only returns `Finding{Start, End, Kind, Confidence, …}`; replacing, de-duplicating, assigning placeholders and restoring all happen deterministically in `engine`. A future Decision Model or local model only has to implement the same interface; it cannot rewrite the original text directly.

### Technology choices

| Choice | Conclusion |
|---|---|
| **Go Core** | Magpie is itself written in Go, so its rules and validation logic can be ported directly; a single static binary suits the local service and the CLI; the standard library ships AES-GCM and crypto/rand. |
| **Wails v2** (instead of Electron) | Uses the system WKWebView, so the package is about 17 MB (universal); the backend is in the same language as Core and is called in-process, with no local HTTP port between the UI and the backend (the local proxy is a separate feature, off by default); supports a native menu, a hidden title bar and a frosted-glass sidebar. |
| **Single-file encrypted storage** (instead of SQLite) | The app's mappings are key-value pairs, and one atomically written encrypted file is enough; no extra dependency and no service, and the whole file (placeholders and field names included) is inside the ciphertext. |
| **Append-only journal** (local service) | Each request appends only a few changes and fsyncs before forwarding; the whole file does not have to be rewritten each time, and no embedded database is needed. |
| **Keychain** (calling Security.framework directly through cgo) | Does not go through the `security` command line (so the key never shows up in process arguments). |

### Reuse of Magpie and what was redesigned

Based on [yetone/magpie](https://github.com/yetone/magpie) `internal/redact` (MIT, see `third_party/MAGPIE_LICENSE`; the ported files say so in their headers).

- **Ported directly**: the table of vendor credential formats (sk-, ghp_, glpat-, AIza, xox, Stripe, AWS, PEM, JWT, Cloudflare and others), the URL userinfo password rule and `hiddenInURL`, false-positive guards such as `notASlug` / `notAVariable`, the secret field-name list with exceptions such as `sort_key` / `public_key`, the CJK "密码：" style rules, and part of the evaluation cases (see `core/engine/corpus_test.go`).
- **Redesigned**:
  - **Field value parsing**: Magpie matches "name + value" with one regular expression whose value character set is fixed, so a value like `"p@ss w0rd;$x"` is cut off and partly leaks. Rmask finds the field name first and then parses the value by its quoting and escaping rules (JSON-escaped strings, YAML, .env, TOML, XML, CLI arguments, HTTP headers, K8s `name/value`, connection strings).
  - **Placeholders**: Magpie designed `{{KIND_hash}}` for a gateway (deterministic through HMAC, kept in memory). Rmask uses `RMASK_<KIND>_<id>`: in the app a random id stored in the encrypted vault, in the LLM layer a deterministic keyed id within the scope, stored encrypted; it contains only letters, digits and underscores, so it is safe in YAML / JSON / .env / shell / URLs / template engines / Markdown; the id always contains a digit, so that two glued placeholders are not misparsed (a problem found by fuzzing).
  - **No global state**: Magpie's redact package has a global mapping table; Rmask Core gets mappings through the `Mappings` / `Source` interfaces and can serve several callers at once.
  - **LLM-protocol capabilities** (streaming restore, tool-argument JSON, per-scope mapping storage, the sent-text memo) are implemented in `llm/` without porting Magpie's code; the sent-text memo follows Magpie's idea (credited in the source comments). Personal-information detection is Rmask's own (`core/detect/pii.go`), and Magpie's PII part was not ported.

The documents in `docs/` are written in Chinese: [docs/architecture.md](docs/architecture.md) (module ownership), [docs/engineering-standards.md](docs/engineering-standards.md) (engineering standards), [docs/integration.md](docs/integration.md) (integration guide), [docs/gateway-plan.md](docs/gateway-plan.md) (gateway design).

## Verified

These results come from runs on a local machine; there is no CI.

- `core`: the detection corpus (.env / YAML / JSON / escaped JSON / Python / JS / Go / curl / HTTP headers / logs / Chinese / PEM / XML / TOML / connection strings / vendor tokens / Chinese and English personal information, plus a set of samples that must not be masked, including timestamps, snowflake IDs, order numbers, IPs, `git@host:repo` and `pkg@version`: git SHAs, sha256, UUIDs, version numbers, `max_tokens`, placeholder examples and so on), with every case checked for a byte-for-byte identical round trip; repeated values, known values across texts, ignore / manual, suggestions, existing placeholders, placeholder uniqueness, detector failure, out-of-range results, mapping inconsistency triggering the safety check, overlap merging, restore tolerance and problem reports, vault encryption / reopening / wrong key / retention policy / delete / clear / rollback on write failure. `FuzzRoundTrip` ran about 500,000 executions with no failure.
- The packaged app (real Keychain, before the local proxy existed): mask and copy → quit completely → relaunch → paste a reply in which a field name was changed and a line added → all 7 placeholders were restored, byte for byte as expected; none of the original values, placeholders or field names can be found in `vault.bin`; after restoring, the clipboard carries the Concealed marker and was cleared after 60 seconds; the running process had no network socket at all. This check predates the local proxy; since the proxy was added, "no network socket while the proxy is off" **has not been measured again with the packaged app**.
- `gateway` (Phase 0, local machine, Redis 8.0.1): `make test-gateway` (`go test -race`) passed. The tests cover:
  - round trips through a mock upstream for all three protocols (streaming and non-streaming);
  - logical-value identity and double escaping;
  - per-block tool authorization, including the final copies in `response.failed` / `response.incomplete`;
  - Responses continuation ownership;
  - six gateway instances sharing one Redis scope and converging on one mapping;
  - one request reusing 640 earlier values;
  - a lease keeping an open stream's mappings from eviction;
  - lost-acknowledgement injection and a Redis process restart;
  - no plaintext in audit records or in the store.

  Measurements for a scope of 200,000 mappings: [docs/gateway-plan.md §8.3](docs/gateway-plan.md#83-本机实测20-万条作用域真实-redis-8).

- **2026-12-17, after `llm/` was split out and `local/` and the app's local proxy were added** (local macOS machine):
  - `cd core && go test -race ./...`, `cd llm && go test -race ./...` and `cd local && go test -race ./...` passed; `make test-gateway` (Redis 8.0.1) passed, with the gateway's test count going from 178 before the split to 182, all earlier tests kept and 4 added; `make test` (core + app + app with the `rmaskdev` tag) passed, and both app builds also passed under `go test -race`; `cd app/frontend && npx tsc --noEmit` passed; `go vet` reports nothing for llm, local, gateway and app.
  - `make fuzz-stream` for 60 seconds (about 12.95 million executions) with no failure; the 200,000-mapping load test rerun: first request on a cold cache about 1.2 seconds, warm cache p50 2.07 ms.
  - A manual smoke test of the `rmask` binary built by `make local` against a local mock upstream: the upstream saw only placeholders, the client got the restored text (streaming and non-streaming); a forged `Host` got 403; `/v1/models` got 404; grepping the data folder found neither the seeded secrets nor the client credential; after a restart, placeholders from the previous run were still restored.
  - `make app` built a universal `Rmask.app` (that release build was not launched); the development build was checked through `make dev` + a browser at `localhost:34115` on the local proxy page (Chinese UI): turning the switch on started listening on `127.0.0.1:8787`, the counters updated with requests, a port in use showed an error, and the error cleared after changing the port.
- **Not verified yet**: launching the release build of the app; the real Keychain item `local-kek-v1`; clicks in the native window; the English UI; real Anthropic / OpenAI traffic; real Claude Code / Codex / SDK runs through the local service or the gateway (`TestSDKReplay` was skipped because no Python SDK is installed locally); the per-model support matrix for extended thinking; Redis failover injection; a load test at the 8192-reuse limit; measuring again with the packaged app that there is "no network socket while the proxy is off".

## Development

`make dev` runs with `-tags rmaskdev`: it uses a separate `Rmask-dev` data folder and never touches the Keychain or the real vault (otherwise every rebuild would trigger a Keychain authorisation prompt because the code signature changes). The vault key is kept in `Rmask-dev/dev.key` and the local proxy's KEK in `Rmask-dev/local/kek.key`, and both survive a restart; these files sit in the same folder as the data, so development data is not protected by encryption in any meaningful way and is for development only. After upgrading from an older version (random in-process key), the first launch needs one new vault again. Open `http://localhost:34115` in a browser to debug the same backend.

Common commands (see the `Makefile`):

- `make test`: Go tests for core and app, including the app tests with the `rmaskdev` tag (no frontend type check).
- `cd app/frontend && npx tsc --noEmit`: frontend type check (run `npm install` in `app/frontend` first; `make app` also runs it).
- `make fuzz`: the mask/restore round-trip fuzz test for 60 seconds.
- `make dev`: see above.
- `make app`: runs `make test`, then builds the universal `Rmask.app`.
- `make test-llm`: tests for `llm/` (`go test -race`, no Redis needed).
- `make test-local`: tests for `local/` (`go test -race`, temporary folders and an httptest mock upstream only, no network).
- `make local`: builds `local/build/rmask`. For development and manual checks, pass `--data-dir <temporary folder>`; do not use the default data folder, and do not point it at the app's `Rmask/` or `Rmask-dev/`.
- `make test-gateway`: gateway tests (`go test -race`); the Redis tests need a local `redis-server` 7.4 or later. `make test` does not include the gateway, `llm/` or `local/`.
- `make fuzz-stream`: the bounded streaming-restore fuzz test for 60 seconds.
- `make gateway`: builds `gateway/build/rmask-gateway`.
- 200,000-mapping load test: `cd gateway && RMASK_BENCH_200K=1 go test ./internal/proxy -run TestBench200kScope -v -timeout 30m`.

## Known limitations

- The app is ad-hoc signed, and the Keychain identifies an app by its code signature. A key item written by an older version trusts only the build that wrote it, so the first launch after upgrading still asks for the login password once; after that Rmask rewrites the item with the same key (delete, then write, without a prompt) and does not ask again. Proper distribution needs Developer ID signing and notarization.
- While the app runs, the vault is decrypted and held in memory (for value → placeholder reuse and restoring). The local service keeps the mappings' ciphertext in memory, its keys stay in memory while it runs, and values are decrypted as requests need them.
- When an agent moves a value into another format (for example YAML → JSON), values that contain quotes, backslashes or spaces may need their escaping adjusted by hand; the UI flags such entries.
- Cases such as `kind-changed` are not repaired automatically; the user has to change the placeholder back.
- The app supports macOS only; Windows is not supported yet.
- The local service and the local proxy:
  - Real Claude Code, Codex and Anthropic / OpenAI SDK runs through the proxy **have not been verified**; whether every request Claude Code makes when signed in with a subscription stays within the four endpoints above, and whether all of its fields are on the allowlist, has not been confirmed either.
  - Request fields added by newer client versions are refused (400) until the allowlist in `llm/protocol` is updated.
  - The per-model support matrix for extended thinking with tool round trips has not been done.
  - `?beta=true` is accepted only by the local service; `rmask-gateway` answers 400 to any query.
  - `rmask serve` has no flag for custom detection rules; the app proxy's upstreams cannot be changed in the UI.
  - Proxy placeholders cannot be restored on the app's Restore page (the mappings are not shared).
- The library `rmask/llm`: the module paths are `rmask/llm` / `rmask/core`, which `go get` cannot fetch; for now, clone the repository and use `replace` in your own `go.mod` to point at the local folders. There is no release yet, and the API may change.

## Roadmap

- **Outbound LLM calls are the main line of defense**: an MCP server can only mask at tool entry points, so it cannot stop plaintext the agent obtains by reading files, running terminal commands or from context it already holds; intercepting when the LLM request leaves works no matter where the content came in. Rmask covers only this LLM path; other network requests the agent makes on its own still need other controls.
- **No gateway plugins**: Rmask does not build plugins for Envoy, Higress, Kong or other gateways. Integrators choose for themselves: import `rmask/llm`, or put the local service or a service they deploy in front of their gateway (see [docs/integration.md](docs/integration.md)).
- **Windows**: the app does not support Windows yet; that comes later.
- **Ideas for the reference deployment `gateway/`** (not scheduled): keys held in a KMS or Vault Transit, optional PG storage, OIDC and an admin API; more protocols (Gemini / Bedrock / Vertex). See chapter 7 of [docs/gateway-plan.md](docs/gateway-plan.md).
- **Model integration**: implement `detect.Detector`; a model only returns positions and confidence, and replacing and restoring are still done by the engine. If a detector reports an error, the whole run fails; it never degrades to "unmasked output". A model should run locally by default; if a remote or user-hosted model service is connected, that service has to be made an explicit trust boundary, and the original text should not be sent to a remote by default.
- **MCP server**: not the main path. If one is built later, it can use `rmask/core` directly (`engine` + `vault`, with `vault.StaticKey` or a custom `KeyProvider`), and it still has to meet these requirements: the vault is not exposed to the agent through any tool, and restoring happens in a trusted execution layer that does not return plaintext to the agent. Not implemented.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). The project rules and acceptance requirements are in [AGENTS.md](AGENTS.md) and [docs/engineering-standards.md](docs/engineering-standards.md).

## Security

Please report vulnerabilities privately through GitHub's private vulnerability reporting, and do not paste real secrets into public issues. See [SECURITY.md](SECURITY.md).

## License

Rmask is released under the [MIT License](LICENSE).

## Acknowledgements

Part of the detection rules is ported from [yetone/magpie](https://github.com/yetone/magpie) `internal/redact` (MIT; see [third_party/MAGPIE_LICENSE](third_party/MAGPIE_LICENSE); the ported files say so in their headers). What was ported and what was redesigned is described under [Reuse of Magpie and what was redesigned](#reuse-of-magpie-and-what-was-redesigned) in the Architecture section.
