# ADR 0017: Realtime gateway bearer authentication

- Status: Accepted for the initial Phase 9 handshake
- Date: 2026-12-18

## Context

Phase 9 requires authenticated realtime connections. The API currently issues short-lived EdDSA access JWTs, while the Realtime Gateway owns no business database. The gateway must not receive the API's private signing key or query API-owned tables. Browser WebSocket clients cannot set arbitrary request headers, and browser-cookie authentication is not implemented.

## Decision

- Native clients and authorized test tools present the existing access JWT in the HTTP `Authorization: Bearer` header during the WSS handshake.
- The gateway validates the JWT signature, algorithm, issuer, audience, required claims, and expiry using a public verification-key ring. Its configured credentials contain no signing private key.
- Reject missing, invalid, or expired credentials before upgrading the connection. Never accept credentials in query parameters or WebSocket messages.
- Limit each connection's lifetime to the JWT expiry and disconnect it at expiry. Because the gateway does not read API session state, a revoked token can remain usable until expiry; the maximum delay is the existing 15-minute access-token lifetime.
- Defer browser support until a separate cookie or ticket authentication contract is approved. Do not pass bearer credentials through a URL. Browser access also requires a strict Origin allowlist.

## Consequences

- Realtime remains independent of the API database and receives only public verification keys; key rotation must keep the gateway's public-key ring current.
- Logout is not immediately propagated to an established realtime connection. The bounded exposure is the remaining lifetime of the access token, and the connection must end at token expiry.
- This handshake supports native clients and test tools, not browser JavaScript clients. Browser credential transport and its Origin policy remain future owner-reviewed work.
- No database migration or REST API contract change is required for this decision.