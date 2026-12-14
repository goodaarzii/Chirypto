# ADR 0005: Client credential-storage designs

- Status: Proposed; design only, no client or API contract change
- Date: 2026-12-14

## Context

The Phase 5 API currently returns a short-lived access JWT and refresh token in JSON for bearer clients. Browser and mobile clients are deferred, but the Phase 5 exit criteria require credential-storage designs. Repository security rules prohibit long-lived browser credentials in `localStorage`, require CSRF controls for cookie sessions, and require platform secure storage for mobile refresh credentials.

## Proposed design

- Keep the current JSON bearer contract for native clients and API tooling. Do not use it as a persistent browser credential flow.
- For a future browser client, define a dedicated cookie-based contract: keep access JWTs in memory, set refresh tokens only in a `__Host-chirypto_refresh` cookie (`Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, no `Domain`), and never return the refresh token in browser-readable JSON. Refresh rotates the cookie; logout revokes the family and clears it. The API continues to persist only the refresh-token hash.
- Require a CSRF token and strict `Origin` validation on cookie-authenticated state changes, use HTTPS and `Cache-Control: no-store`, and allow credentialed CORS only for explicitly trusted origins. Review endpoint shape, CSRF exchange, and cookie lifetime before changing OpenAPI.
- For native mobile, keep the access token in memory and use an approved Android Keystore-backed/iOS Keychain library for the refresh token. Exclude credentials from backups, logs, analytics, and crash reports. Serialize refresh per session and keep the previous refresh token plus its idempotency UUID together in secure storage until a response is accepted; replace them atomically after rotation succeeds.
- Do not embed provider credentials or server signing/derivation keys in browser or mobile applications.

## Consequences and open decisions

- No cookie endpoint, browser integration, mobile client, dependency, or API contract is added by accepting this design record.
- Before implementation, the owner must select the browser CSRF exchange and exact browser endpoint contract, allowed web origins, cookie lifetime, and the approved mobile secure-storage library/platform backup policy.
- Email delivery, verification, password reset, and MFA are separate flows; their threat model and implementation gates are documented in [authentication.md](../authentication.md).
- Revisit this proposal when the web or mobile client phase selects its concrete architecture.