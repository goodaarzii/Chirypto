# ADR 0027: Realtime active connection limit

- Status: Accepted
- Date: 2026-12-20

## Context

The authenticated handshake-attempt limit controls connection churn, but a user can keep many valid WebSocket connections open across devices and Realtime replicas. Invalid or unauthenticated handshakes are not bounded by the user-based limit. The gateway sits behind a TLS ingress and has no configured trusted-proxy/source-IP contract, so interpreting forwarded-IP headers in the application would permit spoofing or group unrelated clients behind a shared proxy address.

## Decision

- Limit each authenticated user to five simultaneous Realtime WebSocket connections across all gateway replicas.
- Reserve a per-connection lease atomically in the existing Redis dependency before WebSocket upgrade. Reject a full budget with HTTP 429 and `Retry-After: 60`; fail closed with a generic HTTP 503 if Redis cannot enforce admission.
- Release the lease on connection close or failed upgrade. Set its expiry to the source JWT expiry plus one minute so abandoned entries from a process crash are bounded.
- Use only the validated JWT or redeemed ticket user ID as the subject. Do not trust client-supplied identity.
- Enforce invalid/unauthenticated handshake IP limits at the TLS ingress using trusted source-IP data. The gateway must not trust `X-Forwarded-For` or similar headers until a reviewed trusted-proxy configuration exists.

## Consequences

- One user cannot consume unbounded WebSocket connection resources by opening more devices/tabs or spreading connections across replicas.
- A browser ticket is consumed during authentication even when connection admission later rejects the handshake; the browser must request a new ticket before retrying.
- If Redis cleanup fails or a gateway crashes, the slot can remain unavailable until its short lease expires.
- The public edge remains responsible for invalid/unauthenticated IP abuse controls; they must be configured before exposing the service to untrusted public traffic.