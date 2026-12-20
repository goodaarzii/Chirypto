# Public API authentication

## Implemented endpoints

The current backend slice provides:

| Method | Path | Purpose |
|---|---|---|
| `POST` | `/api/v1/auth/register` | Create an email/password account and session |
| `POST` | `/api/v1/auth/login` | Verify credentials and create a session |
| `POST` | `/api/v1/auth/refresh` | Rotate or recover the matching idempotent refresh result |
| `POST` | `/api/v1/auth/logout` | Revoke the session family identified by the bearer access token |
| `POST` | `/api/v1/me/realtime/ticket` | Issue a short-lived, single-use browser WebSocket ticket |
| `GET` | `/api/v1/me/preferences` | Read the authenticated user's typed preferences |
| `PUT` | `/api/v1/me/preferences` | Replace all of the authenticated user's typed preferences |
| `GET` | `/api/v1/me/watchlists` | Read the authenticated user's persisted watchlist snapshot |
| `POST` | `/api/v1/me/watchlists` | Create an owned watchlist |
| `PATCH` | `/api/v1/me/watchlists/{watchlist_id}` | Rename an owned watchlist |
| `DELETE` | `/api/v1/me/watchlists/{watchlist_id}` | Delete an owned watchlist |
| `POST` | `/api/v1/me/watchlists/{watchlist_id}/items` | Add a canonical asset to an owned watchlist |
| `DELETE` | `/api/v1/me/watchlists/{watchlist_id}/items/{asset_id}` | Remove an asset from an owned watchlist |
| `PUT` | `/api/v1/me/watchlists/{watchlist_id}/items/order` | Reorder all assets in an owned watchlist |
| `GET` | `/api/v1/users/{user_id}/profile` | Read the authenticated user's account profile |
| `GET` | `/api/v1/users/{user_id}/preferences` | Read the authenticated user's preferences |
| `PUT` | `/api/v1/users/{user_id}/preferences` | Update the default quote currency preference |
| `GET` | `/api/v1/users/{user_id}/sessions` | List a bounded page of the authenticated user's active sessions |
| `DELETE` | `/api/v1/users/{user_id}/sessions/{session_id}` | Revoke one owned session |

## Self-service API direction (partially implemented)

The existing profile, legacy preference, and session routes include `{user_id}` in the path. The API validates the bearer token and rejects a path ID that does not match the authenticated principal; the path ID is not treated as authorization. New `/api/v1/me/watchlists` and `/api/v1/me/preferences` routes derive ownership from the validated principal. The proposed `/api/v1/me/profile` and `/api/v1/me/sessions` contract remains future work; see [ADR 0006](decisions/0006-self-service-api-identity.md).

Before a frontend builds profile or session flows against these APIs, settle and implement the remaining self-service contract. The proposed routes are `/api/v1/me/profile` and `/api/v1/me/sessions` (with `/api/v1/me/sessions/{session_id}` for revocation); the server derives the user ID from the validated token/session context, so the client sends no separate user ID. Keep resource identifiers such as `session_id` when they identify the object being operated on, and enforce ownership server-side. Add the new routes compatibly, update OpenAPI and tests, and make any deprecation of the existing `/users/{user_id}/...` routes a deliberate contract decision.

Administrative operations on other users are a separate future capability: use a clearly administrative route boundary and explicit server-side role/permission checks, with audit coverage. Do not add admin endpoints or roles without a concrete requirement, and never rely on a user ID in the request as proof of authorization.

Registration and login return a short-lived access JWT and an opaque refresh token in a `Cache-Control: no-store` JSON response. Logout requires `Authorization: Bearer <access-token>`. Refresh requires a JSON `refresh_token` and an `Idempotency-Key` header containing a client-generated UUID v4. A client must persist and reuse the same idempotency key when retrying that refresh attempt.

### Browser WebSocket ticket handoff

`POST /api/v1/me/realtime/ticket` requires an active bearer-authenticated session and exactly one `Origin` from `CHIRYPTO_BROWSER_ALLOWED_ORIGINS`. The endpoint applies a shared 20-per-user-per-minute limit and returns a no-store, 256-bit random ticket; Redis stores only its SHA-256 digest, with a maximum 30-second lifetime. The ticket is single-use and bound to the authenticated user/session, exact Origin, and access JWT expiry. API and Realtime must use the same comma-separated allowlist; empty configuration disables this flow. Production entries must be exact HTTPS origins; no wildcard or path is accepted.

