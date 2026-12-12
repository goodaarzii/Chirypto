# ADR 0001: User and session storage

- Status: Accepted for the initial Phase 5 schema milestone
- Date: 2026-12-12

## Context

The Public API needs a user-owned identity schema that can support password authentication, device sessions, refresh-token rotation, replay detection, and later ownership checks. The repository has no existing application tables or authentication implementation. Email delivery and account verification are not yet in scope.

## Decision

- Store users, sessions, and refresh-token history in the Public API-owned `app_db`.
- Use application-generated UUIDs so migrations require no database extensions.
- Use email as the initial sign-in identifier. Enforce case-insensitive uniqueness in PostgreSQL while preserving the submitted casing; the application must trim and canonicalize email values when registration and login are implemented.
- Store the complete versioned password-hash encoding in `users.password_hash`; password algorithm and parameters will be selected in the password-hashing milestone.
- Represent each device/session family with one `sessions` row. Store every refresh-token generation in `refresh_tokens`, with only a SHA-256 digest (32 bytes) persisted. The opaque token itself must be generated with cryptographically secure randomness and must never be logged or stored.
- Retain consumed refresh-token hashes and their replacement links so a later refresh use case can detect replay and revoke the entire session family. Database constraints permit only one unconsumed token per session and prevent replacement links across sessions or multiple predecessors for one token.
- Give each session one absolute expiry and revoke the family by setting `sessions.revoked_at`. More detailed lifetime policy belongs to the access/refresh lifecycle milestone.
- Do not add email-verification state, device fingerprinting, or audit tables in this schema slice; these require their own policies or roadmap tasks.
- Keep user deletion restrictive through foreign keys. A future deletion flow must explicitly define related-data handling and retention rather than silently cascading away session history.

## Consequences

- Session revocation and token-replay handling can be implemented transactionally without persisting bearer credentials.
- Email comparison is case-insensitive at the database uniqueness boundary; application code must apply the same canonicalization consistently.
- This migration is additive, but its Goose `Down` drops identity tables and all their data. Rollback is appropriate only before identity data is relied on or after an explicit backup/data-retention plan; do not roll it back against valuable user data casually.
- No registration, login, access-token, refresh, logout, profile, or authorization behavior is implemented by this schema decision alone.