# 11 — Full implementation roadmap

This is the project execution plan. The phases are intentionally granular and generally follow their dependencies. Where an overlap is called out below, work may proceed in parallel without treating later milestones as complete.

**Rule:** the coding agent receives one phase or a small vertical slice at a time. Do not give it the entire roadmap as one implementation request.

## Roadmap overview

| Phase | Name | Main outcome |
|---|---|---|
| 0 | Product and architecture decisions | Approved scope, ADRs, provider/legal gate |
| 1 | Repository and toolchain foundation | Reproducible monorepo and developer commands |
| 2 | Local infrastructure | Compose dependencies and health checks |
| 3 | Contracts and CI foundation | OpenAPI, Protobuf, CI quality gates |
| 4 | Go service foundations | Config, logging, lifecycle, health, telemetry |
| 5 | Identity and application security | Auth/session foundations and authorization |
| 6 | Market domain and provider adapter | Canonical assets and one provider fixture/adapter |
| 7 | Ingestion pipeline | Scheduler, quota manager, normalization, outbox |
| 8 | Market query API | Public REST market endpoints and history |
| 9 | Realtime quotes | WSS gateway with bounded subscriptions |
| 10 | Watchlists and preferences | User-owned synchronized state |
| 11 | Alerts and notifications | Durable event-driven alert processing |
| 12 | Web client | Responsive market intelligence experience |
| 13 | Android and iOS clients (deferred) | KMP mobile applications (out of current scope) |
| 14 | Security hardening (next active phase) | Threat-model controls and negative testing |
| 15 | Observability and operations | Dashboards, SLOs, runbooks, recovery |
| 16 | Containerization and Compose E2E | Every backend service runs as a container |
| 17 | Kubernetes baseline | Local kind deployment with Helm |
| 18 | Kubernetes hardening | Network, pod, RBAC and scaling policies |
| 19 | CI/CD and release engineering | Build, scan, publish, deploy, rollback |
| 20 | Performance and resilience | Load, soak, chaos/failure tests |
| 21 | Release candidate | End-to-end acceptance and operational handover |
| 22 | Future expansion | News, on-chain, order book/trades only after review |

**Current direction:** Phase 13 (Android and iOS clients) is intentionally deferred from the current delivery scope; it is not considered complete. The owner has explicitly directed work on Phase 19; that does not mark Phase 14 or any other unfinished phase complete, and this slice does not implement Phase 14 tasks. The owner has also chosen to defer production deployment until the final deployment/release stage; no production host has been selected. Agents should continue locally verifiable work without blocking on production evidence, keep deployment-dependent checks explicitly deferred and unverified (not passed), and revisit them before public exposure.

---

## Phase 0 — Product and architecture decisions

### Goal
Remove ambiguity before code exists.

### Tasks
1. Confirm product name and repository/module path.
2. Confirm initial data sources and whether use is personal/private or shared with other users.
3. Complete provider license/terms review for display, attribution, caching, retention and redistribution.
4. Select initial quote currency (USD first is a reasonable proposal; keep the model extensible).
5. Select initial asset coverage and supported candle intervals.
6. Define freshness labels and initial thresholds.
7. Approve the four service boundaries and database ownership.
8. Approve REST/gRPC/WebSocket/NATS communication.
9. Create ADRs for service topology, persistence ownership, messaging, mobile approach and provider policy.
10. Record non-functional targets and identify which are provisional.

### Deliverables
- Approved product scope.
- Context diagram.
- Service responsibility matrix.
- Provider due-diligence record.
- Initial data dictionary.
- ADRs 0001–0006.

### Exit criteria
- No unresolved question about whether source data can be displayed to intended users.
- Initial product and non-goals are accepted.
- Service ownership and contracts are clear enough to scaffold.

## Phase 1 — Repository and toolchain foundation

### Goal
Create a clean monorepo that works on the owner's Windows/PowerShell environment and in CI.

### Tasks
1. Create repository and `.gitignore`.
2. Add `.editorconfig`.
3. Add `AGENTS.md` and the approved documentation.
4. Create root `go.mod` using the selected module path and current supported Go toolchain.
5. Pin tool versions in a documented toolchain file or Taskfile/tool installer.
6. Create `cmd/` entry-point placeholders for API, Market Data, Realtime Gateway and Alert Worker.
7. Create `internal/platform/` package skeletons.
8. Create bounded-context package skeletons without prematurely implementing domain logic.
9. Add `Taskfile.yml` (or another cross-platform task runner) for common commands.
10. Add `.env.example` containing variable names and placeholders only.
11. Verify `.env`, local certificates, generated binaries and IDE files are ignored.
12. Add a short `CONTRIBUTING.md` explaining branch and test workflow.
13. Confirm `go test ./...` succeeds on the empty skeleton.
14. Confirm `go build` produces all initial service binaries.