The browser presents the ticket as `chirypto-ticket.<ticket>` alongside `chirypto.v1` in the WebSocket `Sec-WebSocket-Protocol` header. The gateway consumes it atomically, enforces the same Origin, and returns only `chirypto.v1`. Never put tickets in URLs or logs; redact `Sec-WebSocket-Protocol` at any proxy that records request headers. This handoff is not cookie login/refresh: the browser needs an access JWT held only in memory and must not persist the refresh token from the current JSON login response. Full browser session cookies remain a separate client-authentication milestone.

Profile reads require a valid bearer access token and an active PostgreSQL session. The requested `user_id` must match the user in the token; the application service rejects mismatched owner IDs before persistence, and the repository query also constrains both IDs. Missing and cross-user profiles return the same `404`. The response is `Cache-Control: no-store`. This is a read-only account profile (ID, email, creation time); email remains unverified.

Watchlist operations require the same active bearer session. The caller's owner ID always comes from the validated principal; each watchlist mutation is owner-scoped in the repository, and missing and other-owner watchlists return the same `404`. The API allows at most 20 watchlists per user and 100 unique canonical asset IDs per watchlist; names are trimmed, non-empty, and at most 64 Unicode code points. Writes serialize on the owner row so concurrent requests cannot exceed either cap or leave inconsistent item positions. Each authenticated user is limited to 60 watchlist requests per minute, with a hashed user identifier in the rate-limit key.

`GET /api/v1/me/watchlists` returns the complete bounded snapshot. REST is the cross-client source of truth: clients fetch it after refresh, reconnect, or a mutation; watchlist changes are not pushed over WebSocket and no revision-polling or event pipeline is used. Duplicate asset adds return the existing item with `200` and do not change its position; removing an absent item returns `204`; reordering must submit every current asset ID exactly once, and positions are assigned from zero in that order. Asset IDs are stable canonical IDs validated through Market Data gRPC, never by reading Market Data tables. See [ADR 0028](decisions/0028-watchlists-rest-snapshot-sync.md).

Preference reads and updates require the same active bearer session and owner check at both the application and repository boundaries; cross-user requests return the same `404` as a missing user. `GET` and `PUT` responses use `Cache-Control: no-store`. The `/api/v1/me/preferences` route derives the owner from the principal and replaces all preference fields; the compatible `/api/v1/users/{user_id}/preferences` route still updates only `default_quote_currency`, preserving the other stored choices. Defaults are USD, system theme, compact mode disabled, notifications disabled, and immediate frequency. Themes are system/light/dark; notification frequency is immediate/daily/never. Currency updates accept exactly three ASCII letters and normalize them to uppercase; this does not assert provider support. Notification fields are preferences only and do not trigger delivery or alert evaluation.

Session management uses the same ownership rule: the path `user_id` must match the authenticated principal, and repository queries/revocation constrain sessions by that owner. Listing returns unrevoked, unexpired sessions ordered by creation time descending, with `limit` defaulting to 50 (maximum 100) and `offset` defaulting to 0 (maximum 10000); `has_more` indicates another page. Each item includes its ID and lifecycle timestamps, and marks the session associated with the current access token. Responses are `Cache-Control: no-store`. Deleting a session is idempotent and returns `204` even if the session ID is unknown; revocation takes effect on subsequent requests using that session. Device names/user-agent data are not stored or exposed.

Authentication security events are persisted in the API-owned `auth_audit_events` table: `registration_succeeded`, `login_succeeded`, `login_failed`, `refresh_rotated`, `refresh_reuse_detected`, and `session_revoked`. Events contain only the type, optional internal user/session IDs, and UTC event time. Failed login rows deliberately contain no account identifier so unknown-account and incorrect-password attempts are not distinguishable in the audit data; no email, source IP, password, access token, refresh token, or idempotency key is stored. Successful state changes and refresh replay revocation write their audit event in the same PostgreSQL transaction; failed-login audit writes are standalone and login fails closed if the audit write fails. The API does not expose audit records. This is an application-level audit trail, not a tamper-proof archive; database-level access control, retention, review, and export policies remain operational follow-up work.

