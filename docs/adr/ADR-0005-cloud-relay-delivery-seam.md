# ADR-0005: Deepen cloud-relay delivery pipeline and transport dialer seam

- Status: Accepted
- Date: 2026-12-04

## Context
Mail forwarding in `cloud-relay/relay/forward` was split across shallow transport-specific forwarders (`wireguard.go`, `mtls.go`, `queued.go`), each duplicating SMTP client framing, timeouts, and queue fallback. `MTLSDialer` relied on a background `MaintainConnection` loop instead of per-attempt dialing, `MessageQueue` lacked `context.Context` threading for drain cancellation, and `cloud-relay/relay/logutil` carried redundant redaction helpers.

## Decision
Consolidate forwarding behind a deep `Delivery Pipeline` (`cloud-relay/relay/forward/pipeline.go`) and a single-attempt `Dialer` seam (`cloud-relay/relay/forward/dialer.go`):
- `Dialer` exposes `DialContext(ctx context.Context) (net.Conn, error)`, implemented by `WireGuardDialer` (TCP over WireGuard) and `MTLSDialer` (single-attempt `mtlsClient.Connect(ctx)` instead of `MaintainConnection`).
- `Pipeline` owns SMTP client framing, bounded per-attempt timeouts (`AttemptTimeout`), encrypted `MessageQueue` fallback, and background drain lifecycle (`NewPipeline`, `Forward`, `Close`).
- Thread `context.Context` through `MessageQueue` (`StartProcessor(ctx, ...)` and queue operations) so `Pipeline.Close` cleanly stops background draining.
- Delete `cloud-relay/relay/logutil` and its redundant redaction utilities.

## Consequences
- Higher locality: SMTP framing, attempt timeouts, and fallback policy live in one `Pipeline` implementation rather than across transport forwarders.
- Higher leverage: callers and tests exercise `Pipeline` over an in-memory `Dialer` adapter without real WireGuard or mTLS sockets.
- Deterministic lifecycle: `ctx` threading makes queue drain shutdown explicit and race-free.

## Rejected alternatives
1. Keep separate `WireGuard` and `mTLS` forwarders with a `QueuedForwarder` wrapper.
   - Rejected: shallow modules duplicating SMTP framing and timeout logic.
2. Keep `MaintainConnection` in `MTLSDialer`.
   - Rejected: hides connection state behind a background loop, complicating per-attempt timeouts and cancellation.
3. Retain `cloud-relay/relay/logutil` alongside the new pipeline.
   - Rejected: dead/redundant helper package with no remaining seam value.
