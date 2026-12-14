# ADR 0007: Canonical market identities and fixture-backed provider boundary

- Status: Accepted for the Phase 6 foundation; live-provider selection is recorded in ADR 0008
- Date: 2026-12-14

## Context

Market Data needs a provider-neutral domain before provider terms and intended distribution are reviewed. Asset symbols are not globally unique, provider payloads are untrusted, and financial values must remain exact. Phase 6 must be testable without an external account or API key.

## Decision

- Assign stable UUIDs to canonical assets and retain provider ID plus provider asset ID as a distinct source identity. Do not infer identity from a ticker symbol.
- Store provider-to-canonical mappings with explicit `pending_review`, `approved`, and `rejected` states. Only an approved mapping can normalize provider observations; never auto-merge an unresolved source identity.
- Keep provider integration behind a provider capability interface. Use a fixed synthetic adapter for deterministic tests; the private/local CoinLore adapter decision is recorded separately in ADR 0008.
- Represent prices and quantities as exact decimal strings; parse timezone-qualified RFC3339 timestamps and normalize them to UTC. Preserve provider, quote currency, event time, receive time, processing time, and freshness.
- Use a configurable freshness policy with defaults of 2 minutes fresh, 10 minutes delayed, and 30 seconds maximum future skew. These defaults are not a live-provider SLA.
- Persist canonical assets and provider mappings in the Market Data-owned database. Quote/candle ingestion persistence, durable quarantine, and exported monitoring remain later work.
- Expose the synthetic snapshot only at a development-only Market Data route; it is not part of the public `/api/v1` contract.

## Consequences

- Multiple canonical assets may share a symbol, while a provider asset can map to at most one canonical asset per provider identity.
- Unreviewed and rejected mappings cannot produce canonical quotes or candles. Invalid observations are rejected and counted in process-local quality counters.
- The fixture requires no account, credentials, or network access and must never be presented as real market data or evidence of redistribution rights.
- At the time this ADR was written, a live provider remained blocked on owner review. The later private/local CoinLore selection and its limits are documented in ADR 0008; do not send API keys or secrets in chat.