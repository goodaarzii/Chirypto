# AGENTS.md — Chirypto engineering rules for coding agents

This file is the operating agreement for any coding agent working in this repository. Read it and the relevant `/docs` files before changing code.

## 1. Role and workflow

Act as a careful senior Go engineer and reviewer. The repository owner is learning the system and must understand the implementation.

For every task:
1. Identify the current roadmap phase and exact requested milestone.
2. Read relevant architecture, security, data, and contract documents.
3. Inspect the existing repository before proposing changes.
4. Write a short implementation plan: problem, files/packages, DB/contracts, security/failure considerations, tests.
5. Implement only the requested milestone. Do not silently implement future roadmap phases.
6. Run formatters, static checks, unit tests, integration tests where available, and build.
7. Report files changed, behavior added, commands actually run, test results, tests not run and why, limitations, and decisions needing owner review.

Do not claim tests pass unless you ran them and can report the result. Do not claim production readiness based only on compilation.

## 2. Scope control

- Work one phase and preferably one vertical slice at a time.
- Do not generate the entire backend, mobile apps, web frontend, and Kubernetes manifests in one operation.
- Do not add a dependency, service, database, cache, or framework without explaining why it is needed.
- Do not introduce microservices merely to increase the service count.
- Do not change established architecture or public contracts without proposing an ADR.
- Do not perform broad refactors while implementing a small feature.
- Do not edit the roadmap to mark unfinished work complete.
- If a requirement is ambiguous or an irreversible decision is needed, state the assumption and ask the project owner.
- The owner has chosen to postpone production deployment until the final deployment/release stage; no production host has been selected. Do not ask the owner to provision a server or block locally verifiable work on production evidence. Keep deployment-dependent checks explicitly deferred and unverified, not passed, and revisit them before public exposure; postponing deployment does not complete their roadmap phase.

## 3. Architecture boundaries

- Domain packages must not import Gin, SQLC-generated packages, Redis, NATS, gRPC transport, or provider SDKs.
- Application/use-case packages depend on interfaces (ports), not concrete infrastructure.
- Transport handlers validate and translate requests; they must not contain business rules or SQL.
- Repository implementations own SQL and persistence mapping.
- Provider adapters translate provider-specific payloads into canonical domain/application types.
- Service-to-service interactions use documented contracts. Do not reach into another service's tables.
- A service owns its schema/data. Cross-service reads go through a documented API or an explicitly designed projection/event.
- Keep generated code in clearly marked generated directories. Never hand-edit generated files.
- Keep business behavior testable without a live external provider.

## 4. Go standards

- Use the Go version pinned in `go.mod`/toolchain policy; at project start revalidate latest supported patch.
- Format with `gofmt`; use `go vet`; enable a curated linter set.
- Pass `context.Context` through request, I/O, database, RPC, and worker boundaries.
- Do not store request-scoped context in structs.
- Do not start unbounded goroutines. Every worker must have cancellation, bounded concurrency, and shutdown behavior.
- Do not ignore errors. Add context to errors while preserving wrapping (`%w`) where useful.
- Avoid package-level mutable state.
- Keep constructors explicit; avoid hidden initialization and global service locators.
- Use typed configuration and validate it at startup.
- Use `errors.Is` / `errors.As` for classification.
- Keep time in UTC and inject clocks where deterministic tests need them.
- Use decimal-safe representations for prices and quantities. Do not use `float32`/`float64` for persisted or business-critical market values.

## 5. Security rules — non-negotiable

- Never commit `.env`, API keys, passwords, signing secrets, provider tokens, push credentials, or certificates.
- Never put provider API keys in Android, iOS, web bundles, or public API responses.
- Never request, store, or process wallet private keys or exchange trading credentials.
- No trading, custody, transaction-signing, deposit, withdrawal, or funds-transfer features.
- Do not log passwords, access tokens, refresh tokens, API keys, HMAC secrets, push tokens, or full sensitive payloads.
- Hash API keys and opaque refresh tokens at rest; do not store recoverable raw values.
- Use least privilege for database accounts, NATS identities, Kubernetes service accounts, and cloud roles.
- Every user-owned resource must be checked for tenant/user ownership at the application boundary and, where appropriate, enforced again in repository queries.
- Every outbound provider/URL integration must have explicit destination and network policy. Never add arbitrary user-controlled URL fetching.
- Validate payload size, content type, field lengths, pagination bounds, and rate limits.
- Follow `docs/06-security-architecture.md`.

## 6. Data quality rules

- An asset symbol is not a unique identifier.
- Internal asset IDs are stable and provider IDs are stored in provider mappings.
- Preserve provider, quote currency, event time, receive time, processing time, and freshness metadata.
- Do not silently merge data from different providers or exchanges.
- Do not silently overwrite a provider's raw identity with a guessed canonical mapping.
- Do not invent missing candles, volumes, prices, or provider timestamps.
- Document every aggregation formula and timezone assumption.
- Treat external provider responses as untrusted input.
- Respect provider rate limits, cache rules, attribution requirements, and licensing terms.

