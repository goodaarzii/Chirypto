# ADR 0011: Bounded retries for market provider GET requests

- Status: Accepted — owner approved on 2026-12-17
- Date: 2026-12-16
- Supersedes: The no-automatic-retry behavior in ADR 0008, section “Decision”

## Context

The Phase 7 collector schedules repeated, idempotent provider reads. A transient network failure, rate limit, or provider server error currently fails the poll immediately, even when a short bounded retry could recover. Retries must not exceed the provider's request budget, ignore cancellation, repeat permanent client errors, or expose provider response bodies.

## Decision

- Retry only fixed-destination CoinLore HTTP GETs that fail at the transport layer or return HTTP 408, 429, or 5xx.
- Permit at most three total attempts per request. Admit every attempt through the shared request budget.
- Use full-jitter exponential backoff beginning at 250 ms and capped at 2 seconds when the response has no valid `Retry-After` value.
- Honor delta-seconds and HTTP-date `Retry-After` values through 30 seconds. Do not retry that request when a valid server delay exceeds 30 seconds.
- Do not retry permanent HTTP errors or successful responses with invalid content type, oversized bodies, read failures, or malformed JSON.
- Make the wait context-cancelable and never include provider response bodies in errors.

## Consequences

- A transient poll can make up to two extra outbound requests; each remains subject to one-second process-local pacing and the provider's supplied retry delay.
- The retry policy is per request and process-local. It does not provide cross-replica quota coordination or durable provider health state; the adapter-local circuit breaker is described separately in accepted ADR 0012.
- The owner approved the 30-second retry window and delay bounds on 2026-12-17; revisit them if provider terms or rate-limit behavior changes.
- CoinLore remains approved for private/local use only; retries do not expand data-display or redistribution rights.