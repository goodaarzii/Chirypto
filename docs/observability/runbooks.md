# Phase 15 operations runbooks

**Scope:** local/development response guidance based on the current repository. These procedures do not establish production provider access, incident ownership, notification delivery, or provider terms beyond the approved private/local CoinLore use. Confirm any external provider terms and deployment-specific procedures with the owner before broader use.

## Shared safety and diagnosis

- The live provider adapter is `coinlore.v2`, fixed to `https://api.coinlore.net/api/v2/`; the `fixture.v1` provider is synthetic and has a fixed old event timestamp, so its quotes normally classify as stale. CoinLore data remains approved for private/local use only. No account or API key is required; never send or add credentials to logs or source control.
- Polling is disabled by the configuration default, requires a Market Data database, and runs under a PostgreSQL advisory leadership lock with one bounded worker. `.env.example` opts local development into polling. The default cycle interval is five minutes; `CHIRYPTO_MARKETDATA_POLL_INTERVAL` is read at startup and must be between one second and 24 hours. A cycle interval is not a request quota: a cycle may make multiple provider requests.
- Use `task infra:status` to inspect local dependencies and `task marketdata:run` to start the host-run Market Data service after its prerequisites and migrations are ready. Check the Market Data scrape target before interpreting missing metrics. Metrics and breaker state are process-local and reset on restart.
- Useful local signals include `market_ingest_polls_total{provider="coinlore.v2"}`, `market_provider_circuit_state{provider="coinlore.v2"}`, and `market_quote_freshness_observations_total{provider="coinlore.v2"}`. The local Prometheus rules appear at `http://127.0.0.1:9090/alerts`; they have provisional thresholds and do not send notifications.
- Prometheus does not scrape PostgreSQL or Redis directly, and there are no dedicated dependency exporters in this local setup. Use Compose health and service readiness for PostgreSQL/Redis; NATS operation metrics show application-observed operations, not complete broker health. An absent dependency alert is not evidence that the dependency is healthy.
- Service logs intentionally report safe error categories rather than provider response bodies. Use metrics and timestamps for diagnosis; do not enable body logging, record credentials, infer asset identity from symbols, or change data timestamps to make a quote appear fresh.

## Provider outage or repeated provider failures

### Detect and scope

1. Check Prometheus `up{job="chirypto-marketdata"}` first. If it is down, restore the Market Data process or private scrape connectivity before diagnosing the provider.
2. Check whether `CHIRYPTO_MARKETDATA_POLL_ENABLED=true` is set and whether a Market Data instance owns the PostgreSQL advisory lock. Polling is opt-in; zero poll samples alone do not prove an upstream outage.
3. Inspect the provider poll failure series by `provider`, `dataset`, and `outcome`, and check `market_provider_circuit_state`. The dashboard and `ChiryptoMarketProviderPollFailures` / `ChiryptoMarketProviderCircuitOpen` local alerts are diagnostic signals, not proof that every asset or endpoint is affected.
4. Distinguish upstream HTTP/transport failures from local database/leadership failures, invalid provider payloads, and pending or rejected asset mappings. Only explicitly approved mappings are eligible for quote persistence; a successful catalog poll with no approved mappings is not a provider outage.

### Mitigate

1. Check the current official CoinLore API documentation and usage guidance linked from the [provider matrix](../market-data-provider-matrix.md). Confirm whether the problem is provider-wide, a specific HTTP response, or a local network issue. Do not switch to another endpoint, accept redirects, or use an arbitrary URL.
2. Keep the existing retry and circuit safeguards enabled. The adapter retries only transient transport failures and HTTP 408, 429, and 5xx responses, for at most three total attempts per request. Other HTTP errors and invalid content type, oversized or malformed responses are not retried.
3. After three consecutive failed HTTP operations, the adapter-local circuit opens for 30 seconds. It then permits a single half-open recovery probe; a successful response closes the circuit. Do not repeatedly restart the service or manually trigger requests to clear the circuit.
4. If the provider remains unavailable and continued polling is not useful, set `CHIRYPTO_MARKETDATA_POLL_ENABLED=false` in the local environment and restart the Market Data process. This setting is read at startup. Preserve already-persisted quotes and outbox state; do not delete data or reclassify old observations.

