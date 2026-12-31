# Contributing

## Toolchain

- Go `1.27.5` is selected by `go.mod`. With Go's default automatic toolchain selection, Go `1.26.0` or newer can download and use it when needed.
- Task CLI `3.54.0` is the project baseline. Install it with `go install github.com/go-task/task/v3/cmd/task@v3.54.0` if it is not already available.
- Contract checks use Node.js `22.12+`/npm with Redocly CLI `2.81.0`, and the Buf CLI `1.75.0` via pinned `go run` commands.
- OpenAPI breaking-change checks use the pinned `oasdiff` CLI `v1.11.7` in CI; the workflow compares pull requests with their base commit.
- `task infra:check` uses the pinned NATS CLI `v0.5.2` through `go run`; its PowerShell helper reads the resolved Compose credentials in memory and does not place them in command arguments or output.
- Docker Desktop or a compatible Docker Engine with Docker Compose is required for local dependencies.
- Runtime dependencies are kept to PostgreSQL (`pgx`), Redis (`go-redis`), NATS (`nats.go`), gRPC, and OpenTelemetry; each supports the Phase 4 service foundations. SQLC generation uses pinned `v1.30.0` when `sqlc.yaml` exists; Goose migration and validation commands use pinned `v3.28.0` when SQL migrations are available.

## Branch and change workflow

Keep `master` for reviewed, buildable work. Create a short-lived branch such as `feature/<topic>` or `fix/<topic>`, make a focused change, and run `task check` before opening a pull request. Do not commit `.env` files, local certificates, credentials, or generated binaries.

## Developer commands
Service entry points accept `CHIRYPTO_ENVIRONMENT` (`development`, `test`, or `production`; defaults to `development`), `CHIRYPTO_LOG_LEVEL` (`debug`, `info`, `warn`, or `error`; defaults to `debug` in development and `info` otherwise), and service-specific HTTP addresses (`CHIRYPTO_API_HTTP_ADDR`, `CHIRYPTO_MARKETDATA_HTTP_ADDR`, `CHIRYPTO_REALTIME_HTTP_ADDR`, or `CHIRYPTO_ALERTWORKER_HTTP_ADDR`). Outside production, HTTP addresses default to distinct loopback ports `8080`–`8083`; Market Data gRPC listens on `127.0.0.1:9090`, and both API and Realtime target that address by default. Production must explicitly configure bind addresses and dependency URLs; PostgreSQL URLs require `sslmode=verify-full`, Redis requires `rediss://`, and NATS requires `tls://`.

For local development, the `task *:run` commands load ignored `.env`. When direct URLs are not supplied, development URLs are assembled from the existing service database passwords (`CHIRYPTO_APP_DB_PASSWORD`, `CHIRYPTO_MARKET_DB_PASSWORD`, `CHIRYPTO_ALERT_DB_PASSWORD`), `CHIRYPTO_REDIS_PASSWORD`, and `CHIRYPTO_NATS_USER`/`CHIRYPTO_NATS_PASSWORD`, targeting the Compose ports on `127.0.0.1`. Direct URLs can override those defaults: `CHIRYPTO_API_DATABASE_URL`, `CHIRYPTO_MARKETDATA_DATABASE_URL`, `CHIRYPTO_ALERTWORKER_DATABASE_URL`, `CHIRYPTO_REDIS_URL`, and `CHIRYPTO_NATS_URL`. API uses PostgreSQL, Redis, NATS, and Market Data gRPC; Market Data uses those dependencies and gRPC; Realtime uses NATS and Market Data gRPC; Alert Worker uses PostgreSQL and NATS. Configured dependencies must connect during startup with bounded timeouts, then readiness rechecks them. In development, if a dependency URL is omitted, the process can start but `/health/ready` returns `503` until a required check is configured. Production must set all dependency URLs, `CHIRYPTO_MARKETDATA_GRPC_ADDR` for the Market Data listener, and `CHIRYPTO_MARKETDATA_GRPC_TARGET` for the API and Realtime clients. Production gRPC also requires `CHIRYPTO_MARKETDATA_GRPC_SERVER_CERT_FILE`, `CHIRYPTO_MARKETDATA_GRPC_SERVER_KEY_FILE`, `CHIRYPTO_MARKETDATA_GRPC_CLIENT_CA_FILE`, `CHIRYPTO_MARKETDATA_GRPC_CA_FILE`, `CHIRYPTO_API_GRPC_CLIENT_CERT_FILE`, `CHIRYPTO_API_GRPC_CLIENT_KEY_FILE`, `CHIRYPTO_REALTIME_GRPC_CLIENT_CERT_FILE`, and `CHIRYPTO_REALTIME_GRPC_CLIENT_KEY_FILE`; configure the target hostname to match the server certificate and issue distinct service client certificates trusted by the Market Data client CA. Plaintext gRPC is limited to local development and tests. Production market responses remain disabled unless the owner has reviewed provider terms and explicitly sets `CHIRYPTO_MARKETDATA_PUBLIC_DISPLAY_ENABLED=true`; local development/test responses are enabled by default. Errors and logs do not include connection credentials.