### Suggested root structure

```text
chirypto/
  AGENTS.md
  README.md
  go.mod
  go.sum
  Taskfile.yml
  .gitignore
  .editorconfig
  .env.example

  cmd/
    api/
    marketdata/
    realtime/
    alertworker/

  internal/
    app/
      identity/
      preferences/
      watchlist/
      alert/
    market/
      domain/
      application/
      ports/
      adapters/
    realtime/
    alertworker/
    platform/
      config/
      logging/
      postgres/
      redis/
      nats/
      grpc/
      security/
      observability/
      httpserver/

  api/
    openapi/
    proto/
      marketdata/v1/

  db/
    migrations/
      app/
      market/
      alert/
    queries/
      app/
      market/
      alert/

  web/
  mobile/

  deploy/
    compose/
    kind/
    k8s/
  charts/
    chirypto/

  scripts/
  docs/
    02-system-architecture.md
    06-security-architecture.md
    08-kubernetes-and-infrastructure.md
    11-implementation-roadmap.md
```

Do not create every directory with empty packages if it makes the repo noisy. Add packages when the relevant phase starts.

### Exit criteria
- Clean clone builds on Windows and CI.
- No secrets in Git.
- Agent rules and phase boundaries are in place.

## Phase 2 — Local infrastructure

### Goal
Provide deterministic local dependencies.

### Tasks
1. Add Compose for PostgreSQL, Redis and NATS JetStream.
2. Add named volumes and health checks.
3. Keep service ports bound to localhost for local development.
4. Add NATS JetStream config and local CLI instructions.
5. Add database creation and separate service roles.
6. Add a lightweight migration command.
7. Add OTel Collector/Prometheus/Grafana profiles or a later optional Compose overlay.
8. Add startup scripts that work in PowerShell.
9. Document reset/clean-volume commands and make destructive commands explicit.
10. Test service recovery after dependency restart.

### Exit criteria
- One documented command starts dependencies.
- Health checks become healthy.
- Developers can connect using TablePlus/psql and NATS CLI.
- A clean volume can be initialized repeatably.

## Phase 3 — Contracts and CI foundation

### Goal
Establish source-of-truth contracts before handlers and clients grow.

### Tasks
1. Add OpenAPI 3.1 skeleton with common error envelope.
2. Add Protobuf `marketdata.v1` service skeleton.
3. Add Buf configuration and lint/breaking checks.
4. Define event envelope and initial subjects.
5. Define WebSocket message schemas and state machine.
6. Add CI workflow for Go format, vet, unit tests and build.
7. Add SQLC generation check.
8. Add Goose migration validation.
9. Add `govulncheck` and dependency scanning.
10. Add secret scanning.
11. Cache Go modules safely in CI.
12. Record build metadata/version.

### Exit criteria
- CI passes for an empty service skeleton.
- Generated outputs are reproducible.
- Breaking contract changes are detected.

## Phase 4 — Go service foundations

### Goal
Every service starts, validates configuration, exposes health, logs consistently and shuts down safely.

### Tasks
1. Typed configuration loader with environment-specific defaults.
2. Validate required settings at startup; fail fast with safe errors.
3. No `log.Fatal` inside reusable `run` functions; return errors to `main`.
4. Structured logs using `log/slog` or an approved logger.
5. Common request ID and correlation ID middleware.
6. HTTP server with read-header, read, write and idle timeouts.
7. gRPC server with deadlines and graceful stop.
8. DB connection pool configuration and health.
9. Redis/NATS client constructors with bounded connect/reconnect.
10. Startup, liveness and readiness probes.
11. Signal handling and bounded graceful shutdown.
12. OpenTelemetry resource identity and trace propagation.
13. Consistent error mapping.
14. Add tests for invalid config, shutdown and dependency failure.

### Exit criteria
- All service processes start and stop predictably.
- Readiness reflects required dependencies.
- No panics or process exits hidden inside library packages.

## Phase 5 — Identity and application security

### Goal
Implement a secure baseline for user-owned data before watchlists and alerts.

