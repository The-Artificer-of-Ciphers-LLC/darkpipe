# ADR-0008: Deepen cloud-relay queue lifecycle and extract relay daemon

- Status: Accepted
- Date: 2026-12-30

## Context
`cloud-relay/relay/queue` required callers to construct a `MessageQueue` and manually invoke snapshot/overflow restoration, used destructive `Dequeue`-then-`Enqueue` on failed deliveries (resetting `EnqueuedAt`, losing FIFO order, and risking orphaned `ObjectStore` payloads), held `q.mu` across S3 and snapshot I/O, and relied on wall-clock `time.Now()` calls. Meanwhile, `cloud-relay/cmd/relay/runtime.go` mixed daemon assembly, `smtp.Server` wiring, and untracked background goroutines inside `cmd/`, and `tailFileReader` did not handle log rotation or truncation.

## Decision
Deepen `cloud-relay/relay/queue` and extract `cloud-relay/relay/daemon`:
- **Queue Lifecycle (`cloud-relay/relay/queue`)**: expose `Open(ctx, QueueConfig)` as the self-restoring startup seam with optional `QueueConfig.Clock`. Replace `Dequeue`-then-`Enqueue` in `processor.go` with internal `lease`/`ack`/`nack` state (`inFlight`) that preserves `EnqueuedAt`, FIFO order, ciphertext, and `OverflowKey`, while releasing `q.mu` during S3 I/O and snapshot writes.
- **Relay Daemon (`cloud-relay/relay/daemon`)**: extract `Daemon` (`Open(ctx, cfg)` and `Close()`) from `cmd/relay/`, tracking `ephemeral` watcher and `TLSMonitor` goroutines with `sync.WaitGroup`, threading daemon shutdown `ctx` into `smtp.Server`/`Session.Data`, and making `tailFileReader` rotation- and truncation-safe (`os.SameFile` and `Seek(0, io.SeekStart)`).
- Collapse `strict.go` `GeneratePolicyMap()` + `ApplyToPostfix()` into `Apply()`, surface `ephemeral.VerifyResult.Err`, and inject `http.Client` + `Clock` into `WebhookNotifier` rate-limiting.

## Consequences
- Higher locality: queue persistence, lease state, and overflow cleanup live inside `MessageQueue`; daemon lifecycle and goroutine shutdown live inside `relay/daemon`.
- Higher leverage: `cmd/relay/main.go` becomes a thin entrypoint, and tests exercise `queue.Open` and `daemon.Open` with injected `Clock`, `ObjectStore`, and `Dialer` adapters without private-field access.
- Safer failure recovery: failed deliveries retain original `EnqueuedAt` for TTL expiry and never orphan S3 overflow objects.

## Rejected alternatives
1. Keep `Dequeue`-then-`Enqueue` with compensating timestamp parameters.
   - Rejected: leaks internal queue metadata and still risks FIFO inversion and orphaned overflow keys.
2. Keep `runtime.go` inside `cloud-relay/cmd/relay/`.
   - Rejected: shallow command wiring that prevented `daemon` reuse and deterministic shutdown testing.
3. Retain separate `GeneratePolicyMap()` and `ApplyToPostfix()` steps in `relay/tls`.
   - Rejected: two-step temporal coupling where callers could generate a map without applying it.
