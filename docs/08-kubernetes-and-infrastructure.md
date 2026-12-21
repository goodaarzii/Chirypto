# 08 — Containers, Kubernetes and infrastructure

## 1. Environments

### Local development
- Windows 11 / PowerShell supported for primary development.
- Docker Desktop or compatible Docker Engine.
- Docker Compose for PostgreSQL, Redis, NATS JetStream, and observability dependencies.
- Go services run locally for fast debugging initially.
- Later, all services run as containers in Compose.
- `kind` runs the local Kubernetes cluster.

### Test/preview
- Same container images and Helm chart structure as release.
- Separate namespaces and credentials.
- No production secrets.
- Integration and smoke tests after deployment.

### Production-like
- Managed or hardened Kubernetes cluster.
- TLS ingress.
- External secret manager or approved encrypted secret workflow.
- Durable PostgreSQL backups and restore tests.
- Persistent NATS JetStream storage and documented recovery.
- Monitoring/alerting and rollback process.

## 2. Container strategy

- Multi-stage Docker build.
- Build with pinned Go toolchain and reproducible dependency state (`go.sum`).
- Runtime image contains only the binary and required CA certificates/timezone data.
- Non-root runtime user.
- Read-only root filesystem if application can write only to mounted temporary storage.
- No shell/package manager in runtime image unless justified.
- Explicit `ENTRYPOINT` and signal handling.
- Use immutable image digest in release deployment.
- Generate SBOM and scan final image.

Each service should have a separate build target or command entry point. Query and collector roles may share the Market Data image with explicit command arguments.

## 3. Local Docker Compose

Compose should eventually include:
- PostgreSQL with health check and persistent named volume;
- Redis with authentication for non-trivial environments;
- NATS with JetStream enabled and persistent data volume;
- OpenTelemetry Collector;
- Prometheus;
- Grafana;
- optional test mail catcher for notification development.

Do not expose database, Redis or NATS ports beyond the developer machine. Use development-only credentials in a local ignored `.env`. `.env.example` contains placeholders only.

### Current local Compose baseline

The repository's `compose.yaml` currently starts PostgreSQL `18.7-alpine`, Redis `8.10.3-alpine3.23`, and NATS Server `2.15.3-alpine`. These are exact local-development tags selected on 2026-12-10; they are not production image digests. Recheck upstream patch releases before upgrading them: [PostgreSQL release announcements](https://www.postgresql.org/about/news/), [Redis official image tags](https://hub.docker.com/_/redis/tags), and [NATS release notes](https://docs.nats.io/release-notes).

All three published ports bind to `127.0.0.1`; NATS monitoring port `8222` is not published to the host. Compose health checks cover PostgreSQL readiness, Redis authentication, and NATS with JetStream enabled. The three named volumes persist database, cache, and JetStream data. PostgreSQL's first-start script creates `app_db`, `market_db`, and `alert_db`, each owned by its own non-superuser role. It revokes PostgreSQL's default `PUBLIC` connect/temporary privileges and grants each service role access only to its own database. The bootstrap runs only when PostgreSQL initializes an empty data directory; changing local passwords does not update an already initialized volume.

Services now create OpenTelemetry spans with service identity and HTTP/gRPC trace propagation, but do not export spans. The optional Collector, Prometheus, and Grafana overlay remains deferred until an exporter and its destination are configured; it is not required by the Phase 2 exit criteria.

For local use, copy `.env.example` to the ignored `.env` file and replace every placeholder. Start and inspect dependencies with `task infra:up` and `task infra:status`; run `task infra:check` to test each service-role login through the published PostgreSQL port, cross-database denial, Redis authentication, and authenticated JetStream access with the pinned NATS CLI. The PostgreSQL check uses the Compose PostgreSQL image as a temporary client and keeps passwords out of command arguments and output. `task infra:acceptance` verifies clean initialization twice and dependency restart recovery with an isolated Compose project. It temporarily stops the normal stack if running, removes only the isolated test project's volumes, then restores the normal stack. If a previous acceptance run left test resources behind, the script refuses to remove them. `task infra:down` stops containers but preserves volumes. The destructive reset command is `docker compose down --volumes --remove-orphans` and removes all local dependency data.

