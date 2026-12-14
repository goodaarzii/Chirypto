# ADR 0008: CoinLore adapter for private/local market data

- Status: Accepted for private/local use
- Date: 2026-12-14
- Supersedes: The unresolved live-provider selection gate in ADR 0007

## Context

Phase 6 needs one reviewed live-provider adapter behind the provider-neutral market contract. The owner selected CoinLore, supplied its official API and usage links, and confirmed the data will remain private/local. No account or API key is advertised as required. This decision does not approve displaying or redistributing CoinLore data to other users.

## Decision

- Implement a server-side adapter using the fixed HTTPS base `https://api.coinlore.net/api/v2/` only; no user-controlled URL or redirect is accepted.
- Fetch provider-owned numeric IDs and source symbols/names from `/assets/`. Preserve each provider ID independently and require separate explicit review for any canonical asset mapping.
- Fetch USD prices from `/price/` as decimal strings. Treat the documented `meta.synced_at` as the provider snapshot timestamp, not an exchange trade/event timestamp.
- Fetch only daily USD OHLCV from `/coin/ohlcv/`, for one provider asset per call and up to the latest 365 days. Use the provider's UTC daily timestamp as the open boundary and the next UTC midnight as the daily close boundary; filter results to the requested half-open time window.
- Apply a 10-second HTTP timeout, an 8 MiB response limit, JSON content-type validation, redirect refusal, and one-second minimum request pacing. Do not retry automatically or log provider response bodies.
- Preserve the required visible attribution text, “Data provided by CoinLore,” in provider metadata.

## Consequences

- CoinLore is the initial source for private/local use only. Before exposing this data to other users, review current terms for display, caching, storage/retention, historical use, attribution, and redistribution.
- USD is the only supported quote currency. Intraday candles, multi-asset candle batching, and history older than the latest 365 days are unsupported and fail explicitly.
- Price refreshes are provider snapshots, not tick-by-tick trades. Consumers must use the snapshot timestamp and existing freshness classifier rather than presenting these as guaranteed live prices.
- This adapter does not schedule requests, persist quotes/candles, or provide public REST/gRPC market queries. Shared quota management, caching and ingestion belong to Phase 7; public market APIs belong to Phase 8.
- The provider matrix records the reviewed contract and intended-use boundary. No provider credentials are needed or stored.

## References

- Official API documentation: <https://api.coinlore.com/api/v2/docs/>
- Official API usage information: <https://coinlore.com/cryptocurrency-data-api>