### Tasks
1. Design user/session schema and migrations.
2. Implement password hashing with a modern memory-hard algorithm and versioned parameters.
3. Registration and login use cases.
4. Short-lived access credential validation.
5. Opaque refresh token issuance, hashed storage and rotation.
6. Reuse detection and session-family revocation.
7. Logout and per-device session revocation.
8. User profile and preference endpoint.
9. Authorization middleware and ownership helpers.
10. Browser cookie/CSRF design; mobile bearer/session handling.
11. Login/register rate limits and body-size bounds.
12. Audit security-relevant actions.
13. Add negative authorization tests.
14. Threat-model password reset/email verification before adding them.

### Exit criteria
- Auth and refresh lifecycle tests pass.
- Cross-user resource access tests fail safely.
- Tokens are never logged or stored raw.
- Web and mobile credential storage designs are documented.

**Status (2026-12-14): Complete against these exit criteria.** Authentication lifecycle tests and PostgreSQL repository integration tests pass; cross-user profile, preference, and session access is denied at the application/repository boundaries; refresh tokens are hash-only in PostgreSQL; and client-storage designs plus recovery/verification threat models are documented. Browser/mobile integrations and recovery endpoints are deliberately deferred until their client, provider, and abuse-policy decisions are approved.

## Phase 6 — Market domain and provider adapter

### Goal
Create provider-neutral asset and quote models with one approved data source or fixture-backed adapter.

### Tasks
1. Define canonical asset, quote, candle and provider domain types.
2. Define provider capability interface.
3. Create market DB migrations.
4. Create SQLC queries and repository ports.
5. Create one provider adapter from an approved contract.
6. Store provider-to-canonical asset mappings.
7. Build fixture-based adapter tests.
8. Implement decimal/timestamp parsing.
9. Implement asset mapping review/unresolved state.
10. Implement freshness classifier and quality checks.
11. Document source attribution and provider usage in the provider matrix.
12. Expose a development-only fixture provider for deterministic tests.

### Exit criteria
- The same canonical domain can accept provider fixtures and the approved live adapter.
- Duplicate symbols do not merge assets.
- Invalid data is rejected/quarantined with metrics.
- No provider-specific model leaks into public API types.

**Status (2026-12-14): Complete for the private/local CoinLore adapter.** Canonical asset/quote/candle and provider contracts, exact decimal and UTC timestamp validation, explicit mapping review states, freshness/quality checks, the Market Data catalog migration and SQLC repository, fixture adapter/tests, development-only synthetic endpoint, and CoinLore v2 adapter/tests are implemented. CoinLore support is limited to USD price snapshots and daily USD OHLCV (latest 365 days); its `meta.synced_at` is the snapshot time, not a trade timestamp. Private/local use was confirmed and the required attribution is recorded. Broader display/redistribution rights have not been approved; review current terms before exposing the data to other users. Persistent ingestion, shared quota management, durable caching/quarantine/exported metrics, and public market APIs remain future phases.

## Phase 7 — Ingestion pipeline

### Goal
Collect, normalize, persist and publish market data with quota control.

### Tasks
1. Provider-specific HTTP client with timeouts and response size limits.
2. Central quota/rate budget.
3. Bounded scheduler and job queue.
4. Ensure only intended collector leader executes a scheduled poll.
5. Batch and coalesce quote requests.
6. Retry transient errors with jitter and Retry-After.
7. Circuit breaker and provider health state.
8. Ingest global overview and selected asset quotes.
9. Persist latest quote snapshots transactionally.
10. Persist outbox events in the same transaction.
11. Outbox publisher to NATS JetStream.
12. Deduplicate observations and reject older updates under source policy.
13. Persist supported candles and backfill gaps.
14. Add retention and cleanup jobs.
15. Add ingestion metrics and provider dashboards.

### Exit criteria
- One provider can be polled within its approved budget.
- Provider errors do not crash the collector.
- Outbox events survive broker downtime.
- Duplicate/out-of-order observations do not corrupt the latest snapshot.

