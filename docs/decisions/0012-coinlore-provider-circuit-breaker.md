# ADR 0012: CoinLore adapter-local circuit breaker

- Status: Proposed
- Date: 2026-12-16

## Context

Bounded retries limit one request's attempts, but repeated scheduled calls can continue retrying while CoinLore is unavailable. The adapter needs a bounded way to stop new calls temporarily and expose its current availability state without adding provider-specific behavior to the market domain contract.

## Decision

- Track circuit state in each CoinLore adapter instance; it is process-local, not persisted, and not shared across replicas or adapter instances.
- Open after three consecutive failed HTTP operations, where an operation includes the adapter's bounded retry sequence. Caller cancellation and failures before an outbound request do not count.
- Keep the circuit open for 30 seconds, then allow one half-open probe. A successful response closes and resets the circuit; a failed probe reopens it for another 30 seconds.
- While open or while a half-open probe is in flight, reject calls with `ErrCircuitOpen` without sending a provider request.
- Expose a read-only `Health` snapshot from the adapter. This is not a durable health record, metrics endpoint, or cross-replica coordination mechanism.

## Consequences

- After repeated provider failures, scheduled calls fail fast until the cooldown expires, protecting provider quota and reducing repeated load.
- The failure threshold and cooldown are provisional and require owner review alongside the request retry policy in ADR 0011.
- Runtime metrics, durable provider health, and shared breaker state remain separate Phase 7 work.
- CoinLore remains approved for private/local use only; the breaker does not expand data-display or redistribution rights.