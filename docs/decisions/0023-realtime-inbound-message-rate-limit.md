# ADR 0023: Realtime inbound message rate limit

- Status: Accepted
- Date: 2026-12-19

## Context

The WebSocket gateway limits message size and subscription count, but an authenticated client could still send a high volume of small application messages on one connection. This can consume handler and response-queue capacity.

## Decision

- Apply a token bucket independently to each authenticated WebSocket connection.
- Permit a burst of 100 client text messages and refill at 10 messages per second, matching the existing per-connection subscription ceiling.
- Count every client text frame; when the bucket is empty, close the connection with WebSocket status 1008 and reason `message rate exceeded`.
- Keep the control-frame heartbeat separate; it is not an application text message.
- Do not add a Redis dependency or claim the limit applies across connections, users, IPs, or gateway replicas.

## Consequences

- A single noisy connection is bounded while normal clients can send short bursts.
- A client can multiply its message allowance by opening more connections; simultaneous-connection admission and per-user/IP message limits remain future work. Authenticated handshake attempts have a separate shared limit in [ADR 0024](0024-realtime-handshake-rate-limit.md).