**Current progress (2026-12-16):** Shared request pacing, bounded scheduling, quote normalization/persistence, the transactional quote outbox, JetStream relay, a tested quote-collection use case, opt-in runtime polling guarded by a PostgreSQL session advisory lock, and bounded CoinLore retries for transient GET failures are implemented. Retries use per-attempt quota admission, jittered exponential delays, and bounded `Retry-After` handling; review proposed ADR 0011. The CoinLore adapter has a process-local circuit breaker that opens after three failed provider operations and admits one recovery probe after a 30-second cooldown; its state is now exported alongside bounded-cardinality ingestion, quality, outbox, and retention metrics from a separate Prometheus listener. A sample Grafana dashboard and restricted-listener deployment notes are in `docs/observability/`; see proposed ADR 0015. The collector records new provider identities as pending review and requests quotes only for explicitly approved mappings. The same opt-in runtime persists approved USD daily candles with provider asset IDs and atomically advances a UTC coverage cursor; backfill is bounded to CoinLore's supported 364 complete UTC-day window, and missing daily opens inside known covered ranges are retried on later daily requests. At most ten mappings are processed per poll and failed requests become eligible after five minutes; review proposed ADR 0013 for the cursor/gap policy. A separate bounded daily retention worker deletes candle rows older than 365 days and successfully published outbox rows older than 30 days, preserving backfill cursors and unpublished events; see ADR 0014. Candle persistence does not yet publish candle events. Polling remains disabled by default and CoinLore remains private/local only; review ADR 0010 before enabling multi-instance polling beyond local development. A deterministic provider integration test exercises quote/candle collection, PostgreSQL persistence, and JetStream publication/acknowledgement; it passed against a disposable database migrated from `20261216210000` through `20261216220000`. The test also verified recovery after a closed database-pool failure and a missing-stream publish failure by reconnecting and temporarily provisioning a stream. Actual CoinLore polling and full PostgreSQL/NATS server-stop recovery have not been tested; permanent stream provisioning remains external under ADR 0009. Provider health remains process-local, ADRs 0009–0013 and 0015 and broader provider data-use rights require owner review, and Phase 7 is not complete.

**Intermediate verification update (2026-12-17):** CoinLore catalog ingestion skips and exports quality rejections for individually invalid records; collection accepts at most 20,000 valid records, and provider mappings are discovered in transactional batches of 1,000. Repeat discovery advances `last_seen_at` monotonically without changing reviewed status or provider labels. A clean disposable PostgreSQL database was migrated through `20261216220000`; Market Data repository and leader-election integration tests passed against local PostgreSQL and JetStream, covering catalog discovery, persistence, relay acknowledgement, and database/broker failure recovery. The opt-in live CoinLore collector integration test fetched and persisted 14,787 catalog identities as pending review; it made no quote requests because no mappings were approved. At this intermediate checkpoint, live runtime quote/candle polling, full PostgreSQL/NATS server-stop recovery, and ADR reviews remained open; the final validations and owner decisions follow below.

**Phase 7 completion (2026-12-17): Complete for private/local CoinLore ingestion.** The actual opt-in runtime completed a live CoinLore test with a temporary BTC approval: one USD quote and 363 daily USD candles were stored, and JetStream acknowledged the quote event; test market rows were removed and the mapping restored to `pending_review`. PostgreSQL container stop/start was verified end-to-end: readiness returned `503` during the outage, then `200`, and leadership/polling resumed. With the Market Data process kept running, stopping NATS made readiness return `503`; the relay retained its pending event, then after NATS restarted readiness returned to `200` and JetStream acknowledged the event. The synthetic outbox row and temporary stream were removed after verification. The owner accepted ADRs 0009–0013 and 0015 and confirmed private/local CoinLore use. Polling remains disabled by default, mappings require explicit review, and deployments must provision a permanent JetStream stream.

## Phase 8 — Market query API

### Goal
Expose useful market information through stable public REST endpoints.

### Tasks
1. Implement Market Data gRPC query server.
2. Implement Public API gRPC client with deadlines.
3. Add overview, asset listing, search and asset details.
4. Add latest quote and source/freshness metadata.
5. Add historical candle API with supported intervals/time range bounds.
6. Add gainers/losers with documented windows and calculations.
7. Add pagination and maximum page limits.
8. Add Redis caching with cache key versioning and TTL.
9. Add stale-cache behavior and explicit freshness.
10. Add OpenAPI schema and contract tests.
11. Add repository and handler integration tests.
12. Add read API metrics and query plans for hot SQL.

### Exit criteria
- Web/mobile clients can browse the core market.
- All responses have source and freshness where relevant.
- Provider outages return documented degraded responses.

## Phase 9 — Realtime quote gateway

### Goal
Deliver normal quote updates without pretending to provide tick-level trading feeds.

