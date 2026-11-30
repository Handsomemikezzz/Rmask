# Security Policy

## Reporting a vulnerability

Please report security problems privately through GitHub: open the repository's **Security** tab and choose **Report a vulnerability**. This creates a private advisory that only the maintainers can see.

Do not open a public issue for a vulnerability, and do not paste real secrets (keys, tokens, passwords, personal data, or the contents of a real `vault.bin`) in any issue, pull request or discussion. A minimal example made of fake values is enough.

## What is in scope

- **Masking misses**: a value that Rmask documents as detected (see [README.md](README.md)) but leaks through to the masked output. Values the README says are not detected are known limits, not vulnerabilities, but a report is still welcome as a feature request.
- **Restore errors**: a restore that returns a wrong value, restores into the wrong place, or silently changes text outside placeholders.
- **Vault or key exposure**: any way the vault, the detection rules file, the key, pasted text or restored values can be read, written or left behind outside the documented places (for example in logs, error messages, `settings.json`, the clipboard after the documented delay, or process arguments).
- **Network requests**: any network request or remote resource load made by the app. Rmask is designed to make none.

## What to include

The version or commit, the macOS version, what you did, what you expected, and what happened, using fake values wherever possible.

## Supported versions

Rmask has no tagged releases yet; fixes are made on the `main` branch.