Application runtimes use service-scoped NATS URLs (`CHIRYPTO_API_NATS_URL`, `CHIRYPTO_MARKETDATA_NATS_URL`, `CHIRYPTO_REALTIME_NATS_URL`, or `CHIRYPTO_ALERTWORKER_NATS_URL`) or the matching local service password; they ignore the legacy shared `CHIRYPTO_NATS_URL`. Reserve `CHIRYPTO_NATS_USER` and `CHIRYPTO_NATS_PASSWORD` for local operator/CLI access.

Production Public API deployments must also inject `CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID`, `CHIRYPTO_AUTH_JWT_SIGNING_KEY`, `CHIRYPTO_AUTH_JWT_PUBLIC_KEYS`, `CHIRYPTO_AUTH_REFRESH_DERIVATION_ACTIVE_KEY_ID`, and `CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS` from secret management. Development/test may omit these and receive process-ephemeral keys; restart invalidates outstanding access JWTs and can prevent idempotent recovery for an already rotated refresh token, but does not clear database sessions. Key encoding, rotation, and auth limitations are documented in [authentication setup](docs/authentication.md).

All services expose `GET /health/startup`, `GET /health/live`, and `GET /health/ready`; liveness is independent of dependency outages. Every service runtime uses JSON `slog`, generates request IDs, validates/propagates correlation IDs, and propagates OpenTelemetry trace context. Service shutdown is bounded and graceful on interrupt or termination; Market Data also exposes the standard gRPC health service with bounded RPC deadlines. The `--version` option does not load runtime configuration.

Run these from the repository root in PowerShell or another shell. Before starting dependencies, copy `.env.example` to `.env` and replace every placeholder with a unique, URL-safe local value.

| Command | Purpose |
|---|---|
| `task fmt` | Format Go packages |
| `task test` | Run all Go tests |
| `task vet` | Run `go vet` |
| `task build` | Build all four binaries with version metadata; optionally pass `BUILD_VERSION=... BUILD_COMMIT=...` |
| `task check` | Run formatting, vet, tests, and builds |
| `task contracts:check` | Lint API contracts, verify reproducible Protobuf descriptors and Go bindings, and check JSON schemas |
| `task proto:generate` | Generate pinned Go Protobuf and gRPC bindings |
| `task db:contracts:check` | Verify SQLC output and Goose migrations when their source files exist |
| `task app:run` | Run the Public API runtime and health endpoints until interrupted |
| `task infra:validate` | Validate Compose configuration and required local settings |
| `task infra:up` | Start PostgreSQL, Redis, and NATS and wait for health checks |
| `task infra:check` | Verify PostgreSQL role isolation, Redis auth, NATS admin access, and per-service broker subject permissions/consumer creation |
| `task infra:acceptance` | Verify two clean initializations and dependency recovery in an isolated Compose project; briefly stops and restores the normal stack if it was running |
| `task infra:status` | Show dependency state and health |
| `task infra:logs` | Follow dependency logs |
| `task infra:down` | Stop dependencies while preserving data volumes |
| `task db:migrate` | Apply available Goose migrations to the Public API, Market Data, and Alert Worker databases |
| `task k8s:lint` | Lint and render the local Helm chart |
| `task k8s:acceptance` | Run local kind smoke checks across a Helm upgrade and revision rollback |

The other runtimes run as `task marketdata:run`, `task realtime:run`, and `task alertworker:run`. Legacy `task run-api` and `task run-*` aliases remain available. The Public API now includes the initial password-authentication endpoints; other product API routes, provider integrations, domain workers, and market/alert database schemas are not implemented. To intentionally remove all local database, Redis, and JetStream data, run `docker compose down --volumes --remove-orphans`; the normal `task infra:down` command does not delete volumes.

GitHub Actions runs Go formatting, vet, tests, builds with version/commit metadata, `govulncheck`, OpenAPI lint and breaking checks, Protobuf lint/build/reproducibility/breaking checks, Helm lint/render, SQLC generation and Goose migration validation when configured, and Gitleaks. SQLC generation skips until `sqlc.yaml` exists; Goose validates each migration directory when it contains SQL migrations. Do not add placeholder domain schema merely to make those checks run.

Pushing a stable `vMAJOR.MINOR.PATCH` tag starts the GHCR release path after those checks pass. It builds and scans all six multi-architecture images, promotes the scanned digests, signs and verifies each digest with GitHub OIDC, uploads digest-pinned Helm values and validated image records, then deploys to an ephemeral GitHub-hosted Cilium kind cluster with authenticated smoke checks and Helm revision rollback. Release `v0.1.2` completed this path successfully. The test job uses job-scoped package permissions and runner-only generated credentials; it does not deploy to production or verify cross-version migration compatibility. Before future tags, review the repository-side tag and package controls in [ADR 0039](docs/decisions/0039-ghcr-release-engineering.md); local deployment/rollback validation remains available as `task k8s:acceptance`.