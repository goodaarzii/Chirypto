# ADR 0025: Realtime browser ticket authentication

- Status: Accepted
- Date: 2026-12-20

## Context

Browser WebSocket APIs cannot set an `Authorization` header. The initial Realtime handshake therefore supported native bearer JWTs only and rejected every request with an `Origin` header. Browser access needs a safe handoff that does not put bearer tokens or tickets in URLs and that prevents untrusted web origins from opening authenticated sockets. The Realtime Gateway has no API identity database; the existing Redis dependency is shared by API and Realtime. This ADR resolves the browser-auth deferral in [ADR 0017](0017-realtime-bearer-authentication.md) without changing its native bearer-JWT decision.

## Decision

- Keep the existing short-lived bearer JWT handshake for native clients. Do not send API JWT signing keys to Realtime.
- The authenticated Public API exposes `POST /api/v1/me/realtime/ticket`. It validates the active session, requires one exact `Origin` from `CHIRYPTO_BROWSER_ALLOWED_ORIGINS`, and returns a cryptographically random 32-byte ticket with `Cache-Control: no-store`.
- Ticket lifetime is at most 30 seconds and never exceeds the originating access JWT expiry. Bind the ticket to the validated user ID, session ID, exact Origin, and access-token expiry.
- Hash the random ticket with SHA-256 before using it as a Redis key. Store the bounded record with Redis TTL; atomically redeem and delete it only when the handshake Origin matches. A wrong Origin does not consume the ticket. Redis failure rejects issuance or redemption; never fail open.
- The browser offers `chirypto.v1` and `chirypto-ticket.<ticket>` as WebSocket subprotocols. Realtime validates the exact configured Origin, redeems the ticket once, and negotiates only `chirypto.v1`. Never accept ticket query parameters or application messages.
- Configure the same comma-separated allowlist on API and Realtime. Accept only canonical exact origins, reject wildcards/paths, require HTTPS in production, and allow HTTP only for loopback in development/test. Empty configuration disables browser ticket issuance and Origin-bearing handshakes.
- Limit ticket issuance to 20 per authenticated user per minute; the existing shared Realtime handshake limit also applies after ticket redemption.
- Continue closing connections at the source access JWT expiry. A logout/session revocation after ticket issuance is not observed by Realtime until that expiry, for at most 15 minutes.
- The ticket handoff does not add browser login/refresh cookies. Browser code must keep the access JWT in memory only and must not persist the refresh token returned by the existing JSON login API. Full browser session cookies/refresh remain separate work.
- Redact `Sec-WebSocket-Protocol` in any proxy or diagnostic logs because the request header temporarily carries the ticket.

## Consequences

- Browser WebSocket handshakes now have a short-lived, single-use credential and exact Origin enforcement without sharing the API signing secret or adding a service/database.
- API and Realtime require compatible Redis and Origin-list configuration for browser support; both fail closed if ticket storage/redeeming is unavailable.
- Ticket replay, Origin mismatch, expiry, CORS preflight, and Redis outage require negative tests. The browser ticket does not make the overall login/refresh session cookie-safe or provide immediate logout revocation.