### Tasks
1. Build WSS server and handshake authentication.
2. Origin allowlist and one-time browser-ticket handoff (implemented; see [ADR 0025](decisions/0025-realtime-browser-ticket-authentication.md)).
3. Subscription and unsubscribe protocol.
4. Validate canonical asset IDs and quote currencies.
5. Enforce max subscriptions per connection/user (implemented: 100 active asset entries per user across replicas; see [ADR 0022](decisions/0022-realtime-per-user-subscription-budget.md)); bound simultaneous authenticated connections to five per user across replicas (see [ADR 0027](decisions/0027-realtime-active-connection-limit.md)).
6. Add heartbeat, idle timeout and write deadlines.
7. Add bounded outbound queues and slow-client disconnect.
8. Consume quote events from NATS using per-gateway broadcast semantics.
9. Add reconnect/re-authentication policy (documented in [the WebSocket protocol](websocket-protocol.md)).
10. Add client snapshot recovery requirements.
11. Add WebSocket metrics and trace correlation.
12. Add integration tests for duplicate events, slow client and gateway restart.

### Exit criteria
- Authenticated client can subscribe to a bounded asset list.
- Quote updates carry source/freshness metadata.
- Gateway memory remains bounded for slow clients.
- Clients recover with REST snapshot after reconnect.

**Phase 9 completion (2026-12-20): Complete for the Realtime Gateway scope.** All listed milestones and exit criteria are implemented, including browser ticket authentication, bounded cross-replica subscriptions and connections, quote fan-out, heartbeat, metrics/log correlation, and reconnect recovery. Duplicate-event, slow-client, restart/reconnect, live NATS-to-WebSocket delivery, and Redis admission behavior have been verified. Invalid/unauthenticated handshake IP throttling remains the TLS ingress's responsibility and must be configured before public exposure; the gateway does not trust forwarded-IP headers without a reviewed trusted-proxy contract.

## Phase 10 — Watchlists and preferences

### Goal
Create useful personalized market views.

### Tasks
1. Add watchlist and item migrations.
2. Implement owner-scoped repositories.
3. Create/rename/delete watchlists.
4. Add/remove/reorder assets.
5. Enforce list/item limits and uniqueness.
6. Add preference endpoints (default quote currency, display preferences, notification choices).
7. Add audit events as appropriate.
8. Add integration tests for cross-user access.
9. Add sync behavior across clients.

### Exit criteria
- Multiple clients see consistent watchlist state.
- Authorization is enforced in API and data access.
- Limits and duplicate behavior are deterministic.

**Phase 10 implementation (2026-12-20): Delivered; acceptance verification pending.** Durable owner-scoped watchlists, REST snapshot synchronization, typed preferences, and value-free transactional audit events are implemented with unit and handler coverage. The PostgreSQL integration tests and clean/upgrade migration execution still need to run against a disposable app database; `CHIRYPTO_TEST_DATABASE_URL` was not configured in the implementation environment.

## Phase 11 — Alerts and notifications

### Goal
Implement durable event-driven price alert evaluation.

### Tasks
1. Define alert rule types and exact evaluation semantics.
2. Add API-owned alert schema and CRUD endpoints.
3. Write alert-rule change events through API outbox.
4. Add Alert Worker projection schema.
5. Consume alert-rule and market quote events durably.
6. Implement consumer deduplication.
7. Implement price-above/below evaluation.
8. Implement percentage-change evaluation using supported reference data.
9. Add cooldown and duplicate-trigger prevention.
10. Persist trigger before attempting notification.
11. Add notification outbox/delivery attempts.
12. Add retry and dead-letter policy.
13. Add push provider adapter (FCM/APNs) only after credentials and app setup.
14. Add trigger history and notification state API.
15. Add end-to-end tests for worker restart and duplicate events.

### Exit criteria
- An alert is triggered once per defined condition window despite duplicate delivery.
- Worker restarts do not lose durable events.
- Notification provider failure does not block market ingestion.
- User can inspect trigger/delivery status.

## Phase 12 — Web client

### Sequencing note

Begin the web client when roughly 60% of the planned API scope is implemented and the core contracts are stable enough to support real client work. This is a planning checkpoint, not a precise metric or a phase exit criterion; web and backend work can continue in parallel. Mobile remains a later phase.

Self-service watchlist and preference routes derive the caller from the validated token. Before frontend profile or session flows consume the API, resolve the remaining self-service identity contract described in [ADR 0006](decisions/0006-self-service-api-identity.md); this does not block unrelated frontend setup or public market-data screens.

### Goal
Deliver a polished responsive web market terminal.

### Tasks
1. Create React + TypeScript app.
2. Establish lint, formatting, test and build tooling.
3. Generate or hand-author typed API client from OpenAPI.
4. Implement secure browser session flow.
5. Market overview and asset table.
6. Asset detail, chart and freshness display.
7. Search, filters, sort and pagination.
8. WebSocket quote subscription with reconnect/snapshot.
9. Watchlists and preferences.
10. Alert CRUD and trigger history.
11. Loading, error, empty, offline and stale states.
12. Accessibility and keyboard support.
13. Browser security headers, CORS and CSRF integration tests.
14. Playwright end-to-end tests.