### Verify recovery

1. Confirm the provider endpoint is responding within the adapter's configured timeout and that the provider's current usage guidance allows the planned polling cadence.
2. Re-enable polling only after checking the configured cadence and database leadership. Let the next scheduled request act as the circuit's recovery probe; do not create an extra manual request.
3. Confirm the circuit returns to `closed`, successful poll counters advance for the expected dataset, and persisted quote `event_time` advances from the provider's actual snapshot timestamp. A successful catalog poll alone does not demonstrate that approved quote mappings were updated.

## Provider quota or rate-limit response

1. Treat HTTP 429 and provider-supplied `Retry-After` as a request to reduce load. The adapter honors valid delta-seconds or HTTP-date delays up to 30 seconds; a longer valid delay stops retries for that request. Each admitted attempt, including a retry, consumes the shared process-local one-second request budget.
2. Do not force retries, start duplicate Market Data processes to increase throughput, shorten the poll cycle, or bypass the fixed destination and request budget. A poll can make multiple requests, so the five-minute cycle interval is not equivalent to one request every five minutes.
3. If 429s continue, pause polling using `CHIRYPTO_MARKETDATA_POLL_ENABLED=false` and restart the service. Check provider terms/usage guidance and the current operation mix before resuming; if needed, choose a longer `CHIRYPTO_MARKETDATA_POLL_INTERVAL` within its validated one-second-to-24-hour range. The lower bound is a configuration bound, not a recommended provider cadence.
4. After the provider's rate-limit condition clears, resume one leader and observe normal scheduled polling, the provider circuit state, and failure counters. Do not assume a cooldown or service restart resets the provider's own quota window.
5. Escalate a sustained quota conflict to the owner to review permitted use, caching, supported datasets, and polling scope. This adapter does not require an API key; do not request or invent one as a workaround.

## Stale or delayed market data

### Distinguish the two stale indicators

- Quote `freshness` is based on the canonical source `event_time`: fresh through two minutes, delayed through ten minutes, and stale after ten minutes. For CoinLore quotes, this is its `meta.synced_at` snapshot timestamp, not an exchange trade time. `received_at` and `processed_at` do not make an old provider snapshot fresh.
- `is_stale_cache=true` means a read-through cache returned a prior response after a dependency-unavailable error, while that response remained within the two-minute stale-if-error extension. It is separate from the quote's `freshness`; a quote can be stale with `is_stale_cache=false`, and stale-cache fallback ends when its retention window expires.
- The `ChiryptoMarketQuotesStale` alert and freshness counter observe successful `GetQuote` reads and are read-weighted, not a per-asset inventory or proof that all provider data is stale. No series can mean no reads or a down scrape target; it does not mean all data is fresh.

### Triage and response

1. Check the Market Data scrape target, poll-enabled setting, current leader, provider poll success/failure, and circuit state. If polls succeed but quote freshness is stale, compare the actual source event timestamp with receive/process timestamps; the provider may be returning an old snapshot.
2. Check the relevant read response's `freshness`, `event_time`, and `is_stale_cache` fields. For a cached fallback, separately check query dependency health; after the stale-if-error window expires, the service may return an error rather than stale data.
3. Check that the provider-to-canonical mapping is approved and that the expected dataset is polled. Do not approve mappings based only on matching symbols. Daily candle gaps may reflect provider availability or unsupported history; missing candles are not synthesized.
4. If the source remains stale, follow the provider outage or quota procedure. Keep the original timestamps and freshness classifications visible to consumers; do not substitute `received_at`, use synthetic values as live data, or describe a stale quote as an execution quote.
5. For `fixture.v1`, stale classification is expected because the fixture timestamp is fixed. For successful recovery, verify later provider snapshot timestamps and fresh/delayed/stale observations on actual reads; do not treat a zero-observation interval as recovery evidence.

### Escalation and limitations

