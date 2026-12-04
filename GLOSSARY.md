# DarkPipe Domain Glossary

DarkPipe is a self-hosted email infrastructure system spanning cloud relay transport, home-device profile provisioning, DNS automation, health monitoring, and deployment setup. This glossary defines DarkPipe's canonical domain terms using the codebase design vocabulary (`module`, `interface`, `implementation`, `depth`, `deep`, `shallow`, `seam`, `adapter`, `leverage`, `locality`).

## Design Vocabulary

- **Module**: Anything with an interface and an implementation (package, type, or slice). _Avoid_: component, service, unit.
- **Interface**: Everything a caller must know to use a module correctly: types, invariants, ordering constraints, error modes, and required configuration. _Avoid_: API, signature.
- **Implementation**: The body of code inside a module.
- **Depth**: Leverage at the interface—how much behavior a caller or test exercises per unit of interface learned. **Deep** modules hide substantial behavior behind a small interface; **shallow** modules expose an interface nearly as complex as their implementation.
- **Seam**: The location where a module's interface lives, allowing behavior to vary without editing callers. _Avoid_: boundary.
- **Adapter**: A concrete implementation that satisfies an interface at a seam.
- **Leverage**: Caller benefit from depth—one implementation paying back across many call sites and tests.
- **Locality**: Maintainer benefit from depth—policy, bugs, and verification concentrated in one place.

## Cloud Relay

**Delivery Pipeline** (`cloud-relay/relay/forward`):
A deep module (`Pipeline`) that owns SMTP client framing, bounded per-attempt timeouts, encrypted queue fallback, and background drain lifecycle behind a `Forward` and `Close` interface.
_Avoid_: forwarder wrapper, queued forwarder.

**Dialer** (`cloud-relay/relay/forward`):
A single-attempt `net.Conn` seam (`DialContext(ctx)`) that isolates transport setup (`WireGuardDialer` TCP vs. `MTLSDialer` via `Connect`) from SMTP framing in the Delivery Pipeline.
_Avoid_: persistent connection manager, transport forwarder.

**Overflow Store** (`cloud-relay/relay/queue`):
An `ObjectStore` adapter (`OverflowStorage`) that spills age-encrypted message payloads out of RAM to S3-compatible storage when `maxRAMBytes` is exceeded.
_Avoid_: backup bucket, spill cache.

## Monitoring & Alerting

**Evaluation** (`monitoring/status/healtheval`):
The structured output of `healtheval.Module.Evaluate` carrying overall health status, human-readable reasons, and triggered rules, consumed uniformly by the CLI, dashboard, and `monitoring/alert`.
_Avoid_: status string, health report.

**Alert Channel** (`monitoring/alert`):
An external notification adapter (`EmailChannel` via `net/smtp`, `WebhookChannel` via `net/http.Client`, `CLIFileChannel`) sitting behind `monitoring/alert`'s `AlertChannel` delivery seam.
_Avoid_: alert subprocess, notification script.

## Home Device & Profiles

**App Password Store** (`home-device/profiles/pkg/apppassword`):
A persistence seam (`Store` + `Open(Config)`) managing per-device credentials across file-backed (`dovecot`, `maddy`) and Stalwart HTTP (`StalwartStore`) adapters.
_Avoid_: password backend, credential manager.

**Profile Server** (`home-device/profiles/pkg/profileserver`):
A deep onboarding, WebUI, and monitoring HTTP server module extracted from `cmd/profile-server/`, owning single-construction `onboarding` and `authpolicy` dependencies, ownership-scoped device revocation, and unified shutdown.
_Avoid_: profile runtime, handler bundle.

## DNS & Setup

**Zone-Scoped Adapter** (`dns/provider`):
A DNS provider adapter (`ZoneClient`) resolved for a specific `Domain` and `ZoneID` with declared `Capabilities` (`CanCreate`, `CanUpdate`, `CanList`, `CanDelete`, `Types`).
_Avoid_: global DNS client, raw provider SDK.

**Migration Flow / Source / Destination** (`deploy/setup/pkg/wizard/flow`, `migrationsource`, `migrationdest`, `imapsync`):
The `ADR-0001` orchestration and adapter modules that separate provider-sealed source authentication, destination config/TLS policy, IMAP sync, and phased migration execution.
_Avoid_: wizard-inline migration, provider type-switch.

**Setup Config & Apply Engine** (`deploy/setup/pkg/config`, `deploy/setup/pkg/setupwizard`):
The `.darkpipe.yml` schema, validation, and migration module (`Config.Validate`, `Config.Migrate`) paired with the headless `setupwizard.Apply` engine that writes deployment artifacts.
_Avoid_: interactive wizard state, raw YAML writer.
