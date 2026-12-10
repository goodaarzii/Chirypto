# Contributing

## Toolchain

- Go `1.27.5` is selected by `go.mod`. With Go's default automatic toolchain selection, Go `1.26.0` or newer can download and use it when needed.
- Task CLI `3.54.0` is the project baseline. Install it with `go install github.com/go-task/task/v3/cmd/task@v3.54.0` if it is not already available.
- Contract checks use Node.js `22.12+`/npm with Redocly CLI `2.81.0`, and the Buf CLI `1.75.0` via pinned `go run` commands.
- `task infra:check` uses the pinned NATS CLI `v0.5.2` through `go run`; its PowerShell helper reads the resolved Compose credentials in memory and does not place them in command arguments or output.
- Docker Desktop or a compatible Docker Engine with Docker Compose is required for local dependencies.
- The service binaries do not add third-party Go modules. `task db:migrate` runs the pinned Goose CLI `v3.28.0` with `go run` when migrations are available.

## Branch and change workflow

Keep `main` for reviewed, buildable work. Create a short-lived branch such as `feature/<topic>` or `fix/<topic>`, make a focused change, and run `task check` before opening a pull request. Do not commit `.env` files, local certificates, credentials, or generated binaries.

## Developer commands

Run these from the repository root in PowerShell or another shell. Before starting dependencies, copy `.env.example` to `.env` and replace every placeholder with a unique, URL-safe local value.

| Command | Purpose |
|---|---|
| `task fmt` | Format Go packages |
| `task test` | Run all Go tests |
| `task vet` | Run `go vet` |
| `task build` | Build all four scaffold binaries |
| `task check` | Run formatting, vet, tests, and builds |
| `task contracts:check` | Lint API contracts, build a Protobuf descriptor, and check JSON schemas |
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

GitHub Actions runs Go formatting, vet, tests, builds, `govulncheck`, OpenAPI lint, Protobuf lint/build/breaking checks, and Gitleaks. SQLC generation and Goose migration validation are not configured because there are no SQL query sources or migrations yet.