Escalate persistent provider failures, unexplained timestamp regressions, or repeated quota responses to the service owner with UTC timestamps, bounded metric summaries, provider ID, and dataset. Do not attach API payloads, credentials, user data, or asset/request identifiers to chat or incident records. Provider-console actions and production network/credential procedures are not documented or tested here; production use remains deferred.

## Shared local dependency outage procedure

1. Start with `task infra:status` and the affected service's `GET /health/ready`. Readiness returns a generic `not_ready` response when a configured dependency check fails; `GET /health/live` only confirms that the process is alive and does not prove dependencies are healthy.
2. Check the dependency's Compose health state and bounded local logs. Service logs and command output must not include passwords, full connection URLs, tokens, or provider payloads. Local dependency host ports bind to loopback; do not expose them publicly while troubleshooting.
3. Use `task infra:up` to start/wait for the configured local stack, then `task infra:check` after dependencies report healthy. The latter checks PostgreSQL role separation, Redis authentication, and NATS service permissions; its NATS permission test uses a temporary in-memory stream only when the test stream does not already exist.
4. Do not use `docker compose down --volumes`, `FLUSHALL`, `nats stream purge`, or manual database/table deletion as recovery steps. `task infra:down` stops the local services while preserving their named volumes. Existing local volumes are not backups.
5. After service health returns, verify the affected application readiness and retry a bounded, non-destructive operation. Expect outbox relays or durable consumers to catch up according to their normal retry behavior; do not manually acknowledge, discard, or duplicate pending work.

## PostgreSQL unavailable or unhealthy

### Impact and diagnosis

- PostgreSQL contains the service-owned application, Market Data, and Alert Worker state in separate databases with separate non-superuser roles. It also stores durable outbox records and the Market Data polling leadership lock. The local Compose volume persists this state; it is not a backup.
- API and Alert Worker require PostgreSQL for owned records; Market Data reads, writes, outbox relays, and polling leadership require its Market Data database. A lost leadership session cancels the poll scheduler; it retries lock acquisition after the database recovers.
- Check the PostgreSQL Compose health state, bounded server logs, and affected services' `/health/ready`. A service may fail to start if its initial database connection cannot be established; Market Data can create its pool without an initial ping, but readiness still checks PostgreSQL.
- During a Market Data database outage, a previously cached read may be served with `is_stale_cache=true` only while the cache entry is within the two-minute stale-if-error extension and the read fails with a dependency-unavailable error. Otherwise reads fail; do not infer database recovery from a stale fallback.

### Recovery

1. Check Docker Desktop/container health, disk availability, host port conflicts, and the PostgreSQL error category before restarting anything. Keep port `5432` loopback-bound. Do not change database roles or passwords as an outage shortcut.
2. Start or recover the PostgreSQL container with `task infra:up`; do not delete or recreate its named volume. If the service remains unhealthy, preserve logs and the volume for owner review rather than attempting an unreviewed data-directory repair.
3. Once PostgreSQL is healthy, run `task infra:check` to verify the configured application/Market Data/Alert Worker role logins and cross-database denial. The script keeps passwords out of command arguments and output; do not print or paste the resolved Compose environment.
4. Confirm service readiness, then verify the Market Data poll leader can reacquire its advisory lock. Let normal database transactions and outbox relays resume. Do not manually mark outbox rows published or acknowledge NATS events whose database side effect has not committed.
5. If migrations are explicitly pending, review the migration and database backup/restore procedure before applying them; `task db:migrate` changes schema and is not a generic outage-recovery command.

### Important local-volume caveat

The PostgreSQL bootstrap creates service databases and roles only when the data directory is empty. Editing `.env` does not change credentials already initialized in the existing volume. If local credentials were changed out of sync, stop and follow an owner-reviewed role-specific credential procedure; do not remove the volume to force bootstrap. Production backup, restore, encryption, and failover procedures are not established by this local runbook.

## NATS or JetStream unavailable

### Impact and diagnosis