Watchlist mutations are recorded separately in `watchlist_audit_events` in the same transaction as the mutation. Preference updates are recorded in `user_preference_audit_events` in the same transaction. These records contain event type, owner/resource identifiers where applicable, and UTC event time only; preference values and sensitive payloads are not stored. The API does not expose these audit records.

Refresh idempotency is deliberately bounded: the same key can recover the same successor while that successor is still unconsumed and the session remains active. A different key or reuse after a subsequent rotation is treated as replay and revokes the session family. Serialize refresh operations for each session.

## Credential and password policy

- Access credentials are EdDSA-signed JWTs valid for 15 minutes. Validation checks the signature, algorithm, `kid`, issuer, audience, required claims, and expiry; protected handlers must also check that the user/session remains active in PostgreSQL.
- Sessions expire absolutely after 30 days. Logout revokes the session family; it does not merely discard a client-side token.
- The initial refresh token is 32 random bytes, encoded as base64url. PostgreSQL stores its SHA-256 hash.
- Rotated refresh tokens use a domain-separated HMAC-SHA-256 derivation over the previous token, UUID v4 idempotency key, and a dedicated derivation key. PostgreSQL stores the successor hash, idempotency-key hash, and derivation-key ID—never the raw or encrypted successor.
- Passwords are 12–1024 bytes. Argon2id uses 64 MiB memory, 3 iterations, parallelism 1, a 16-byte random salt, and a 32-byte output. Hash encodings include version/parameters; verification rejects unsupported or excessive stored parameters. Each API process permits at most two concurrent hash/verify operations and returns service unavailable when saturated.
- Login failure responses do not distinguish an unknown account from an incorrect password. Registration currently returns a conflict for an existing email, so it can reveal account existence; rate limiting reduces but does not eliminate that risk.
- Email ownership is not verified. Do not treat the submitted email as verified until an email provider, abuse policy, and verification flow are designed.

## Rate limiting and request validation

Auth bodies must be `application/json`, contain no unknown fields, and stay at or below 8 KiB. Redis fixed-window limits fail closed if Redis is unavailable:

- registration: 5 requests per source IP per hour;
- login: 30 per source IP and 8 per normalized email per 15 minutes;
- refresh and logout: 60 per source IP per minute.
- watchlist and self-service preference routes: 60 per authenticated user per minute, using a hashed user ID in the rate-limit key.

Rate-limit keys contain SHA-256 digests of the source IP, email, or authenticated user ID, not raw values. The API does not trust `X-Forwarded-For`; when deployed behind a proxy, configure the network boundary so clients cannot spoof the immediate peer and plan a trusted-proxy policy before changing this behavior.

## Key configuration and rotation

Production requires these variables, injected from the environment's secret manager:

- `CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID`: active JWT signer key ID.
- `CHIRYPTO_AUTH_JWT_SIGNING_KEY`: standard-base64 raw 64-byte Ed25519 private key.
- `CHIRYPTO_AUTH_JWT_PUBLIC_KEYS`: JSON object mapping key IDs to standard-base64 raw 32-byte Ed25519 public keys. Include old public keys during a staged rotation.
- `CHIRYPTO_AUTH_REFRESH_DERIVATION_ACTIVE_KEY_ID`: active refresh-token derivation key ID.
- `CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS`: JSON object mapping key IDs to standard-base64 32-byte HMAC keys. Retain old entries while active sessions may need idempotent retry recovery.

JWT and refresh derivation keys must be generated independently and must never be reused for another purpose. A small local Go snippet for generating values is:

```go
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

func main() {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	refreshKey := make([]byte, 32)
	if _, err := rand.Read(refreshKey); err != nil {
		panic(err)
	}
	publicKeys := base64.StdEncoding.EncodeToString(publicKey)
	refreshKeys := base64.StdEncoding.EncodeToString(refreshKey)
	fmt.Printf("CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID=jwt-2026-01\n")
	fmt.Printf("CHIRYPTO_AUTH_JWT_SIGNING_KEY=%s\n", base64.StdEncoding.EncodeToString(privateKey))
	fmt.Printf("CHIRYPTO_AUTH_JWT_PUBLIC_KEYS={\"jwt-2026-01\":\"%s\"}\n", publicKeys)
	fmt.Printf("CHIRYPTO_AUTH_REFRESH_DERIVATION_ACTIVE_KEY_ID=refresh-2026-01\n")
	fmt.Printf("CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS={\"refresh-2026-01\":\"%s\"}\n", refreshKeys)
}
```