### Exit criteria
- Core journeys work against the real backend.
- Long-lived credentials are not stored in localStorage.
- Market freshness/source is visible.
- E2E tests cover important success and failure states.

## Phase 13 — Android and iOS clients (deferred)

**Status:** Intentionally deferred by the project owner. Android and iOS clients are out of the current delivery scope; the phase exit criteria below have not been met. This phase may be resumed later and is not a prerequisite for proceeding with Phase 14.

### Goal
Build shared mobile capabilities with Kotlin Multiplatform and Compose Multiplatform while retaining native platform integration.

### Tasks
1. Create KMP project and validate Android build.
2. Add iOS target and confirm Xcode/macOS build requirements.
3. Define shared domain and API models.
4. Add shared networking and serialization.
5. Add secure token storage abstractions with Android/iOS implementations.
6. Implement authentication/session refresh.
7. Implement market overview and asset pages.
8. Add chart presentation and data-gap handling.
9. Add WebSocket client lifecycle and snapshot recovery.
10. Add watchlists and preferences.
11. Add alert management.
12. Integrate FCM/APNs push when Phase 11 is ready.
13. Add platform-specific lifecycle/background behavior.
14. Add offline/stale UI states and accessibility.
15. Add Android and iOS UI/integration tests.

### Exit criteria
- Android builds and runs independently.
- iOS builds on a macOS/Xcode environment.
- Secrets use platform secure storage.
- Shared code has explicit platform boundaries.
- Both platforms use the same API and event semantics.

## Phase 14 — Security hardening (next active phase)

### Goal
Validate the threat model against the actual running application, starting with the implemented backend and web client. Mobile-specific client review is deferred until Phase 13 is resumed.

### Tasks
1. Run OWASP API risk review.
2. Audit all owner-scoped endpoints.
3. Review authentication/refresh lifecycle.
4. Verify rate limits and resource budgets.
5. Verify CORS/CSRF/Origin policies.
6. Test request body and WebSocket size limits.
7. Test provider outbound URL/redirect restrictions.
8. Review database roles and grants.
9. Review NATS authentication/subject ACLs/TLS.
10. Scan secrets and repository history.
11. Run dependency vulnerability scan.
12. Scan container images and produce SBOM.
13. Review log/trace redaction.
14. Add security runbooks and credential rotation procedure.
15. Record accepted risks and remediation tasks.

**Deployment timing:** Production-only verification (such as live ingress/TLS, hosted web headers, production database grants, broker policy, and network egress) is deferred until the deployment/release stage. This is a sequencing decision, not a risk acceptance or evidence that these controls pass; record applicable items as open/deferred and return to them before public exposure. Image scanning and SBOM generation require the container image target from Phase 16.

### Exit criteria
- No unresolved critical/high findings without explicit risk acceptance.
- Negative authorization and abuse tests pass.
- Secrets and service identities are scoped.
- Security review is documented.

## Phase 15 — Observability and operations

### Goal
Make the system operable, not just runnable.

### Tasks
1. Add OpenTelemetry traces to all service boundaries.
2. Add metrics for API, providers, freshness, NATS, realtime and alerts.
3. Add OpenTelemetry Collector.
4. Add Prometheus scraping.
5. Build Grafana dashboards.
6. Define initial SLIs/SLOs and error budgets.
7. Add actionable alerts.
8. Create provider outage, quota and stale-data runbooks.
9. Create DB/NATS/Redis outage runbooks.
10. Create deployment rollback and credential rotation runbooks.
11. Define RPO/RTO.
12. Implement and test DB backups and restore.
13. Test NATS stream recovery as appropriate.

### Exit criteria
- A developer can trace a request and event end-to-end.
- Stale data and provider failures are visible.
- Backup restore has been demonstrated.

## Phase 16 — Containerization and Compose end-to-end

### Goal
Build every backend component as a safe, reproducible container.

### Tasks
1. Add multi-stage Dockerfiles.
2. Run as non-root.
3. Use minimal runtime image.
4. Add health checks.
5. Remove build tools from runtime.
6. Add Compose services for all application components.
7. Add startup dependency behavior without depending on Compose ordering alone.
8. Add persistent local volumes.
9. Add local secret/config handling.
10. Run end-to-end scenario using only containers.
11. Scan images and verify runtime user/filesystem.