- Applications use separate NATS service identities and subject ACLs; application processes must not use the operator identity. An established connection retries reconnection indefinitely with a one-second wait; an initial connection failure can prevent service startup. Readiness reports disconnection, and NATS operation metrics record bounded operation/outcome categories.
- Market Data quote events and API alert-rule changes use PostgreSQL outboxes. If the broker is unavailable after the database transaction commits, those records remain pending and retry with bounded exponential delay; delivery is at least once, not exactly once. Consumers may see redeliveries and must remain idempotent.
- Alert Worker and API history consumers use durable JetStream consumers with explicit acknowledgements. A consumer/database failure must not be “fixed” by manually acknowledging or deleting messages; allow the established retry/redelivery path to run after recovery.
- Realtime uses a live NATS subscription for quote updates. It can miss transient live messages while disconnected; after reconnection, read the current quote through Market Data rather than assuming NATS replayed every missed update.
- A healthy NATS process does not prove required stream configuration exists. The quote relay intentionally does not create streams; if the configured stream does not capture `market.quote.updated.v1`, publication fails and PostgreSQL outbox rows remain pending. See [ADR 0009](../decisions/0009-market-quote-outbox-relay.md).

### Recovery

1. Check the NATS Compose health state (including JetStream readiness) and `task infra:status`. The monitoring endpoint is private to the Compose network; do not publish it to the host or internet.
2. Check service-specific connection configuration and the broker's bounded logs. Use the operator identity only for local administration; never replace service credentials with the operator password. Local service identity and subject permissions are documented in [ADR 0033](../decisions/0033-nats-service-identities-and-subject-acls.md).
3. Restore the broker while preserving the `nats_data` volume. Do not delete the volume, purge a stream, recreate durable consumers, or alter stream retention as a generic recovery action.
4. Once NATS is healthy, run `task infra:check` to verify authentication, role boundaries, and broker-enforced publish/subscribe permissions. For manual local inspection, follow the NATS CLI setup in [infrastructure guidance](../08-kubernetes-and-infrastructure.md); keep operator credentials out of command arguments and shell history.
5. Verify service readiness and successful operation metrics. Confirm the required stream and durable consumer configuration without publishing test events into an existing stream; monitor pending outbox work as the normal relay retries. Duplicate delivery remains possible.

For a non-destructive local persistence smoke test, run `task infra:nats:recovery:test`. It provisions a unique temporary file-backed stream and Docker volume, publishes one synthetic message, removes/recreates only its own NATS container with that volume, and verifies the stored sequence/payload. Its host port is loopback-only and cleanup removes the generated container and volume. This does not exercise the Compose broker's service credentials/ACLs, the existing `nats_data` volume, production snapshots/replication, application consumer idempotency, or PostgreSQL outbox reconciliation.

### Persistence limit

The local NATS JetStream store uses a named Compose volume but has no replication or demonstrated backup. The isolated temporary-volume test demonstrates only that one synthetic file-backed message survives container recreation with that volume. Do not claim that a healthy restart proves disaster recovery. Production replication, stream snapshots, and recovery objectives remain separate work.

## Redis unavailable or unhealthy

### Impact and diagnosis

- API and Realtime use authenticated Redis-backed rate limits; browser ticket/CSRF, connection, and subscription controls also depend on Redis. These security-sensitive operations fail closed when Redis cannot enforce them; clients may be denied or receive a dependency error. Do not disable the limiter, bypass ticket checks, or relax ingress throttling to restore availability.
- Market Data uses Redis as a query cache. Cache read errors do not prevent attempting the database read, and cache write errors do not discard a successful database result. Market Data readiness nevertheless checks configured Redis, so `/health/ready` can report not-ready while database-backed reads continue to work.
- A Redis outage is different from a PostgreSQL outage: a cache miss/error does not itself permit stale-if-error fallback. That fallback requires a prior cache value and a dependency-unavailable error from the underlying read.
- Redis has a local authenticated health check and a persistent Compose volume. The volume may contain cache entries and security-control state; persistence does not make it a backup or justify deleting it.

### Recovery

