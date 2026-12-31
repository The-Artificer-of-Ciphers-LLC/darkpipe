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

**Queue Lifecycle** (`cloud-relay/relay/queue`):
A deep `MessageQueue` module constructed via `Open(ctx, QueueConfig)` that restores persisted snapshot and `ObjectStore` state, injects a deterministic `Clock`, and coordinates non-destructive delivery through internal `lease`/`ack`/`nack` transitions without dropping `EnqueuedAt`, FIFO order, or `OverflowKey`.
_Avoid_: queue manager, dequeue-requeue loop.

**Relay Daemon** (`cloud-relay/relay/daemon`):
A deep runtime module (`Daemon`) extracted from `cmd/relay/`, owning `Open(ctx, cfg)` dependency assembly, `sync.WaitGroup`-tracked background watchers (`ephemeral`, `TLSMonitor`), `context.Context` shutdown propagation into `smtp.Server`, and `Close()`.
_Avoid_: relay runner, command runtime.

## Transport

**PQC mTLS Policy** (`transport/mtls`):
The canonical ADR-0007 TLS 1.3 post-quantum mutual TLS module (`CurvePreferences`, `NewBaseTLSConfig`, `NewClientTLSConfig`, `NewServerTLSConfig`, `ConnectionInfo`) shared across client, server, and typed transport health checks (`transport/health`).
_Avoid_: TLS helper, crypto wrapper.

## Monitoring & Alerting

**Evaluation** (`monitoring/status/healtheval`):
The structured output of `healtheval.Module.Evaluate` carrying overall health status, human-readable reasons, and triggered rules, consumed uniformly by the CLI, dashboard, and `monitoring/alert`.
_Avoid_: status string, health report.

**Alert Channel** (`monitoring/alert`):
An external notification adapter (`EmailChannel` via `net/smtp`, `WebhookChannel` via `net/http.Client`, `CLIFileChannel`) sitting behind `monitoring/alert`'s `AlertChannel` delivery seam.
_Avoid_: alert subprocess, notification script.

**Monitoring Runtime** (`monitoring/runtime`):
A deep runtime module (`Runtime`, `Config`, `LoadConfigFromEnv`) that consolidates health probes, instance-scoped `monitoring/queue.Collector`, delivery tracking, shared `cert.CertWatcher`/`cert.LifecycleManager`, `AlertChannel` dispatch, and `healtheval` HTTP handlers behind a single lifecycle interface.
_Avoid_: monitoring bundle, status runner.

## Home Device & Profiles

**App Password Store** (`home-device/profiles/pkg/apppassword`):
A persistence seam (`Store` + `Open(Config)`) managing per-device credentials across file-backed (`dovecot`, `maddy`) and Stalwart HTTP (`StalwartStore`) adapters.
_Avoid_: password backend, credential manager.

**Profile Server** (`home-device/profiles/pkg/profileserver`):
A deep onboarding, WebUI, and monitoring HTTP server module extracted from `cmd/profile-server/`, owning single-construction `onboarding` and `monitoring/runtime` dependencies, authentication policy, ownership-scoped device revocation, and unified shutdown.
_Avoid_: profile runtime, handler bundle.

**Client Provisioning** (`home-device/profiles/pkg/onboarding`, `autoconfig`, `autodiscover`, `mobileconfig`, `profileserver`):
A deep provisioning module centered on the narrowed 4-operation `onboarding.Module` seam, unifying setup-intent QR issuance, pre-parsed templates, and canonical IMAP (`993/SSL`), SMTP (`587/STARTTLS`), and DAV endpoint formatting.
_Avoid_: config template bundle, provisioning helper.

## DNS & Setup

**Zone-Scoped Adapter** (`dns/provider`):
A DNS provider adapter (`ZoneClient`) resolved for a specific `Domain` and `ZoneID` with declared `Capabilities` (`CanCreate`, `CanUpdate`, `CanList`, `CanDelete`, `Types`).
_Avoid_: global DNS client, raw provider SDK.

**Migration Flow / Source / Destination** (`deploy/setup/pkg/wizard/flow`, `migrationsource`, `migrationdest`, `migrationsync`):
The `ADR-0001` orchestration and adapter modules that separate provider-sealed source authentication, destination config/TLS policy, multi-protocol sync, and phased migration execution.
_Avoid_: wizard-inline migration, provider type-switch.

**Migration Sync** (`deploy/setup/pkg/migrationsync`):
A deep multi-protocol sync module (`Module` with `Preview` and `Execute`) that unifies IMAP mail, CalDAV, CardDAV, VCF, and ICS migration behind one seam with shared `ProgressReporter` tracking.
_Avoid_: protocol sync helpers, wizard-driven DAV import.

**Compose Topology** (`deploy/setup/pkg/compose`):
The single-source `canonicalTopology` module that pairs container definitions with network and volume registration so generated `docker-compose.yml` manifests stay consistent across all deployment profiles.
_Avoid_: template map, compose script.

**Setup Config & Apply Engine** (`deploy/setup/pkg/config`, `deploy/setup/pkg/setupwizard`):
The `.darkpipe.yml` schema, validation, and migration module (`Config.Validate`, `Config.Migrate`) paired with the headless `setupwizard.Apply` engine that writes deployment artifacts.
_Avoid_: interactive wizard state, raw YAML writer.
