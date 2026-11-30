# Contributing to Rmask

Thanks for your interest. Rmask handles secrets, so the bar for changes is mostly about not weakening its guarantees.

## Before you start

- Product behaviour is described in [README.md](README.md) (the Chinese original is [README.zh-CN.md](README.zh-CN.md)). Do not change documented behaviour, the placeholder format or the vault file format without discussing it first in an issue.
- [AGENTS.md](AGENTS.md) is the entry point for the repository rules, [docs/architecture.md](docs/architecture.md) says which module owns what, and [docs/engineering-standards.md](docs/engineering-standards.md) holds the invariants and the acceptance requirements. These documents are in Chinese.

## Development setup

- macOS, Go (see `core/go.mod` and `app/go.mod`), Node.js with npm, and the Wails v2 CLI. Details are in the [Install](README.md#install-build-from-source) section of the README.
- `core/` uses only the Go standard library and must not depend on `app/`, the UI or macOS.

## Commands

```bash
make test                                # Go tests for core and app (including the rmaskdev-tagged app tests)
cd app/frontend && npx tsc --noEmit      # frontend type check (run npm install there first)
make fuzz                                # mask/restore round-trip fuzzing, 60 seconds
make dev                                 # run the app for UI work: separate Rmask-dev folder, no Keychain
```

## Pull requests

- Keep a change focused, and fix root causes rather than symptoms.
- Follow the acceptance table in [docs/engineering-standards.md](docs/engineering-standards.md) ("验收与证据"): which checks a change needs depends on what it touches (for example `make test` for `app` code, `tsc` for the frontend, `make fuzz` for masking and restoring, and compatibility tests for the vault format, keys and placeholders). A bug fix needs a regression test that fails before the fix and passes after it.
- In the description, say which commands you actually ran and what they printed, and say separately what you did not run or only checked by hand.
- If you change a Go method bound to the UI or an error message, update `app/frontend/src/api.ts` and the Chinese error table in `app/frontend/src/i18n.tsx`; UI strings must exist in both languages.

## Security rules for every change

- Never persist pasted text, restored results, secrets or keys anywhere except the encrypted vault: not in logs, error messages, `settings.json`, network requests, or test snapshots beyond fixtures made of fake values.
- Masking fails closed: if anything goes wrong there is no output and nothing is copied. Do not add a fallback that outputs unmasked text.
- The app must not make network requests or load remote resources.
- Tests must use `t.TempDir()` with `vault.StaticKey`. Never read, modify or delete the real `~/Library/Application Support/Rmask/` folder or the Keychain item `dev.rmask.vault`. For running the app locally use `make dev`, which has its own `Rmask-dev` folder.
- Use fake secrets in tests, examples and issues. Do not paste real keys anywhere.

To report a vulnerability, see [SECURITY.md](SECURITY.md) instead of opening a public issue.

## License

By contributing you agree that your contribution is licensed under the [MIT License](LICENSE).