1. Check Redis Compose health and bounded logs. Verify that `.env` contains the expected local Redis password without printing it; `task infra:check` verifies authenticated access without including the password in command arguments/output.
2. Restore Redis while preserving `redis_data`. Do not run `FLUSHALL`, delete keys manually, disable authentication, or expose port `6379` beyond loopback.
3. After Redis health returns, run `task infra:check` and verify API/Realtime readiness. Confirm rate-limited and browser-ticket operations use their normal controls again; do not assume resetting Redis is a safe way to clear a rate limit or session.
4. Allow the Market Data cache to repopulate through normal reads. Watch cache outcomes and database load; a cold cache can increase PostgreSQL reads temporarily. Keep PostgreSQL healthy and do not treat cache rewarming as market-data freshness recovery.

## Application rollback and deployment failure

### Current rollback boundary

The repository now has a tag-gated GHCR release pipeline that produces digest-pinned image values, but no hosted deployment target or deployed release inventory is selected. Compose runs PostgreSQL, Redis, NATS, and observability dependencies; the Go services are also started as host processes through Taskfile tasks. The local kind acceptance command exercises Helm revision rollback with identical image contents, not a production release rollback. Therefore this runbook defines production decision checks, not executable hosted rollout commands.

The repository has 26 current Goose migrations with `Down` sections, but several reverse operations drop tables and their data. A migration having a `Down` section does not demonstrate that an older application is compatible with the new schema or that rolling back preserves data. Do not use `goose down`, `task db:migrate`, a volume reset, or a database restore as a routine application rollback.

### Response and decision sequence

1. Stop promotion of the affected release and record the commit/image identifier, UTC time, service, observed impact, and migration versions. Preserve logs and local data; do not discard uncommitted repository changes while investigating.
2. Check service readiness, dependency health, and the relevant dashboard/alerts to separate an application regression from a PostgreSQL, NATS, Redis, provider, or configuration incident. Apply the corresponding dependency/provider runbook rather than rolling back unrelated state.
3. Before reverting application code, compare the candidate rollback version with every migration already applied to that service database. Roll back the application artifact only when schema compatibility and data behavior are explicitly confirmed. Otherwise prefer a reviewed forward fix or owner-approved recovery plan; do not assume a migration `Down` is safe.
4. If a migration itself failed, preserve the database and migration state for review. Do not manually edit the Goose version table or rerun a partially applied migration without confirming its transaction and recovery behavior.
5. After an approved application rollback or forward fix, verify readiness and one non-destructive representative operation, then inspect outbox/consumer behavior for duplicate or pending work. Record the artifact and schema versions and the verification result without including secrets or payloads.

For local development, stop only the affected host process and use the repository owner's normal version-control review; do not run destructive Git commands to discard work. `task k8s:acceptance` verifies local Helm rollout and rollback plus smoke checks; it does not prove compatibility between different application versions. `task infra:down` stops dependency containers while preserving their named volumes, but it does not roll back application code or schema.

### Production gap

Before public deployment, the owner must select the deployment platform and define artifact retention, rollout/rollback authority, health gates, schema compatibility policy, migration failure handling, data restoration approval, and verification/communications. The release workflow does not deploy to a hosted test or production environment, and no production rollback has been executed or verified. Protected Git tag rules, hosted environment approvals, secret-manager integration, and deployment-specific image-pull access must also be configured and reviewed before exposure.

## Credential rotation

### Shared safeguards

For suspected exposure, start with the [security incident and credential-rotation runbook](../security-runbook.md); do not paste secret values into chat, tickets, shell history, metrics, or logs. Identify all consumers and the issuer, stage replacements only when supported, verify readiness/authorized use, then revoke the old value. Never restore a compromised credential merely to recover availability. Production secret-manager, issuer, and workload rollout steps remain deployment-owned.

### Local Grafana administrator

The Compose service requires `CHIRYPTO_GRAFANA_ADMIN_PASSWORD` in the ignored `.env`. Grafana documents its configured admin password as a first-run value, while `grafana_data` persists the initialized account. If the account is already initialized, changing `.env` alone does not rotate the stored password.