Run such generation only in a trusted local environment; send output directly to secret management and do not commit, paste into issue trackers, or retain it in logs. In development/test, omitting key configuration generates ephemeral process keys; a restart invalidates outstanding access JWTs and may prevent idempotent recovery for a previously rotated refresh token. An unconsumed refresh token can still be used with the new process key; the database session itself is not cleared.

For JWT rotation, deploy the new public key to the verification ring before switching the active signer, then retain the old public key for at least the access-token lifetime. For refresh derivation rotation, deploy the new key alongside old keys, switch the active key ID, and retain prior keys for at least 30 days after last use. Never rotate by reusing the JWT key as the HMAC key.

## Client credential-storage designs

These are designs for later client work, not behavior implemented by the current bearer API. The current registration and login responses return both credentials as JSON and must not be used by a browser client that persists the response.

### Browser

For a browser client, add a dedicated cookie-based auth contract rather than persisting the current JSON refresh token. Keep the short-lived access JWT in memory only. Set the refresh token only as a `__Host-chirypto_refresh` cookie with `Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, and no `Domain`; do not include it in JSON. Browser login/registration must set this cookie, refresh must rotate it, and logout must revoke the family and clear it. The API continues to store only the refresh-token hash.

Cookie-authenticated state-changing requests require a CSRF token and a strict `Origin` allowlist; `SameSite` is defense in depth, not the sole CSRF control. Keep `GET` requests free of state changes, use HTTPS, set `Cache-Control: no-store`, and configure credentialed CORS only for explicit trusted origins (never `*`). Before implementing this design, choose the CSRF token exchange and browser endpoint contract, then update OpenAPI and add CSRF/Origin negative tests. The current JSON bearer endpoints remain available to native clients and API tooling.

### Native mobile

Keep the current bearer-token contract for native clients. Hold access tokens in process memory; store refresh tokens using an approved Android Keystore-backed or iOS Keychain library, not ordinary preferences or files. Exclude credentials from backups, logs, analytics, crash reports, and screenshots. Serialize refresh per session and persist the old refresh token together with its UUID idempotency key in secure storage until the rotation response is accepted; atomically replace that pair with the successor after success so a retry can recover the same result. Never embed provider or server signing keys in an app. Select the KMP storage library and platform backup behavior when mobile implementation is planned.

## Email verification and password-recovery threat model

Neither flow is implemented. Email addresses are currently unverified, and a submitted address must not be treated as proof of ownership. Relevant threats are account enumeration, mailbox takeover, email flooding, token theft through logs/referrers/analytics, token guessing or replay, and races between recovery and active sessions. The existing registration response can reveal an already-registered email; that documented risk remains until a product-approved registration/verification policy changes the contract.

Before enabling email verification, require a selected delivery provider and sender-domain policy, abuse controls and quotas, a resend cooldown, generic responses that do not confirm account existence, and an explicit rule for changing an address. Verification tokens should be cryptographically random, purpose-bound, single-use, short-lived, and stored only as hashes; expire replaced tokens, rate-limit issuance and attempts, and prevent token values from reaching access logs, referrers, third-party scripts, or analytics. Mark an address verified only after the token is redeemed successfully.

Before enabling password recovery, send a purpose-bound single-use token only to an already verified address, store only its hash, impose a short expiry and attempt/issuance limits, and return a generic response for known and unknown accounts. Redeeming a token must atomically update the password hash, consume the token, revoke every active session/refresh-token family, and write an audit event; send a security notification after success. Recovery must not bypass any future MFA requirement. The delivery provider, abuse/retention policy, account-enumeration response, and session invalidation behavior are owner decisions required before these endpoints are designed or implemented.

## Not implemented / deployment caveats

Browser cookie endpoints and mobile secure-storage integration remain unimplemented; their Phase 5 designs are recorded in [ADR 0005](decisions/0005-client-credential-storage.md). Email verification, password reset, MFA, audit review/export/retention controls, and ownership checks for future resource types remain outside this phase. Ownership enforcement currently covers account-profile reads, watchlists, preferences, and session management. Registration does not establish mailbox ownership. PostgreSQL migrations and repository integration behavior have been exercised against a temporary local PostgreSQL database, but production security review and deployment validation remain necessary.