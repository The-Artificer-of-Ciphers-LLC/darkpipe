# ADR-0006: Deepen profiles app-password store and profile server seams

- Status: Accepted
- Date: 2026-12-04

## Context
In `home-device/profiles`, file-backed app password storage was duplicated across separate `dovecot.go` and `maddy.go` implementations with differing locking and non-atomic writes, while `cmd/profile-server/` mixed HTTP handlers, WebUI, onboarding/authpolicy construction on every request, device revocation, and server lifecycle in `main`/command code. `profiles/internal/logutil` also held redundant logging helpers.

## Decision
Introduce explicit seams in `pkg/apppassword` and extract `pkg/profileserver`:
- **App Password Store (`home-device/profiles/pkg/apppassword`)**: expose `Store` + `Open(Config)` as the single construction seam. Collapse `dovecot` and `maddy` into a shared, mutex-locked, atomic `fileStore` (`filestore.go`) parameterized by passwd filename and hash prefix (`{BLF-CRYPT}` vs. `{BCRYPT}`), alongside `StalwartStore` (`stalwart.go`).
- **Profile Server (`home-device/profiles/pkg/profileserver`)**: extract the deep HTTP server module from `cmd/profile-server/`, constructing `onboarding` and `authpolicy` modules once at server initialization, enforcing ownership-scoped device revocation, and unifying graceful server shutdown.
- Delete `home-device/profiles/internal/logutil`.

## Consequences
- Higher locality: file-store atomicity, locking, and passwd-file sync live in one `fileStore` implementation; server wiring and shutdown live in `pkg/profileserver`.
- Higher leverage: callers open any backend via `apppassword.Open(Config)` and run the profile server via `pkg/profileserver` without duplicating request-time module wiring.
- Safer multi-user behavior: ownership-scoped revocation prevents cross-user credential revocation, and atomic writes prevent partial passwd-file reads.

## Rejected alternatives
1. Keep separate `dovecot` and `maddy` store files.
   - Rejected: duplicated file persistence logic that diverged on locking and atomic writes.
2. Construct `onboarding` and `authpolicy` per HTTP handler call in `cmd/profile-server/`.
   - Rejected: shallow wiring in `cmd/` that obscures dependencies and hinders interface-level server testing.
3. Keep `profiles/internal/logutil`.
   - Rejected: redundant internal helper package outside the deepened seams.
