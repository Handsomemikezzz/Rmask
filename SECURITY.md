# Security Policy

## Reporting a vulnerability

Please report security problems privately through GitHub: open the repository's **Security** tab and choose **Report a vulnerability**. This creates a private advisory that only the maintainers can see.

Do not open a public issue for a vulnerability, and do not paste real secrets (keys, tokens, passwords, personal data, API credentials, or the contents of a real `vault.bin`, `keys.json`, `kek.key` or `mappings.journal`) in any issue, pull request or discussion. A minimal example made of fake values is enough.

## What is in scope

The whole repository: the engine (`core/`), the LLM-protocol masking library (`llm/`), the local service and the `rmask` CLI (`local/`), the macOS app including its built-in local proxy (`app/`), and the multi-tenant reference deployment (`gateway/`).

- **Masking misses**: a value that Rmask documents as detected (see [README.md](README.md)) but leaks through to the masked output, or to an upstream through the local service, the app's local proxy or the gateway. Values the README says are not detected are known limits, not vulnerabilities, but a report is still welcome as a feature request.
- **Fail-closed bypasses**: any way a request that should be refused (unknown field, unscannable media under a reject setting, oversized body, unavailable store or key, failed self-check) still reaches the upstream, or reaches it before its mappings are committed.
- **Restore errors**: a restore that returns a wrong value, restores into the wrong place, restores where the restore rules say it must not (for example a denied tool's arguments), or silently changes text outside placeholders.
- **Isolation and access**: placeholders from one tenant, principal or scope restored for another; a Responses continuation accepted across principals or routes; the local service answering a request it should refuse (a non-loopback `Host`, a request with `Origin`, an unknown endpoint).
- **Vault, key or credential exposure**: any way the vault, the detection rules file, the local service's key material, journal or memo, a key, a client's API credential, pasted text or restored values can be read, written or left behind outside the documented places (for example in logs, audit records, error messages, `settings.json`, the clipboard after the documented delay, or process arguments).
- **Network activity of the app**: any network request or remote resource load made by the app while the local proxy is off, any listener on a non-loopback address, or any request the proxy sends to a destination other than the configured upstreams. With the proxy off, the app is designed to make none.

The boundaries listed under "Security model" in the README (for example: only traffic sent to the proxy is protected, unscannable media is forwarded by default, sent text is resent as it was sent) are documented trade-offs, not vulnerabilities.

## What to include

The version or commit, the macOS version, which part you used (app, app proxy, `rmask serve`, library, gateway), what you did, what you expected, and what happened, using fake values wherever possible.

## Supported versions

Rmask has no tagged releases yet; fixes are made on the `main` branch.
