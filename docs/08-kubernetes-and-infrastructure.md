# 08 — Containers, Kubernetes and infrastructure

## 1. Environments

### Local development
- Windows 11 / PowerShell supported for primary development.
- Docker Desktop or compatible Docker Engine.
- Docker Compose for PostgreSQL, Redis, NATS JetStream, and observability dependencies.
- Go services can run locally for fast debugging.
- The complete backend can also run as containers in Compose for local integration checks.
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

The repository's `compose.yaml` starts PostgreSQL `18.7-alpine`, Redis `8.10.3-alpine3.23`, NATS Server `2.15.3-alpine`, the local OpenTelemetry Collector Contrib `0.167.0`, Prometheus `3.17.0`, and Grafana `13.4.1`. The PostgreSQL, Redis, and NATS tags are exact local-development versions selected on 2026-12-10; they are not production image digests. Recheck upstream patch releases before upgrading them: [PostgreSQL release announcements](https://www.postgresql.org/about/news/), [Redis official image tags](https://hub.docker.com/_/redis/tags), [NATS release notes](https://docs.nats.io/release-notes), [Prometheus releases](https://github.com/prometheus/prometheus/releases), and [Grafana releases](https://github.com/grafana/grafana/releases). The telemetry flow and local validation are documented in the [observability guide](observability/README.md).

PostgreSQL, Redis, and NATS host ports bind to `127.0.0.1`; NATS monitoring port `8222` is not published to the host. Collector OTLP ports `4317`/`4318`, its Prometheus endpoint `8889`, and Prometheus/Grafana UIs `9090`/`3001` are also loopback-bound. Optional `CHIRYPTO_POSTGRES_HOST_PORT`, `CHIRYPTO_REDIS_HOST_PORT`, `CHIRYPTO_NATS_HOST_PORT`, `CHIRYPTO_PROMETHEUS_HOST_PORT`, and `CHIRYPTO_GRAFANA_HOST_PORT` variables override only the host-side ports, preserving loopback binding. Prometheus scrapes only the Collector over the Compose network and retains local samples for at most seven days or 1 GB; this named local volume is not a backup. Grafana's admin password is required through `CHIRYPTO_GRAFANA_ADMIN_PASSWORD` in ignored `.env`; provisioning supplies the Prometheus datasource and local dashboards. Compose health checks cover PostgreSQL readiness, Redis authentication, NATS with JetStream enabled, Collector configuration validation, and Prometheus health. The named volumes persist database, cache, JetStream, Prometheus, and Grafana local data; neither telemetry volume is a backup. PostgreSQL's first-start script creates `app_db`, `market_db`, and `alert_db`, each owned by its own non-superuser role. It revokes PostgreSQL's default `PUBLIC` connect/temporary privileges and grants each service role access only to its own database. The bootstrap runs only when PostgreSQL initializes an empty data directory; changing local passwords does not update an already initialized volume.

The containerized backend uses the root multi-target `Dockerfile` to build separate non-root images for Public API, Market Data, Realtime Gateway, and Alert Worker, plus migration, NATS stream-provisioning, and minimal E2E test images. `task backend:build` builds the images; `task backend:up` starts the four services and dependencies, provisions `CHIRYPTO_EVENTS` using the operator identity, runs the app/market/alert migrations as one-shot jobs, and waits for service readiness. Run `task backend:e2e` to load the synthetic fixture and read the BTC asset and USD quote through the Public API from a container on the Compose network. The app and Realtime host ports bind only to `127.0.0.1`; the other backend listeners remain internal to Compose. Each application container receives only its own database and NATS identity; the shared local Redis URL is limited to the API, Market Data, and Realtime services that require it. Market Data's external polling is disabled in this local container workflow. Use `task backend:status`, `task backend:migrate`, and `task backend:down` to inspect, rerun migrations, or stop backend containers. The local stream is file-backed with a seven-day age and 1 GiB size limit; it rejects new messages at the cap rather than silently discarding them.

### Dependency restart behavior