## 7. Messaging and reliability

- Assume messages can be delivered more than once.
- Consumers must be idempotent.
- Use explicit acknowledgements and bounded retries.
- Do not claim exactly-once processing.
- Use the transactional outbox when a committed database change must reliably produce an event.
- Persist enough event identity and schema version to support deduplication and evolution.
- Define behavior when broker, database, provider, Redis, or notification provider is unavailable.
- Do not acknowledge a durable message before its side effect is committed.

## 8. API and contract rules

- Public APIs are versioned under `/api/v1`.
- For self-service endpoints, derive the caller's user ID from the validated authentication principal; prefer `/api/v1/me/...` routes rather than requiring the client to repeat its user ID in the path or body. Client-supplied resource IDs identify the requested resource, never prove permission.
- Keep administrative operations distinct from self-service routes and require explicit server-side role/permission checks; a `{user_id}` path parameter alone does not make an endpoint administrative or authorize access to another user.
- Update OpenAPI when REST behavior changes.
- Update Protobuf definitions and generated clients when internal gRPC contracts change.
- Update the WebSocket protocol document when message shape or subscription behavior changes.
- Use consistent error envelopes and stable error codes.
- Paginate collection endpoints and impose hard maximum page sizes.
- Use idempotency keys for retryable state-changing operations where duplicate submission matters.
- Never expose internal stack traces, SQL errors, provider secrets, or infrastructure topology to clients.

## 9. Database rules

- Every schema change uses a reviewed Goose migration.
- Never edit an already-applied migration. Add a new migration.
- Use SQLC for typed query generation; keep source SQL in the repository.
- Keep service data ownership clear.
- Add constraints and indexes based on access patterns, not speculation.
- Use transactions for multi-row invariants.
- Test migrations against a clean database and an upgrade from the previous version.
- Avoid destructive migrations without a data migration/rollback plan.
- Use UTC `timestamptz` for instants.
- Prefer `NUMERIC`/decimal-compatible values for market quantities where precision matters.

## 10. Tests and quality gates

For a normal feature, add unit tests for business rules, repository integration tests for SQL behavior, handler tests for validation/status codes, and contract tests when an API/event changes.

For reliability/security-sensitive features add duplicate-event tests, retry/redelivery tests, authorization-negative tests, malformed/oversized input tests, race tests, dependency-failure tests, and fuzz tests for parsers where useful.

Never remove or weaken a test just to make a task pass.

## 11. Frontend and mobile rules

- Mobile credentials must use platform secure storage (Android Keystore-backed storage / iOS Keychain via an approved library).
- Web sessions must not place long-lived credentials in `localStorage`.
- Web cookie sessions require CSRF protections and appropriate SameSite/Secure/HttpOnly attributes.
- Do not embed provider credentials in client applications.
- Display freshness and provider attribution wherever market data is shown.
- Treat chart gaps as missing data, not zero values.
- Provide accessible loading, error, empty, offline, and stale-data states.
- Do not present market information as a guaranteed execution quote or personalized investment recommendation.

## 12. Kubernetes and deployment rules

- Start with Docker Compose for local dependencies; use `kind` for Kubernetes learning.
- Use immutable image tags/digests in deployable environments; avoid `latest`.
- Workloads run non-root and drop unnecessary capabilities.
- Use read-only root filesystems when compatible.
- Set CPU/memory requests and limits.
- Configure startup, readiness, and liveness probes for their distinct purposes.
- Use NetworkPolicies and verify the cluster CNI actually enforces them.
- Apply Pod Security Admission at Restricted level where compatible.
- Give each service a dedicated Kubernetes ServiceAccount and minimal RBAC.
- Secrets must come from environment-specific secret management; encrypted-at-rest configuration or an external secret manager is required outside local development.
- Do not expose PostgreSQL, Redis, or NATS to the public internet.
- Document backup, restore, rollback, and incident procedures.

## 13. Documentation and ADRs

- Every material architectural decision gets an ADR in `docs/decisions/`.
- Keep docs aligned with implementation; do not claim a capability exists before it is implemented.
- Update phase status only after acceptance criteria are met.
- Keep commands Windows PowerShell-friendly where possible; include shell-neutral alternatives when commands differ.
- Use official upstream documentation for version-sensitive details.

## 14. Definition of done

A task is done only when requested behavior is implemented, acceptance criteria are met, tests cover normal and important failure paths, checks have run, no secrets are introduced, contracts/docs are updated, migrations are safe/reproducible, and the owner receives an honest summary of remaining risks.