Browser WebSocket tickets require the same `CHIRYPTO_BROWSER_ALLOWED_ORIGINS` value on API and Realtime: a comma-separated list of exact origins (for example `https://web.example.com`). Wildcards and paths are rejected; production requires HTTPS origins. In development/test, HTTP is allowed only for loopback origins such as `http://localhost:3000`. If unset or empty, browser ticket issuance and Origin-bearing WebSocket handshakes are disabled; native bearer JWT handshakes are unaffected.

Desktop PostgreSQL clients connect to host `127.0.0.1`, port `5432`, with the database/user pairs `app_db`/`chirypto_app`, `market_db`/`chirypto_market`, or `alert_db`/`chirypto_alert`; use the matching password variable from `.env` and disable TLS only for this local-only connection. `psql` can prompt for the password with `psql "host=127.0.0.1 port=5432 dbname=app_db user=chirypto_app sslmode=disable"`. Redis is available at `127.0.0.1:6379` with `CHIRYPTO_REDIS_PASSWORD`.

For manual JetStream checks, install the [NATS CLI](https://docs.nats.io/using-nats/nats-tools/nats_cli), then create a local context for `nats://localhost:4222` using `CHIRYPTO_NATS_USER` and `CHIRYPTO_NATS_PASSWORD` from `.env`. Avoid putting the password literally in command arguments or shell history. Use `nats server info` and `nats stream ls` to verify the server and list streams; `task infra:check` runs the pinned NATS CLI `v0.5.2` for an authenticated stream-list check. The server monitoring endpoint is intentionally private to the Compose network.

## 4. Kubernetes workload inventory

| Workload | Kind | Scaling concern |
|---|---|---|
| Public API | Deployment + Service | HTTP request load |
| Market Query | Deployment + internal Service | gRPC reads/cache/DB |
| Market Collector | Deployment or CronJob/worker Deployment | provider quotas and scheduled work |
| Realtime Gateway | Deployment + Service | concurrent connections and fan-out |
| Alert Worker | Deployment | JetStream consumer lag |
| PostgreSQL | Prefer managed service; local chart only for learning | durable storage/backup |
| Redis | Managed or internal deployment for local learning | cache and rate limits |
| NATS JetStream | StatefulSet/operator/managed offering depending environment | durable storage and replication |
| Observability | Deployment/StatefulSet as appropriate | telemetry volume |

Not every component needs HPA. A collector is constrained by API quota, not simply CPU. Alert workers can scale by consumer lag and bounded delivery capacity. Realtime gateway scales by connection/memory load.

## 5. Namespaces and isolation

Suggested local namespaces:
- `chirypto-app` — application workloads;
- `chirypto-data` — PostgreSQL/Redis/NATS when self-hosted for learning;
- `chirypto-observability` — telemetry components.

A hosted production topology may use managed databases outside the cluster. Separate dev/test/prod environments rather than relying solely on namespace names.

## 6. Pod baseline

Every application container should:
- set `runAsNonRoot: true`;
- set an explicit non-root UID/GID where practical;
- set `allowPrivilegeEscalation: false`;
- drop all Linux capabilities unless specifically justified;
- use `seccompProfile: RuntimeDefault`;
- use `readOnlyRootFilesystem: true` when compatible;
- mount only required writable paths;
- define resource requests and limits;
- avoid privileged mode and host namespaces;
- use a dedicated service account;
- disable automatic service-account token mounting when the pod does not need Kubernetes API access.

Apply Pod Security Admission `restricted` to application namespaces where compatible. A documented exception must include owner, reason, scope and removal criteria.

## 7. Probes

- **Startup probe:** allows a slow process to initialize before liveness checks begin.
- **Readiness probe:** indicates whether the process can receive its intended traffic.
- **Liveness probe:** detects a process that is stuck and should be restarted.

Do not make liveness fail just because an external provider or optional cache is unavailable. Otherwise a provider outage can create restart loops. Readiness should reflect dependencies required for the specific service to operate correctly.

## 8. NetworkPolicies

Start with default-deny ingress and egress in application namespaces, then allow only required paths:
- ingress controller to Public API;
- ingress controller to Realtime Gateway;
- API to Market Query gRPC;
- Alert Worker to Market Data gRPC with a dedicated mutual-TLS identity for provider-attributed daily candle references;
- service workloads to NATS;
- API/Market Data/Alert Worker to their own DB roles/endpoints;
- API and Realtime to Redis with service-specific credentials and key-prefix permissions;
- required DNS;
- Market Collector to approved external provider egress;
- Alert Worker to approved push-provider egress;
- telemetry exporters to the collector.

NetworkPolicy enforcement depends on a CNI plugin that supports it. Verify the chosen `kind` CNI; install a policy-capable CNI such as Calico or Cilium for meaningful local policy exercises. Do not claim network isolation merely because YAML exists.

## 9. RBAC and service accounts

- One Kubernetes ServiceAccount per workload.
- No wildcard permissions.
- No cluster-admin for application workloads.
- If an application does not call the Kubernetes API, disable token mounting.
- CI deploy identity is separate from runtime identities.
- Use least-privilege namespace-scoped permissions.
- Document who can read/update Secrets and Deployments.

## 10. Secrets

Local: `.env` is ignored; local values are non-production; `.env.example` has only names and placeholders.

Kubernetes: never commit plaintext credentials; for local exercises, use ephemeral local secrets and document that base64 is not encryption; hosted environment uses an external secrets manager or encrypted GitOps workflow; rotate credentials and audit access; never print secret values in CI logs.

## 11. Scaling

- API HPA: CPU/memory or suitable request metrics once measured.
- Market Query HPA: CPU/latency/requests, with DB pool limits.
- Collector: fixed low replica count or leader election; provider budget governs scale.
- Realtime: active connections, outgoing messages, memory and CPU; ensure clients reconnect safely.
- Alert Worker: consumer lag and processing latency; use bounded concurrency and idempotent consumers.

Set `PodDisruptionBudget` for workloads where availability during voluntary disruption matters. Rolling updates must preserve readiness and respect connection drain behavior.

## 12. Helm

Chart should expose image repository/tag/digest; replica count; resources; service ports; ingress/WSS configuration; probes; service account/RBAC; pod/container security context; network policies; config references; secret references (not secret values); autoscaling and PDB settings.

Keep environment-specific values in separate values files. Avoid duplicating entire manifests per environment.

## 13. Cluster learning progression

1. Deploy one stateless API service to kind.
2. Add Service and Ingress.
3. Add config/secrets.
4. Add readiness/liveness/startup probes.
5. Add resource requests/limits.
6. Add non-root restricted security context.
7. Add namespace and service account/RBAC.
8. Add NetworkPolicies and verify they block traffic.
9. Deploy NATS and connect one producer/consumer.
10. Deploy worker and test restart/redelivery.
11. Add HPA/PDB.
12. Add Helm packaging.
13. Add CI image build and local-cluster smoke tests.
14. Test rollout and rollback.
15. Perform backup/restore exercises.

## 14. Version policy

At project start, record exact supported patch versions for Go, Kubernetes/kubectl, kind, Docker, Helm, NATS Server/CLI, PostgreSQL, Redis, OpenTelemetry Collector, and frontend/mobile toolchains.

As of 2026-12-10, upstream release pages list Go 1.27.5 and Kubernetes 1.37.4; recheck official support before pinning. Avoid end-of-life Kubernetes branches.
