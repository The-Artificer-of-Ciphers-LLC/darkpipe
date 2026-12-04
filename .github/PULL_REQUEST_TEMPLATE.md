## Summary

<!-- Clear, concise description of the changes in this PR. -->

## Motivation & Context

<!-- Why is this change needed? What problem does it solve? -->

## Related Issues

<!-- Link related issues or discussions, e.g., Fixes #123 -->

## Testing Performed

<!-- Describe how you tested these changes (unit tests, docker compose, dry-run scripts, etc.). -->

## Contributor Checklist

- [ ] `go vet ./...` and `go test ./...` pass across `.`, `deploy/setup`, and `home-device/profiles` (if Go code changed)
- [ ] Every new or modified `.go` file includes the AGPLv3 SPDX header (`// SPDX-License-Identifier: AGPL-3.0-or-later`)
- [ ] Log redaction check passes: `bash scripts/verify-log-redaction.sh`
- [ ] Container security check passes (if Dockerfiles or compose files changed): `bash scripts/verify-container-security.sh`
- [ ] `.env.example` files updated (if new environment variables were added)
- [ ] Documentation and `THIRD-PARTY-LICENSES.md` updated (if behavior or Go dependencies changed)
