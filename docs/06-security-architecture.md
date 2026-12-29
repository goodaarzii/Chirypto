# 06 — Security architecture and threat model

## 1. Security objectives

- Preserve confidentiality of user data and secrets.
- Prevent cross-user/resource access.
- Preserve integrity of watchlists, alert rules and market-data records.
- Protect service availability from abuse and accidental load.
- Ensure provider credentials never reach clients.
- Reduce blast radius through least privilege.
- Make security-relevant activity observable.
- Keep the product read-only and outside custody/trading scope.

Use OWASP API Security Top 10 as a review baseline, not a claim of certification.

## 2. Assets to protect

- User password hashes and session records.
- Access/refresh credentials.
- Short-lived WebSocket tickets and their Origin/session binding.
- Provider API keys.
- Notification device tokens and push-provider credentials.
- User preferences, watchlists and alert definitions.
- Internal service credentials and NATS credentials.
- Database backups and event streams.
- Build artifacts, container images and signing identities.
- Audit data and operational dashboards.

## 3. Threat actors and trust boundaries

Threat actors include unauthenticated internet clients, authenticated malicious users, compromised client devices, compromised dependencies, misconfigured services, malicious/buggy providers, and a compromised workload.

Trust boundaries:
1. Untrusted client to public edge.
2. Public API and Realtime Gateway to internal Market Data gRPC.
3. Workload to PostgreSQL/Redis/NATS.
4. Market Data to external provider.
5. Alert Worker to push provider.
6. Build pipeline to image registry and cluster.
7. Operator to deployment/secret-management control plane.

## 4. Authentication

### Password-based identity
- Use a modern password hashing algorithm such as Argon2id with parameters reviewed against current guidance and deployment hardware.
- Store algorithm/version/parameters with the encoded hash so parameters can be upgraded.
- Apply login and registration rate limiting.
- Avoid account-enumeration responses where appropriate.
- Use secure password reset/token workflow if password reset enters scope.
- Require email verification only after an email delivery provider and abuse policy are defined.

### Access and refresh lifecycle
- Short-lived access token.
- Opaque refresh token; generate the initial token with cryptographically secure randomness and store only a cryptographic hash.
- Rotate refresh token on every use. The Public API uses a UUID v4 idempotency key and the ADR 0002 HMAC-SHA-256 derivation for retry-safe successors; persist only the successor hash, idempotency-key hash, and derivation-key ID.
- Recover a matching retry only while its successor remains unconsumed; a different key or later replay revokes the affected session/family.
- Revoke on logout, explicit session deletion, password reset and relevant security events.
- Include key ID and asymmetric signing-key rotation plan if JWT is used.
- Validate issuer, audience, expiry, signature and permitted scopes.
- Never log credential values.

### Browser
Use the Secure, HttpOnly, SameSite browser refresh cookie and synchronizer-CSRF/strict-Origin contract in [ADR 0031](decisions/0031-browser-cookie-session-and-csrf.md); never persist access, refresh, CSRF, or WebSocket-ticket credentials in browser storage. The only persisted browser value is a non-secret UUID v4 refresh-operation idempotency key used to recover uncertain rotations. Browser WebSocket tickets remain short-lived, single-use, and bound to the exact allowed Origin; see [ADR 0025](decisions/0025-realtime-browser-ticket-authentication.md) and [authentication.md](authentication.md).

### Mobile
Use Android Keystore-backed secure storage and iOS Keychain through an approved platform library. Do not place refresh tokens in ordinary preferences, logs, backups or analytics events. The proposed native-client behavior is recorded in [ADR 0005](decisions/0005-client-credential-storage.md); no mobile integration exists yet.

## 5. Authorization

- Deny by default.
- Enforce ownership for each user-owned object.
- Include owner ID in repository predicates, not only in an earlier handler check.
- Use RBAC for administrative functions.
- Avoid trusting client-supplied role, user ID, organization ID or scope.
- Separate user permissions from service-to-service identities.
- Add negative tests for guessed IDs, cross-user watchlist access, alert access and device deletion.
- Do not return different error details where doing so leaks another user's resource existence.

## 6. API controls

- HTTPS only outside local development.
- Rate-limit by IP, user, route and sensitive operation as appropriate.
- Apply body-size limits and strict content-type checks.
- Bound pagination, query ranges, public market reads per derived client IP, unauthenticated WebSocket handshake attempts per derived client IP, asset subscriptions per connection and per authenticated WebSocket user, authenticated WebSocket handshake attempts, active connections and inbound messages per user, and response sizes.
- Set request/read/write/idle timeouts.
- Validate path/query/body values.
- Use CORS allowlists for browser clients; never wildcard credentialed origins.
- Add security headers at the web edge.
- Reject unsupported methods and content types.
- Use idempotency keys for retryable writes.
- Return stable error codes without stack traces.
- Apply request deadlines and cancellation to downstream calls.

## 7. Provider and SSRF considerations

The initial product does not fetch arbitrary user-supplied URLs. Keep it that way.

- Provider base URLs are configured by trusted deployment configuration, not user input.
- Allowlist provider hosts where practical.
- Restrict outbound network access from Market Data to required provider endpoints.
- Validate redirects and DNS/IP resolution if HTTP clients follow redirects.
- Protect against SSRF, DNS rebinding and redirects to internal/link-local/metadata addresses.
- Never accept user-controlled proxy URLs, image URLs or callback URLs without a separate threat model and egress design.
- Set outbound HTTP timeouts, response-size limits and concurrency caps.
- Keep provider keys in secret management and redact them.

