# ADR 0020: Realtime heartbeat and idle timeout

- Status: Accepted
- Date: 2026-12-18

## Context

The Realtime Gateway previously depended on clients sending application-level JSON ping messages. A disconnected or stalled peer could otherwise remain registered until token expiry or another write failed. The WebSocket library supports control-frame pings that wait for a matching protocol pong while the handler's read loop remains active.

## Decision

- Send one WebSocket control Ping every 30 seconds for each authenticated connection.
- Require the matching control Pong within 10 seconds. Close and unregister the connection if the deadline expires or writing the Ping fails.
- Keep application-level JSON `ping`/`pong` available as a separate client-initiated protocol operation; control frames do not change the JSON message schema.
- Clients must continuously read from the WebSocket so their library can process control frames. The gateway does not infer failure solely from a lack of application messages.

## Consequences

- Stalled peers are detected within at most one heartbeat interval plus the Pong deadline, subject to scheduling and network delay.
- The heartbeat adds bounded control traffic and uses the existing per-connection writer; it creates no additional goroutine or shared service dependency.
- Global connection/rate limits, metrics and trace correlation, and browser Origin policy remain separate work.