# ADR-0010: Unify canonical compose topology, PQC mTLS policy, and ZoneClient seam

- Status: Accepted
- Date: 2026-12-30

## Context
Three cross-cutting seams carried drift or duplication across modules:
1. `deploy/setup/pkg/compose` maintained separate switches for container selection and volume registration, allowing generated `docker-compose.yml` manifests to drift.
2. `transport/mtls/client`, `transport/mtls/server`, and `transport/health` duplicated TLS 1.3 post-quantum `CurvePreferences`, CA pool loading, and `ConnectionState` inspection, while `transport/health` and `transport/wireguard/monitor` exposed untyped or overlapping health checks.
3. `dns/provider` still carried a legacy `DNSProvider` dual-seam (`interface.go`, `detector.go`, `dryrun.go`) alongside `ZoneClient`, forcing providers to maintain two adapter paths.

## Decision
Consolidate each seam onto a single canonical implementation:
- **Compose Topology (`deploy/setup/pkg/compose`)**: introduce `canonicalTopology(cfg)` as the single source of truth pairing container definitions with network and volume registration, backed by parity tests (`parity_test.go`).
- **PQC mTLS Policy (`transport/mtls`, `transport/health`)**: centralize `CurvePreferences`, `NewBaseTLSConfig`, `NewClientTLSConfig`, `NewServerTLSConfig`, `LoadCAPool`, and `ConnectionInfo` in `transport/mtls/policy.go`; unify `transport/health` around typed `WireGuardConfig`/`MTLSConfig` and `HealthStatus` (`CheckWireGuard`, `CheckMTLS`), retiring duplicated health logic in `transport/wireguard/monitor`.
- **Zone-Scoped DNS Adapter (`dns/provider`, `dns/setup`)**: delete legacy `DNSProvider`, `detector.go`, and `dryrun.go` so `ZoneClient` + `Resolver` is the sole provider seam, backed by `ZoneClient` contract tests in `cloudflare` and `route53`.

## Consequences
- Higher locality: compose topology rules, ADR-0007 PQC TLS policy, and DNS provider capabilities each have a single authoritative implementation.
- Higher leverage: `transport/mtls` client/server/health callers and `dns/setup` callers depend on narrower, typed interfaces with contract and parity tests.
- Reduced maintenance surface: retiring `DNSProvider` and duplicated mTLS/health helpers removes divergence paths.

## Rejected alternatives
1. Keep separate container and volume switches in `deploy/setup/pkg/compose`.
   - Rejected: guaranteed drift whenever a new mail, webmail, or calendar option is added.
2. Keep `DNSProvider` alongside `ZoneClient` for backwards compatibility.
   - Rejected: dual-seam overhead with no remaining external callers after `dns/setup` migration.
3. Leave `CurvePreferences` and `LoadCAPool` duplicated in `mtls/client`, `mtls/server`, and `transport/health`.
   - Rejected: risked inconsistent ADR-0007 curve ordering or TLS 1.3 enforcement across endpoints.
