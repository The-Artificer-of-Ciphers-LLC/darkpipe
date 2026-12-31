# ADR-0009: Extract monitoring runtime and deepen profile provisioning

- Status: Accepted
- Date: 2026-12-30

## Context
`monitoring/*` exposed six separate packages with mutable package globals (`monitoring/queue.defaultExecutor`, `SetPostqueueExecutor`), hidden `os.Getenv` reads across `health`, `queue`, `delivery`, and `alert`, duplicated SMTP/IMAP TCP probes, and split `cert.CertWatcher`/`cert.LifecycleManager` setup. Both `monitoring/status/cli.go` and `home-device/profiles/cmd/profile-server/` had to wire these packages independently. In `home-device/profiles`, `onboarding.Module` exposed 7 operations (including unused `GeneratePlatformSetup` and a broken `/setup?token=` path), `authpolicy` was a shallow 55-line package, and IMAP/SMTP/DAV settings and `text/template` parsing were duplicated across `onboarding`, `autoconfig`, `autodiscover`, `mobileconfig`, and `profileserver`.

## Decision
Extract `monitoring/runtime` and deepen profile provisioning in `home-device/profiles`:
- **Monitoring Runtime (`monitoring/runtime`)**: introduce `Runtime`, `Config`, and `LoadConfigFromEnv()` owning unified SMTP/IMAP TCP probes, typed `tunnel` health checks, instance-scoped `monitoring/queue.Collector`, explicit-config `delivery` history and `alert` CLI paths, a single shared `cert.CertWatcher` + `cert.LifecycleManager`, and `healtheval`-backed HTTP handlers (`/health/live`, `/health/ready`, `/status`, JSON status).
- Update `monitoring/status/cli.go` and `home-device/profiles/pkg/profileserver` to mount `monitoring/runtime` directly.
- **Client Provisioning (`home-device/profiles/pkg/onboarding`, `profileserver`)**: shrink `onboarding.Module` from 7 to 4 external operations by internalizing `IssueSetupIntent`/`ConsumeSetupIntent` and deleting `GeneratePlatformSetup`; unify QR issuance through the intent path; consolidate IMAP (`993/SSL`), SMTP (`587/STARTTLS`), DAV URL formatting, and pre-parsed `text/template`s into one shared provisioning implementation; fold `authpolicy` into `profileserver` and remove duplicate `verifyBasicAuth` checks from handlers already behind `basicAuthMiddleware`.

## Consequences
- Higher locality: environment parsing, probe logic, cert rotation, and provisioning defaults each live in one place without mutable package globals.
- Higher leverage: `monitoring/status` CLI and `profileserver` share identical runtime health and cert behavior, and parallel package tests run without `os.Setenv`.
- Smaller seams: `onboarding.Module` exposes only the 4 operations callers need, and `profileserver` owns authentication policy without a shallow `authpolicy` detour.

## Rejected alternatives
1. Keep wiring the six `monitoring/*` packages separately in `status/cli.go` and `cmd/profile-server/`.
   - Rejected: caused drift (missing tunnel probe and inconsistent cert rotation in CLI) and duplicated lifecycle code.
2. Keep `authpolicy` as a separate 55-line package and 7-operation `onboarding.Module`.
   - Rejected: shallow seams that leaked internal setup-intent tokens and duplicated auth/template logic.
3. Read configuration via `os.Getenv` inside individual `monitoring/*` packages.
   - Rejected: hidden global state that broke parallel tests and obscured required `Config` fields.