### Exit criteria
- Clean checkout can build and run the complete backend via documented commands.
- Containers run with least privilege.
- App survives dependency restart according to documented behavior.

### Local acceptance evidence (2026-12-28)
- Local Phase 16 acceptance passed: `task backend:e2e` built and started the backend from fresh isolated Compose volumes, ran NATS stream provisioning and all three migrations, seeded synthetic Market Data, then passed the container-network smoke test through the Public API and Market Data service.
- `go test ./...`, `go vet ./...`, and `task infra:validate` passed. PostgreSQL, Redis, and NATS restarts restored backend readiness without restarting app containers; the documented local persistence checks passed.
- All seven local images ran as UID/GID `65532:65532` with read-only root filesystems and dropped capabilities. Trivy `0.76.2` reported zero findings; CycloneDX `1.7` SBOM generation and component counts are recorded in `docs/security-review-phase-14.md`.
- This evidence is local only. Registry, immutable release image, signing/provenance, production secret, TLS, ingress, and deployment checks remain deferred and unverified.

## Phase 17 — Kubernetes baseline

### Goal
Run the backend on a local Kubernetes cluster.

### Tasks
1. Create `kind` cluster configuration.
2. Build/load images.
3. Create namespaces.
4. Deploy PostgreSQL/Redis/NATS for local learning or connect approved external dependencies.
5. Deploy Public API, Market Query, Collector, Realtime Gateway and Alert Worker.
6. Add Services and Ingress.
7. Configure ConfigMaps/secret references.
8. Add startup/readiness/liveness probes.
9. Add resources.
10. Add Helm chart and environment values.
11. Run smoke tests.
12. Test pod restart and rolling update.

### Exit criteria
- All backend functions run on kind.
- Ingress serves HTTPS/WSS in the documented local setup.
- Workloads recover from ordinary pod restart.

### Local acceptance evidence (2026-12-29)
- `task k8s:lint` passed: the Helm chart linted and rendered successfully.
- `task k8s:up` and `task k8s:smoke` passed against the local `kind-chirypto` cluster: all five backend Deployments and PostgreSQL/Redis/NATS StatefulSets were ready; HTTPS readiness and market API checks passed; unauthenticated WSS was rejected with the expected `401`; authenticated browser login, one-time ticket issuance, WSS upgrade, and session revocation passed. A repeat `task k8s:up` reused the existing runtime Secrets and passed the authenticated smoke again.
- `task k8s:acceptance` passed API pod deletion/recovery and a local image-tag rolling update; authenticated WSS checks passed before and during the alternate image rollout, and the chart image was restored. The local Phase 17 exit criteria are met; production ingress, TLS, secrets, and deployment remain deferred and unverified.

## Phase 18 — Kubernetes hardening

### Goal
Apply and verify cluster/application security controls.

### Tasks
1. Apply Pod Security Admission Restricted to app namespace.
2. Add non-root security contexts.
3. Drop capabilities, prevent privilege escalation, configure seccomp.
4. Use read-only filesystems where possible.
5. Create dedicated ServiceAccounts.
6. Add least-privilege RBAC.
7. Disable service account token mount where not needed.
8. Add default-deny ingress/egress NetworkPolicies.
9. Add explicit required network rules and DNS.
10. Verify policy enforcement with a capable CNI.
11. Add quotas/limits.
12. Add HPA where metrics and workload justify.
13. Add PDB for availability-critical workloads.
14. Add graceful connection drain for realtime.
15. Add image digest and registry scanning.
16. Test denied traffic and privilege boundaries.

### Exit criteria
- Security policies are enforced, not merely present.
- Workloads operate without privileged access.
- Negative network and RBAC tests prove intended restrictions.

### Local acceptance evidence (2026-12-29)
- `task k8s:lint` passed Helm lint and template rendering.
- `task k8s:up` passed against the local Cilium-backed `kind-chirypto` cluster: all application and data workloads became ready, HTTPS/readiness and authenticated WSS checks passed, and the live security test confirmed denied app/data paths, Collector-only approved-provider egress, denied unapproved egress, restricted workload RBAC, and Restricted Pod Security Admission enforcement.
- `task k8s:acceptance` passed API pod recovery and a local image-tag rolling update; `task k8s:smoke` and `task k8s:security:test` passed again after the chart image was restored. The local Phase 18 exit criteria are met; production CNI enforcement, ingress/TLS, secrets, and deployment remain deferred and unverified.
- No HPA is justified without local metrics or a measured scaling basis. The chart renders PDBs only for workloads with configured redundancy; the single-replica local cluster has none. Registry scanning and digest promotion are now implemented in the Phase 19 workflow, but their GHCR execution remains unverified.