Compose health-gates initial startup, but `depends_on` does not supervise dependency health after startup. Restart a dependency with `docker compose restart postgres`, `docker compose restart redis`, or `docker compose restart nats`; the existing database pool, Redis client, and NATS reconnect behavior restore readiness without restarting the app containers in the local check. Readiness can temporarily return `503` during recovery while liveness stays process-focused. Compose marks an unhealthy container but does not restart it solely for that status; `restart: unless-stopped` applies when the process exits. Inspect `task backend:status` and service logs if readiness stays unhealthy. Ordinary container restarts preserve the named data volumes; `docker compose down --volumes` is destructive and removes them. The local check confirmed PostgreSQL migration state, a Redis value, and a synthetic JetStream message survived their respective restarts; this is local evidence only, not production recovery verification.

Services preserve W3C trace propagation and can optionally export existing spans to the local OpenTelemetry Collector over OTLP/gRPC when `CHIRYPTO_OTEL_EXPORTER_OTLP_ENDPOINT` is configured. The local Collector scrapes private service metrics and exposes a private Prometheus-format endpoint that Prometheus scrapes; Grafana provisions local operational dashboards from that datasource. Durable trace storage, production OTLP security, and alert/SLO configuration remain later work. This local setup is not production deployment evidence.

For local use, copy `.env.example` to the ignored `.env` file and replace every placeholder, including four distinct service NATS passwords; keep the separate NATS admin credential for operator-only CLI use. Compose rejects a missing service password, and `task infra:check` rejects duplicate NATS passwords without printing them. Start and inspect dependencies with `task infra:up` and `task infra:status`; run `task infra:check` to test each service-role PostgreSQL login and cross-database denial, Redis authentication, admin JetStream access, and broker-enforced NATS publish/subscribe permissions plus durable-consumer creation. The NATS check creates and removes a temporary in-memory `CHIRYPTO_EVENTS` stream only when one does not already exist; it avoids publishing test events into an existing stream. The PostgreSQL check uses the Compose PostgreSQL image as a temporary client and keeps passwords out of command arguments and output. `task infra:acceptance` verifies clean initialization twice and dependency restart recovery with an isolated Compose project. It temporarily stops the normal stack if running, removes only the isolated test project's volumes, then restores the normal stack. If a previous acceptance run left test resources behind, the script refuses to remove them. `task infra:down` stops containers but preserves volumes. The destructive reset command is `docker compose down --volumes --remove-orphans` and removes all local dependency data.

Browser WebSocket tickets require the same `CHIRYPTO_BROWSER_ALLOWED_ORIGINS` value on API and Realtime: a comma-separated list of exact origins (for example `https://web.example.com`). Wildcards and paths are rejected; production requires HTTPS origins. In development/test, HTTP is allowed only for loopback origins such as `http://localhost:3000`. If unset or empty, browser ticket issuance and Origin-bearing WebSocket handshakes are disabled; native bearer JWT handshakes are unaffected.

The API market-read routes (120 requests/minute per derived client IP), authentication routes (route-specific budgets), and Realtime WebSocket handshake (60 attempts/minute per derived client IP) use shared Redis rate limits; Redis errors fail closed. By default, the application uses the direct socket peer and ignores forwarded headers. When deployed behind a proxy, set the same `CHIRYPTO_TRUSTED_PROXY_CIDRS` CIDR list on API and Realtime, limited to the actual ingress/proxy addresses. The ingress must overwrite or append `X-Forwarded-For` consistently; the application walks the chain from the nearest hop and uses the first non-trusted address. Never include a public/untrusted range, and keep ingress-level throttling enabled for invalid WebSocket handshakes as a separate edge control.

Desktop PostgreSQL clients connect to host `127.0.0.1`, port `5432`, with the database/user pairs `app_db`/`chirypto_app`, `market_db`/`chirypto_market`, or `alert_db`/`chirypto_alert`; use the matching password variable from `.env` and disable TLS only for this local-only connection. `psql` can prompt for the password with `psql "host=127.0.0.1 port=5432 dbname=app_db user=chirypto_app sslmode=disable"`. Redis is available at `127.0.0.1:6379` with `CHIRYPTO_REDIS_PASSWORD`.

