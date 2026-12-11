# Contributing

## Toolchain

- Go `1.27.5` is selected by `go.mod`. With Go's default automatic toolchain selection, Go `1.26.0` or newer can download and use it when needed.
- Task CLI `3.54.0` is the project baseline. Install it with `go install github.com/go-task/task/v3/cmd/task@v3.54.0` if it is not already available.
- Contract checks use Node.js `22.12+`/npm with Redocly CLI `2.81.0`, and the Buf CLI `1.75.0` via pinned `go run` commands.
- OpenAPI breaking-change checks use the pinned `oasdiff` CLI `v1.11.7` in CI; the workflow compares pull requests with their base commit.
- `task infra:check` uses the pinned NATS CLI `v0.5.2` through `go run`; its PowerShell helper reads the resolved Compose credentials in memory and does not place them in command arguments or output.
- Docker Desktop or a compatible Docker Engine with Docker Compose is required for local dependencies.
- The service binaries do not add third-party Go modules. SQLC generation uses pinned `v1.30.0` when `sqlc.yaml` exists; Goose migration and validation commands use pinned `v3.28.0` when SQL migrations are available.

## Branch and change workflow

Keep `main` for reviewed, buildable work. Create a short-lived branch such as `feature/<topic>` or `fix/<topic>`, make a focused change, and run `task check` before opening a pull request. Do not commit `.env` files, local certificates, credentials, or generated binaries.

## Developer commands

Run these from the repository root in PowerShell or another shell. Before starting dependencies, copy `.env.example` to `.env` and replace every placeholder with a unique, URL-safe local value.

| Command | Purpose |
|---|---|
| `task fmt` | Format Go packages |
| `task test` | Run all Go tests |
| `task vet` | Run `go vet` |
| `task build` | Build all four binaries with version metadata; optionally pass `BUILD_VERSION=... BUILD_COMMIT=...` |
| `task check` | Run formatting, vet, tests, and builds |
| `task contracts:check` | Lint API contracts, verify reproducible Protobuf descriptor generation, and check JSON schemas |
| `task db:contracts:check` | Verify SQLC output and Goose migrations when their source files exist |
| `task app:run` | Run the Public API scaffold; it prints a message and exits |
| `task infra:validate` | Validate Compose configuration and required local settings |
| `task infra:up` | Start PostgreSQL, Redis, and NATS and wait for health checks |
| `task infra:check` | Verify host-port PostgreSQL role logins and isolation, Redis auth, and authenticated NATS JetStream access |
| `task infra:acceptance` | Verify two clean initializations and dependency recovery in an isolated Compose project; briefly stops and restores the normal stack if it was running |
| `task infra:status` | Show dependency state and health |
| `task infra:logs` | Follow dependency logs |
| `task infra:down` | Stop dependencies while preserving data volumes |
| `task db:migrate` | Apply Goose migrations, or report a no-op while all migration directories are empty |

The other service scaffolds run as `task marketdata:run`, `task realtime:run`, and `task alertworker:run`. Legacy `task run-api` and `task run-*` aliases remain available. No database schema migrations exist yet. To intentionally remove all local database, Redis, and JetStream data, run `docker compose down --volumes --remove-orphans`; the normal `task infra:down` command does not delete volumes.

GitHub Actions runs Go formatting, vet, tests, builds with version/commit metadata, `govulncheck`, OpenAPI lint and breaking checks, Protobuf lint/build/reproducibility/breaking checks, SQLC generation and Goose migration validation when configured, and Gitleaks. The SQL checks explicitly skip while `sqlc.yaml`, SQL queries, and migrations are absent; do not add placeholder domain schema merely to make those checks run.