1. If the local Grafana password has been shared outside the ignored `.env`, treat it as exposed. Generate a different strong local password directly in the ignored `.env`; do not share or print it.
2. Change the persistent Grafana admin account through the authenticated loopback UI, or use the official [Grafana CLI password reset](https://grafana.com/docs/grafana/latest/administration/cli/) with `--password-from-stdin` so the value is not in shell history or process arguments. Keep `.env` and the stored account password synchronized.
3. Preserve `grafana_data`; do not delete the volume to force first-run bootstrap. Verify sign-in through `http://127.0.0.1:3001` with the replacement without echoing it, and confirm dashboards/datasource remain provisioned.

### Local application and dependency credentials

- **PostgreSQL:** changing `.env` values does not update roles in an initialized `postgres_data` volume; the bootstrap script only creates roles for an empty data directory. Use an owner-reviewed role-specific password change with the service's least-privilege database role and coordinate the affected service restart. Never solve a mismatch by deleting the volume or using the admin role in an application.
- **Redis:** Compose starts one authenticated Redis identity from `CHIRYPTO_REDIS_PASSWORD`; API and Realtime fail closed when security controls cannot use Redis. Coordinate the new value across the Redis container and consumers, restart them in a planned local maintenance window, preserve `redis_data`, and verify authenticated health plus application readiness. No dual-password transition is configured.
- **NATS:** keep the operator credential distinct from the four service passwords. Update only the intended service identity in `.env`, preserve the subject ACLs in `db/nats/nats.conf`, and coordinate broker/service restarts because configuration is read at startup. Verify with `task infra:check`; do not grant an application the operator identity to bypass an ACL or connection problem.
- **JWT and refresh derivation keys:** follow [authentication key configuration and rotation](../authentication.md#key-configuration-and-rotation). Stage verification/key rings and retain previous key IDs for the documented token/retry lifetimes; do not reuse keys across purposes. In development/test, omitted keys are ephemeral and process restart can invalidate outstanding access JWTs or prevent an idempotent refresh retry.

The existing [security runbook](../security-runbook.md) remains authoritative for incident handling and deployment-specific PostgreSQL, Redis, and NATS rotations. Local Compose checks do not prove production credential rollout or revocation.

## Local PostgreSQL backup and restore

- Start the local PostgreSQL Compose service and ensure the service databases are migrated before creating a backup. Run `task db:backup`; it writes one custom-format dump for each of `app_db`, `market_db`, and `alert_db`, plus `manifest.json` with UTC creation time, file sizes, and SHA-256 checksums. The generated directory is ignored by Git and its ACL is restricted to the current Windows user. The dumps contain application data; store them only in an owner-approved local location, protect access, and remove old copies according to an explicit local retention decision.
- The dump is created through each service's database role with owner/ACL metadata excluded. Database roles are not included in the dump; the local Compose initialization must already have created the matching roles. The restore script checks the manifest and archive, then creates a new database with the service role as owner. It refuses to target a service database and never overwrites an existing database or switches application connection strings.
- Restore one database into a new local target with `scripts\restore-postgres.ps1`; pass the exact generated backup directory printed by `task db:backup`, the source database name, and a new target beginning with `<source>_restore_`. For example, `market_db_restore_review1` is an acceptable target name. If restore fails after target creation, the target may be partial; the script leaves it for inspection and does not automatically drop it. The original source database remains unchanged.
- Run `task db:backup:restore:test` to exercise the actual backup and restore scripts after applying all three repository Goose migration sets in a temporary PostgreSQL 18 container. The test publishes only a random loopback port, uses a tmpfs database directory and synthetic sample rows, verifies restored migration history and data, tests the existing-target refusal, and removes its generated backup directory/container. It does not back up or restore the existing Compose PostgreSQL volume or prove a full-size recovery time.
- These are local development tools, not a scheduled backup service. The dumps are not encrypted or copied offsite, the tool has no retention/pruning job, and no existing developer or production volume has been restored. Do not treat this exercise as an approved RPO/RTO or production backup solution.

## Production and escalation limits

The Compose procedures above are for local development only. Production PostgreSQL failover/restore, NATS replication and stream recovery, Redis topology/failover, secret-manager access, and network/security controls require environment-specific owners and have not been tested. Escalate persistent dependency failures with UTC timestamps, service readiness, bounded health/metric summaries, and sanitized error categories; omit credentials, user data, message bodies, and full connection strings.