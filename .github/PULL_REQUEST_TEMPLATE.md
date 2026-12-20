## Summary

<!-- Briefly describe what changed and why. -->

## Checks

- [ ] No real secrets, credentials, vault files, or personal data in code, docs, screenshots, or tests (synthetic values only).
- [ ] Fail-closed guarantees preserved (no fallback that outputs or forwards unmasked content).
- [ ] Module dependency boundaries preserved (`core` stdlib-only; `llm` stdlib + `core`; `local` stdlib + `core` + `llm`; `app` does not import `gateway`).
- [ ] If UI strings or error codes changed, both Chinese and English (`app/frontend/src/i18n.tsx`) are updated.
- [ ] Regression test added for bug fixes.

## Verification

List the exact commands you ran and what they reported, and call out anything **not** verified:

- `core`:
- `llm`:
- `local`:
- `gateway`:
- `app` / `app/frontend`:
- Not verified:
