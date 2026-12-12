# ADR 0002: Password authentication and refresh idempotency

- Status: Accepted for the initial Phase 5 authentication slice
- Date: 2026-12-12

## Context

The Public API has a user/session schema but no authentication behavior. The first vertical slice needs password registration and login, access-token validation, refresh rotation, logout, and a client contract that can recover from a lost refresh response. The repository security rules require opaque refresh tokens to remain hash-only at rest and prohibit storing recoverable raw values.

## Decision

- Implement self-service email/password registration and login at `/api/v1/auth/*`; the first client contract uses bearer credentials. Browser cookie/CSRF handling and mobile client integration remain separate work.
- Hash passwords with versioned Argon2id encodings using 64 MiB memory, 3 iterations, parallelism 1, 16-byte random salts, and 32-byte output. Require 12–1024 password bytes. Stored hash parameters are bounded before verification.
- Bound Argon2 hashing/verification to two concurrent operations per API process; fail fast with service unavailable when saturated rather than allowing memory usage to grow with request concurrency.
- Issue EdDSA-signed JWT access credentials with a 15-minute lifetime, issuer `chirypto-api`, audience `chirypto-client`, subject/user ID, session ID, issue/expiry times, a unique token ID, and a `kid`. Configure the active Ed25519 private key separately from a key-ID-indexed verification public-key ring. Production keys come from secret management; absent development/test keys are process-ephemeral.
- Give each session a 30-day absolute expiry. Generate the initial opaque refresh token from 32 cryptographically random bytes and persist only its SHA-256 digest.
- Require a client UUID v4 `Idempotency-Key` for every refresh request. Derive a successor refresh token deterministically with HMAC-SHA-256 from the previous token bytes, the idempotency key, a domain separator, and a dedicated derivation key identified by `derivation_key_id`. Persist only the successor's SHA-256 digest, the idempotency-key SHA-256 digest, and the derivation-key ID; do not persist a plaintext or encrypted refresh token.
- A matching retry can recover the same successor only while that successor remains unconsumed and the session is active. A different idempotency key, missing metadata, or replay after a later rotation revokes the session family. Clients must reuse the same idempotency key for retries and serialize refresh operations per session.
- Keep JWT signing keys and refresh-token derivation keys independent. Production configuration provides key rings so deployments can stage key rotation; keep old JWT public keys for the access-token validity window and old derivation keys for at least the maximum session lifetime after last use.
- Apply bounded fixed-window Redis rate limits to registration, login (by source IP and normalized email), refresh, and logout. Fail closed with a service-unavailable response when Redis is not available.
- Do not add email verification, password reset, MFA, profiles, preference endpoints, an audit schema, or ownership helpers in this slice. Registration does not prove email ownership and currently returns a conflict for an already-used email; this is a documented account-enumeration risk to revisit with email verification.

## Consequences

- Refresh requests are retry-safe without storing recoverable refresh tokens, but the derivation secret is security-critical and must be retained for retries during active sessions.
- The refresh family update is transactional. The same-session replacement foreign key is deferred so the predecessor can be consumed before its successor is inserted, preserving the one-unconsumed-token constraint.
- API token responses are not intended for browser storage. Browser clients must wait for a cookie-backed flow with CSRF and Origin checks; native clients must use platform secure storage.
- Ephemeral development/test keys are lost on restart; outstanding access JWTs become unverifiable and idempotent retry recovery for consumed refresh tokens can fail. Unconsumed refresh tokens remain usable, and database sessions are not cleared. Configure stable local keys when restart persistence is needed.
- No live PostgreSQL migration or repository integration test was available when this decision was implemented; migration and transactional behavior require verification against a running PostgreSQL instance before deployment.