## Phase 19 — CI/CD and release engineering

### Goal
Create a repeatable, auditable release path.

### Tasks
1. CI runs format, vet, unit/integration/contract tests.
2. Generate SQLC and API/proto code and fail on drift.
3. Run `govulncheck`, dependency and secret scans.
4. Build multi-architecture images if needed.
5. Generate SBOM.
6. Scan images.
7. Tag immutable versions and record commit/build metadata.
8. Publish images to registry.
9. Deploy to test environment.
10. Run post-deploy smoke tests.
11. Add manual approval for production-like environment.
12. Deploy with Helm.
13. Test rollback to previous image/chart.
14. Keep credentials short-lived and scoped; use workload identity/OIDC where supported.

### Exit criteria
- Release artifact is traceable to a commit.
- Failed tests block promotion.
- Deployment and rollback are repeatable.
- Secrets are not exposed in pipeline logs.

### Implementation evidence (2026-12-30; Phase 19 remains open)
- The GitHub Actions workflow gates GHCR candidate builds on CI and Gitleaks, validates stable release-tag syntax with CI fixtures, runs Go vulnerability analysis with `govulncheck v1.11.0`, builds six multi-architecture images with SBOM/provenance, scans both architecture-specific child digests with Trivy `v0.77.0`, and promotes version tags only after all scans. The promotion job keylessly signs each promoted digest with GitHub OIDC, verifies the exact workflow/tag identity, and publishes digest-pinned Helm values plus the six validated image records. The `v0.1.1` hosted attempt passed CI/Gitleaks and built/scanned five candidates, but the migrator build failed because `go install` cannot cross-compile with `GOBIN` set; promotion, signing, artifact publication, and ephemeral deployment were skipped. The Dockerfile now uses `go build -o`, and the local two-platform migrator Buildx build passed. That run also exposed a `govulncheck v1.1.4` panic under Go 1.27; the pinned scanner is updated to `v1.11.0`, which passed locally with no vulnerabilities. Both fixes still need a new immutable release tag and hosted CI evidence.
- `task k8s:acceptance` passed against local `kind-chirypto`: a Helm upgrade and revision rollback both completed, and authenticated HTTPS/WSS smoke checks passed before and after rollback. This uses identical local image contents and does not verify a hosted deployment or cross-version migration compatibility.
- The active `v*` tag ruleset is configured. A complete GHCR release, signature verification, and hosted release-test execution remain unverified; GHCR package-administration settings also need owner review. Production deployment and its required-reviewer gate remain intentionally deferred; the ephemeral CI cluster is not production evidence.

## Phase 20 — Performance and resilience

### Goal
Prove behavior under realistic load and dependency failure.

### Tasks
1. Build load model from expected API usage and WebSocket connections.
2. Benchmark cached API endpoints.
3. Load-test asset search and candles.
4. Soak-test WebSocket connections.
5. Measure DB pool behavior.
6. Test cache stampede and Redis outage.
7. Test provider latency/429/5xx.
8. Test NATS redelivery and consumer lag.
9. Test worker scaling and duplicate delivery.
10. Test rolling deployment with live WebSocket clients.
11. Test graceful shutdown.
12. Test backup restore and service recovery.
13. Tune only measured bottlenecks.
14. Record before/after results.

### Exit criteria
- No unbounded queue/goroutine/connection growth.
- Capacity baseline and limitations documented.
- Failure modes recover according to the design.

## Phase 21 — Release candidate

### Goal
Demonstrate a coherent, secure, observable, reproducible application.

### Checklist
- product scope implemented;
- provider use rights recorded;
- mobile/web clients complete core journeys;
- API and event contracts documented;
- data freshness visible;
- auth/session lifecycle tested;
- cross-user authorization tests pass;
- retries/idempotency/outbox tested;
- provider outage and broker outage tested;
- security scan reviewed;
- Kubernetes policies verified;
- dashboards and runbooks complete;
- backup restore tested;
- CI/CD release/rollback demonstrated;
- known limitations and operational costs documented.

## Phase 22 — Future expansion

Only after the release candidate is stable: news aggregation; on-chain/DeFi analytics; additional providers; richer indicators; deeper exchange comparison; live trade streams; order-book depth; regional deployment; more advanced event replay and historical analytics.

Each new source or capability requires a data model, licensing review, quota budget, threat-model review and observability plan.
