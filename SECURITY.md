# Security Policy

## Supported Versions

| Version | Supported |
| ------- | --------- |
| `1.1.x` | Yes       |
| `< 1.1` | No        |

## Reporting a Vulnerability

**Please do NOT report security vulnerabilities through public GitHub issues or discussions.**

Report vulnerabilities privately using [GitHub Private Vulnerability Reporting](https://github.com/The-Artificer-of-Ciphers-LLC/darkpipe/security/advisories/new).

When submitting a report, please include:

- A clear description of the vulnerability and its potential impact
- Affected component(s) (`cloud-relay`, `home-device`, `dns-setup`, `darkpipe-setup`, etc.)
- Steps to reproduce or a minimal proof of concept
- Any suggested mitigations if known

### Response Expectations

- We aim to acknowledge vulnerability reports within **72 hours**.
- Confirmed vulnerabilities are patched via DarkPipe's automated point-release process (`vX.Y.(Z+1)`), documented in [docs/release-process.md](docs/release-process.md).

## Architecture & Threat Model

For DarkPipe's full security model, container hardening standards, and PII redaction guarantees, see [docs/security.md](docs/security.md).
