# Contributing to Rmask

Thanks for your interest. Rmask handles secrets, so the bar for changes is mostly about not weakening its guarantees.

## Before you start

- Product behaviour is described in [README.md](README.md) (the Chinese original is [README.zh-CN.md](README.zh-CN.md)). Do not change documented behaviour, the placeholder format, the vault file format or the local service's data files without discussing it first in an issue.
- [AGENTS.md](AGENTS.md) is the entry point for the repository rules, [docs/architecture.md](docs/architecture.md) says which module owns what, [docs/engineering-standards.md](docs/engineering-standards.md) holds the invariants and the acceptance requirements, and [docs/integration.md](docs/integration.md) describes the library contract for integrators. These documents are in Chinese.

## Development setup

- macOS, Go (see each module's `go.mod`), Node.js with npm, and the Wails v2 CLI. Details are in the [Install](README.md#install-build-from-source) section of the README. Working only on `core/`, `llm/`, `local/` or `gateway/` needs nothing but Go (and a local `redis-server` 7.4 or later for the gateway's Redis tests).
- The modules and what each may depend on:
  - `core/` uses only the Go standard library and must not depend on any other module, the UI or macOS.
  - `llm/` uses only the standard library and `rmask/core`.
  - `local/` uses only the standard library, `rmask/core` and `rmask/llm`.
  - `gateway/` builds on `rmask/llm` and may use external modules (currently go-redis and yaml.v3).
  - `app/` uses `rmask/core`, `rmask/llm` and `rmask/local`, and must not depend on `gateway/`.

## Commands

```bash
make test                                # Go tests for core and app (including the rmaskdev-tagged app tests)
cd app/frontend && npx tsc --noEmit      # frontend type check (run npm install there first)
make fuzz                                # mask/restore round-trip fuzzing, 60 seconds
make test-llm                            # llm/ tests with the race detector (no Redis needed)
make test-local                          # local/ tests with the race detector (temporary folders, httptest upstreams, no network)
make test-gateway                        # gateway tests with the race detector (Redis tests need redis-server >= 7.4)
make fuzz-stream                         # bounded streaming-restore fuzzing, 60 seconds
make dev                                 # run the app for UI work: separate Rmask-dev folder, no Keychain
make local                               # build local/build/rmask
```

`make test` does not include `llm/`, `local/` or `gateway/`; run their targets when you touch them.

## Pull requests

- Keep a change focused, and fix root causes rather than symptoms.
- Follow the acceptance table in [docs/engineering-standards.md](docs/engineering-standards.md) ("验收与证据"): which checks a change needs depends on what it touches (for example `make test` for `app` code, `tsc` for the frontend, `make fuzz` for masking and restoring, `make test-llm` and `make test-gateway` for the protocol layer, `make test-local` for the local service, and compatibility tests for the vault format, keys and placeholders). A bug fix needs a regression test that fails before the fix and passes after it.
- In the description, say which commands you actually ran and what they printed, and say separately what you did not run or only checked by hand.
- If you change a Go method bound to the UI or an error message, update `app/frontend/src/api.ts` and the Chinese error table in `app/frontend/src/i18n.tsx`; UI strings must exist in both languages. The local proxy's error codes in `app/proxy.go` need a text in both languages too.

## Security rules for every change

- Never persist pasted text, restored results, secrets, keys or client API credentials anywhere except the encrypted stores: not in logs, audit records, error messages, `settings.json`, network requests, or test snapshots beyond fixtures made of fake values.
- Masking fails closed: if anything goes wrong there is no output, nothing is copied, and nothing is forwarded upstream. Do not add a fallback that outputs or forwards unmasked text.
- The app makes no network requests and loads no remote resources, except through the local proxy after the user turns it on: a listener on `127.0.0.1` and masked requests to the configured upstreams. The proxy stays off by default. Do not add telemetry or other remote calls.
- Tests use only synthetic secrets and temporary data: `t.TempDir()` with `vault.StaticKey` for the app and core, temporary data folders (with the KEK in a file inside them, or a static test KEK) for the local service and the app's proxy, and `httptest` mock upstreams instead of real providers. Never read, modify or delete the real `~/Library/Application Support/Rmask/` or `~/Library/Application Support/rmask-local/` folders, or the Keychain items under the service `dev.rmask.vault` (`vault-key-v1`, `local-kek-v1`). For running the app locally use `make dev`, which has its own `Rmask-dev` folder; for running `rmask serve` by hand, pass `--data-dir` with a temporary folder.
- Use fake secrets in tests, examples and issues. Do not paste real keys or API credentials anywhere.

To report a vulnerability, see [SECURITY.md](SECURITY.md) instead of opening a public issue.

## License

By contributing you agree that your contribution is licensed under the [MIT License](LICENSE).