For manual JetStream administration, install the [NATS CLI](https://docs.nats.io/using-nats/nats-tools/nats_cli), then create a local context for `nats://localhost:4222` using only the operator credentials `CHIRYPTO_NATS_USER` and `CHIRYPTO_NATS_PASSWORD` from `.env`. Avoid putting the password literally in command arguments or shell history. Use `nats server info` and `nats stream ls` to verify the server and list streams. Application processes use their own service credentials and are intentionally denied administrative access. The server monitoring endpoint is private to the Compose network.

### Phase 18 local kind hardening walkthrough

This learning setup extends the Phase 17 backend baseline on a single-node `kind` cluster. It uses one local PostgreSQL instance with three service-owned databases, Redis and NATS JetStream; the database, Redis and NATS Services are ClusterIP-only. The Market Query and Collector are separate Deployments of the existing Market Data image: query polling is off, and the Collector uses the current CoinLore adapter with polling enabled. Provider traffic is external and subject to its availability and rate limits.

Install Docker Desktop, Go, and `kubectl`. The checked versions for this local walkthrough are `kind v0.33.0`, Helm `v4.3.3`, Cilium chart `1.20.5`, and Traefik chart `43.4.0`; install `kind` and Helm with Go and add Go's binary directory to this PowerShell session's `PATH`:

```powershell
go install sigs.k8s.io/kind@v0.33.0
go install helm.sh/helm/v4/cmd/helm@v4.3.3
$env:PATH = "$(go env GOPATH)\bin;$env:PATH"
Copy-Item .env.example .env
```

Replace every password placeholder in `.env` with a distinct URL-safe value. Do not copy `.env.example` straight to Kubernetes as-is: `task k8s:up` rejects missing/placeholding runtime passwords and duplicate NATS passwords. It reads only the DB, Redis, and NATS runtime credentials from the ignored `.env` and creates a Kubernetes Secret named `chirypto-runtime` in both namespaces; unrelated Compose/observability values are not copied. In the app namespace it also generates and reuses local Ed25519 JWT keys, a refresh-token derivation key, and a dedicated smoke-account password; these values are not put in `.env` or Helm values. Only the API receives the signing and refresh keys; Realtime receives only the JWT public verification key. The local cluster Secret is only base64-encoded by Kubernetes; it is not encrypted by this workflow and is not suitable for production. The Helm chart contains references to Secret keys, never credential values.

For example, `CHIRYPTO_APP_DB_PASSWORD` from `.env` becomes a key in `chirypto-runtime` in `chirypto-app`. The API Deployment references that key with `secretKeyRef`; the kubelet injects it as the container environment variable `CHIRYPTO_APP_DB_PASSWORD`. The chart then uses Kubernetes' `$(VARIABLE)` environment expansion to form `CHIRYPTO_API_DATABASE_URL` with the internal PostgreSQL DNS name. At startup, `internal/platform/config` reads `CHIRYPTO_API_DATABASE_URL`, validates it, and the API opens its PostgreSQL connection. The same password is placed in the data namespace Secret so PostgreSQL's first-initialization script can create the `chirypto_app` role and `app_db`. ConfigMaps carry non-secret SQL/NATS configuration; Secrets carry credentials. A Secret update does not rewrite a password already initialized in the PostgreSQL data volume, so use a fresh local cluster when intentionally changing bootstrap passwords.

Run the local setup and checks from the repository root:

```powershell
task k8s:lint
task k8s:up
task k8s:smoke
task k8s:security:test
task k8s:acceptance
```

`task k8s:up` builds six images with the local tag `phase17-local`, creates cluster `kind-chirypto` from `deploy/kubernetes/kind.yaml` with the default CNI and kube-proxy disabled, installs the pinned Cilium chart `1.20.5` with one operator replica for the single-node cluster, waits for its policy CRD and agents, and then loads the images. It labels `chirypto-app` and `chirypto-data` with Pod Security Admission `restricted`, installs the pinned Traefik Helm chart `43.4.0` (Traefik Proxy `3.8.3`), makes a short-lived self-signed `localhost` TLS certificate, and deploys the Chirypto chart. It stages infrastructure/NATS provisioning first, the three Goose migrations second, and application Deployments last; after the authenticated HTTPS/WSS smoke check it runs `k8s-security-test.ps1`. The certificate private key is held briefly in the OS temp directory, put in the local TLS Secret, and removed from the temp directory. The Traefik NodePorts `30080`/`30443` map to host ports `8080`/`8443`; use `https://localhost:8443` for REST and `wss://localhost:8443/ws` for Realtime. The certificate is self-signed, so local command-line checks skip trust validation; do not reuse it outside this exercise. This local tag is mutable and is not a release-image tag. The Cilium choice is local-only and recorded in [ADR 0038](decisions/0038-kind-cilium-security-enforcement.md); the local ingress decision is in [ADR 0037](decisions/0037-local-kind-ingress-controller.md).

The smoke check verifies app and data workload rollouts, `GET /health/ready`, and `GET /api/v1/market/overview?quote_currency=USD` through HTTPS. It first sends a WebSocket-upgrade request to `/ws` without a browser ticket and expects the Realtime handler's `401`; it then uses the local smoke account to log in (registering it on first use), request a one-time browser ticket, and complete an authenticated WSS handshake. The client trusts only the local certificate supplied by the cluster Secret, prints no credentials or ticket, and revokes the temporary session when finished. `task k8s:acceptance` tags and loads the six local images under a unique temporary tag, upgrades the Helm release, runs the same smoke checks, rolls back to the captured Helm revision, and smoke-checks the restored release. The image contents are identical; this validates Helm rollout/rollback mechanics rather than application-version compatibility or a production rollback.

`task k8s:security:test` checks that the default-deny policies and provider Cilium policy exist; probes denied app/data paths, confirms only the Collector can reach the approved provider over HTTPS, and checks that the Collector cannot reach a different external host; confirms application service accounts cannot read/list Secrets or create Pods; checks pod-level hardening plus ResourceQuota/LimitRange objects; and asks the API server to reject a privileged pod under Restricted Pod Security Admission. A successful test is evidence for this local Cilium-backed kind cluster only, not for another CNI or a hosted cluster.

Every backend and data pod uses a dedicated ServiceAccount with token mounting disabled, non-root security contexts, dropped capabilities, and a read-only root filesystem. ResourceQuota and LimitRange objects bound the local app/data namespaces. The chart supports image digests through `image.digests`; local values override the GHCR defaults with mutable `chirypto/*:phase17-local` tags. PDBs render only when a workload has more replicas than its configured `minAvailable`; the single-replica, single-node local setup does not get a PDB that would block voluntary maintenance without providing redundancy. No HPA is installed because this local cluster has no metrics server or measured scaling basis.

`task k8s:up` refuses to layer Cilium over an existing kindnet cluster. Recreate that local cluster with `task k8s:delete` before rerunning; this deletes its local PVC data. `task k8s:down` uninstalls the app and Traefik Helm releases but leaves namespaces, the cluster, Cilium, and persistent-volume claims in place. Phase 18's local acceptance criteria are met as recorded in the roadmap. Production secrets, production TLS/ingress, backup/restore, and deployment remain deferred and unverified.

## Phase 19 release engineering

Pushing a stable `vMAJOR.MINOR.PATCH` Git tag runs the existing Go, contract, dependency, and Gitleaks gates before building six GHCR images (`api`, `marketdata`, `realtime`, `alertworker`, `migrator`, and `nats-bootstrap`). Each image is built for `linux/amd64` and `linux/arm64`, carries source/version/commit OCI labels, and receives BuildKit SBOM and provenance attestations. Trivy `v0.77.0` scans both architecture-specific child manifest digests for high and critical vulnerabilities; the promotion job waits for both scans of all six images and refuses to overwrite an existing version tag. The workflow uses a job-scoped `GITHUB_TOKEN` with `packages: write`, not a stored registry credential.

The release run publishes the six version tags and a `chirypto-release-vMAJOR.MINOR.PATCH` workflow artifact containing Helm values pinned to the scanned digests. Use those values with environment-specific chart settings; do not deploy mutable candidate tags. Configure a GitHub tag ruleset for `v*` to prevent tag updates/deletions, and protect GHCR package write access. The workflow does not deploy to a hosted test or production cluster; no such target is selected. `task k8s:acceptance` is the available local kind deployment/rollback check, not hosted deployment evidence. Production deployment, manual environment approvals, secret-manager integration, and migration compatibility across actual application versions remain deferred and unverified. The registry, promotion, and signing limitations are recorded in [ADR 0039](decisions/0039-ghcr-release-engineering.md).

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