## 8. Secrets and cryptography

- Local `.env` is ignored and never committed.
- `.env.example` contains placeholders only.
- Production secrets are injected through a dedicated secret-management mechanism.
- Rotate credentials and define ownership.
- Encrypt traffic with TLS.
- Require mutual TLS for production internal Market Data gRPC clients; issue distinct API and Realtime client certificates and keep private keys in environment-specific secret management.
- Encrypt backups and managed storage at rest using platform capabilities.
- Hash refresh tokens and API keys with a suitable one-way construction; use constant-time comparisons where appropriate.
- Use HMAC-SHA-256 for refresh-token successor derivation only as recorded in ADR 0002; use a separate key per cryptographic purpose. Webhook signature verification still requires separate approval.
- Do not invent custom cryptography.
- Define signing-key storage, key ID, rotation and emergency revocation.

## 9. Database and messaging security

- Separate DB roles per service.
- API cannot write Market Data tables.
- Market Data cannot read user credentials.
- Alert Worker accesses only its owned database and broker subjects required for evaluation.
- Redis uses authentication/ACLs and private networking; the API uses it for market-read IP budgets and rate-limited operations, while Realtime uses it for pre-authentication IP and per-user handshake/inbound-message rate limits, active-connection leases, and bounded, expiring subscription reservations. These controls fail closed when Redis cannot enforce them.
- Apply WebSocket handshake IP limits in the application and at the TLS ingress using trusted source-IP data. The application uses the socket peer by default and accepts forwarded-IP chains only when the direct peer matches explicitly configured trusted-proxy CIDRs; it must not trust arbitrary forwarded-IP headers. Verify production ingress limits and proxy CIDRs before exposure.
- NATS has authentication, authorization, TLS and subject-level permissions.
- NATS clients do not use administrator credentials.
- PostgreSQL, Redis and NATS are not public internet services.
- Backup access is separate from application runtime credentials.

## 10. Kubernetes security

- Dedicated namespace(s) and service accounts.
- Restricted Pod Security Admission where compatible.
- Non-root, no privilege escalation, drop capabilities, seccomp RuntimeDefault.
- Read-only root filesystem when compatible.
- No hostPath/hostNetwork/hostPID unless a reviewed exception exists.
- Resource requests and limits.
- Default-deny ingress/egress NetworkPolicies with explicit DNS, ingress, DB, Redis, NATS and provider egress rules.
- Verify CNI enforcement; a NetworkPolicy object alone is not proof that the cluster enforces policy.
- Least-privilege RBAC and no wildcard verbs/resources without explicit justification.
- Deploy release images by digest; the tag-gated GHCR workflow refuses to overwrite an existing version tag and emits a digest-pinned Helm values artifact.
- Keep image builds behind Go, contract, dependency, and secret gates; scan each candidate digest for high/critical vulnerabilities before version-tag promotion.
- Attach BuildKit SBOM and provenance attestations to release candidates; keylessly sign promoted image digests with GitHub OIDC and verify the exact workflow/tag identity before publishing deployable values. Keep the package-writing `GITHUB_TOKEN` scoped to release jobs rather than storing a registry credential.
- Secrets not committed as plaintext manifests.
- Admission controls and deployment review in later hardening phases.

## 11. Logging, audit and privacy

- Never log passwords, access tokens, refresh tokens, WebSocket tickets, API keys, HMAC secrets or push tokens. Redact `Sec-WebSocket-Protocol` wherever request headers are logged because it can carry a one-time ticket.
- Use structured logs with correlation IDs and service identity.
- Audit changes to credentials, sessions, watchlists, alert rules, administrative settings and provider configuration. Authentication audit events must exclude raw credentials and unnecessary personal data; the initial auth audit records only event type, internal user/session IDs where available, and UTC time.
- Redact or minimize personal data.
- Avoid logging full market provider payloads by default; they may be large and may have retention restrictions.
- Access to audit logs is limited and itself auditable.

## 12. Security test cases

Required negative cases include: missing/expired/invalid token; refresh-token replay; access to another user's resource; role escalation by changing request payload; request body too large; malformed JSON/invalid decimal/extreme time range; rate-limit bypass attempts; spoofed forwarded-IP values from untrusted peers; WebSocket per-IP and per-user handshake, message, active-connection, and subscription budget bypass across connections/replicas; Redis outage during handshake, ticket redemption, message limiting, connection admission, or reservation; ticket replay and Origin mismatch; WebSocket Origin not allowed; too many subscriptions or oversized WebSocket messages; provider redirect to private IP; database account lacks another service's table permissions; NATS identity cannot publish/subscribe outside allowed subjects; container runs as non-root and cannot write to root filesystem; pod cannot reach disallowed namespace/service.

## 13. Security review cadence

- Review threat model before adding a new external integration or data flow.
- Run dependency vulnerability checks in CI.
- Scan container images before release.
- Review permissions when a service gains a new database/broker/API capability.
- Reassess provider terms and external dependency risk periodically.
- Record accepted risks and mitigation owners in an issue or ADR.
