# ADR 0033: NATS service identities and subject ACLs

- Status: Accepted
- Date: 2026-12-25

## Context

NATS application-level subject validation protects normal code paths but cannot prevent an over-privileged or compromised process from publishing or subscribing to other subjects. The local broker previously authenticated one shared identity without broker-enforced subject permissions, so local checks could not demonstrate service isolation.

## Decision

- Configure distinct NATS usernames for the API, Market Data, Realtime, and Alert Worker in the local Compose broker, alongside a separate operator identity.
- Enforce publisher/consumer permissions in `db/nats/nats.conf`: producers may publish only their event subjects; Realtime may only subscribe to market quote updates and may not publish; durable consumers may manage only their named consumer and use only the required JetStream API, acknowledgement, and inbox subjects.
- Require a service-specific NATS connection URL (`CHIRYPTO_API_NATS_URL`, `CHIRYPTO_MARKETDATA_NATS_URL`, `CHIRYPTO_REALTIME_NATS_URL`, or `CHIRYPTO_ALERTWORKER_NATS_URL`). Application services do not use a shared `CHIRYPTO_NATS_URL` in any environment.
- Keep `CHIRYPTO_NATS_USER`/`CHIRYPTO_NATS_PASSWORD` for local operator/CLI access. Compose requires a separately configured password for every service identity; `task infra:check` rejects any duplicate among the operator and service passwords without printing credential values. Local `.env` files must add unique service passwords as shown in `.env.example`. Production must not reuse the operator credential.
- Exercise allowed and denied broker operations in `task infra:check`. The test creates a temporary in-memory event stream only if none exists and removes it afterward; it does not inject test events into an existing stream.

## Consequences

- Local application services are constrained by broker ACLs in addition to the allowlists in application code.
- Production broker policy must mirror the documented subject map and be exercised against the actual NATS Server/JetStream version; this local configuration is not evidence that production TLS, credentials, ACLs, network policy, or persistence are configured.
- The operator identity remains intentionally privileged and must be restricted to trusted local/deployment operations.