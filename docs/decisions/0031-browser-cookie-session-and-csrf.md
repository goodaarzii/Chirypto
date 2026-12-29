# ADR 0031: Browser cookie sessions and synchronizer CSRF tokens

- Status: Accepted
- Date: 2026-12-22

## Context

The native authentication contract returns both an access JWT and opaque refresh token as JSON. A browser must not persist the refresh token in `localStorage`, `sessionStorage`, IndexedDB, or another recoverable client store. Browser WebSocket tickets and user-owned watchlist, preference, and alert operations require a short-lived access JWT, while refresh needs a credential that is not available to JavaScript.

The API already shares Redis for rate limits and ephemeral security state. Browser origins are configured as an exact allowlist with `CHIRYPTO_BROWSER_ALLOWED_ORIGINS`; wildcard origins are not acceptable for credentialed CORS.

## Decision

- Add separate `/api/v1/auth/browser/*` endpoints; keep native JSON auth endpoints and their contracts unchanged.
- Store refresh credentials only in the `__Host-chirypto_refresh` cookie, with `Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, no `Domain`, and a maximum 30-day age. Never return the refresh token in JSON.
- Return access and synchronizer CSRF tokens in `Cache-Control: no-store` JSON. Browser code holds both only in process memory; access tokens are not persisted.
- Persist only the UUID v4 refresh-operation idempotency key in `localStorage` until the refresh response is accepted, because losing that key with an uncertain response could turn a retry into refresh-token replay. This value is not a credential and is validated as a UUID v4; clear it after successful login, refresh, or logout. Serialize same-origin tab refreshes with the Web Locks API where available.
- After a page reload, `POST /api/v1/auth/browser/csrf` requires the refresh cookie and an exact allowed Origin, issues a new random 256-bit synchronizer token, and stores only its SHA-256 digest in Redis, keyed by the SHA-256 digest of that refresh token, for at most 24 hours.
- Refresh and logout require the refresh cookie, exactly one `X-CSRF-Token` header matching the stored synchronizer token, and an exact allowed Origin. Refresh also requires an idempotency UUID v4 and rotates the refresh cookie. Logout additionally requires the bearer access JWT and revokes its session family.
- Require an exact allowlisted Origin for all browser auth endpoints. Credentialed CORS returns only the validated origin and is never enabled with `*`. Preflight accepts only `POST` and the explicitly supported headers.
- Redis failures fail closed for CSRF issuance, validation, and cleanup. Rate-limit CSRF bootstrap by source IP. Do not make any `GET` request mutate state.
- The browser refresh cookie is not an authentication mechanism for user resources; those handlers continue to require the bearer access token and enforce the authenticated principal's ownership.

## Consequences

- A browser can recover after reload without exposing the refresh token to JavaScript; it must bootstrap a new CSRF token before refreshing and reuse the pending non-secret idempotency key when recovering an uncertain rotation.
- SameSite is defense in depth. Strict Origin checks and the synchronizer token protect refresh/logout from cross-site requests.
- Local web development must allowlist the exact Vite origin. Production origins must be HTTPS and explicitly configured on the API and Realtime services.
- Redis is required for browser CSRF state. If Redis is unavailable, the browser cannot refresh or log out through these routes; existing access JWTs remain subject to normal expiry and session checks.
- This decision does not implement email verification, password recovery, MFA, or persistent browser credential storage.

## Validation

OpenAPI documents cookie and header requirements. Handler tests cover secure cookie flags, absence of refresh-token JSON, origin rejection, CSRF-required refresh, preflight rejection, token bootstrap, and rotation. Redis integration coverage checks token hashing and validation across clients when `CHIRYPTO_TEST_REDIS_URL` is configured.