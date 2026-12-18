---
sessionId: session-261217-210910-nzxn
---

# Requirements

### Goal
Deliver Phase 8 as a versioned, read-only market API that web/mobile clients can use through the Public API, while Market Data remains the sole owner of its PostgreSQL data.

### In scope
- Market overview and canonical asset list/search/detail.
- Latest quotes, bounded daily candle history, and gainers/losers rankings.
- Bounded pagination, validated time ranges, provider attribution, source/event timestamps, and explicit freshness.
- OpenAPI and gRPC contract updates, Redis caching, observability, and automated coverage.
- Work is divided into the five commit-sized tasks below; commit after each task using its provided title.

### Data and safety constraints
- Symbols are searchable labels, never unique identifiers; use stable canonical asset UUIDs and exclude unapproved provider mappings from canonical results.
- Preserve exact decimal strings, provider identity, quote currency, and UTC timestamps; never merge provider sources or invent missing candles.
- The current CoinLore adapter only provides USD daily candles for up to 365 days. Do not promise other intervals, currencies, or longer history.
- Provider documentation records CoinLore as approved for private/local use only. Broader display or redistribution remains gated on a separate owner review of current provider terms; do not represent this Phase 8 plan as granting that approval.
- Production Public API market responses are disabled by default and may be enabled only after a separate provider-terms review through an explicit configuration switch; local development remains available.
- No trading, custody, wallet, or transaction functionality.

### Out of scope
New providers, higher-frequency candle ingestion, a new market-data service, unrelated refactors, and schema/index changes without query-plan evidence.

# Technical Design

### Current implementation
- `api/proto/marketdata/v1/marketdata.proto` defines a partial `MarketDataService`; `internal/platform/grpcserver/server.go` and `internal/platform/runtime/run.go` provide the gRPC server lifecycle, currently alongside Market Data HTTP and its separate metrics listener.
- `internal/market/model.go` has canonical `Asset`, `Quote`, and `Candle` types with exact `Decimal`, provider identity, timestamps, and freshness. `internal/market/repository.go` exposes a small domain repository interface.
- `internal/platform/postgres/marketrepo/repository.go` uses generated SQLC queries. SQL sources live in `db/queries/market/assets.sql`, `quotes.sql`, and `candles.sql`; existing migrations index asset symbols and candle asset/time access.
- Public HTTP routes are implemented in `internal/transport/httpapi`; REST contracts are in `api/openapi/openapi.yaml`. `docs/market-data-provider-matrix.md` and ADRs 0007, 0014, and 0015 document identity/freshness, 365-day retention, provider-use restrictions, and bounded-cardinality metrics.

### Key decisions
- Extend the existing single `MarketDataService` for all Phase 8 reads; the Public API calls it over gRPC and does not query Market Data tables directly. This follows the selected one-service boundary and the repository's service-data-ownership rule.
- Keep query and Redis cache ownership in Market Data. Use generated, reproducible Go gRPC bindings; map gRPC failures to the existing public error envelope and set bounded client deadlines.
- Require mutual TLS for production Public API-to-Market Data gRPC traffic, with explicit certificate/key/CA configuration for both services. Plaintext transport is permitted only in local development and tests.
- Gate public market responses in production on explicit `CHIRYPTO_MARKETDATA_PUBLIC_DISPLAY_ENABLED=true`; default to disabled unless the owner has reviewed current provider terms. Keep local/test use available without the production switch.
- Support only current stored data: USD and `1d` candles over at most 365 days. Movers use complete UTC daily candles: compare the latest complete close with the close 1, 7, or 30 daily bars earlier for `1d`, `7d`, and `30d`; compute percentage change with decimal-safe arithmetic. Require matching provider/currency and both comparison bars; omit insufficient or missing data rather than synthesizing values.
- Movers return one row per eligible provider-specific series and require a complete, contiguous window from one approved provider mapping. `percent_change` is rounded to six decimal places, with midpoint values rounded away from zero; zero-change assets are excluded from both directions.
- Recompute quote freshness at response time from event time using ADR 0007's 2-minute fresh / 10-minute delayed thresholds; return provider attribution and source timestamps. Mark a stale-cache response explicitly, and never let cache age masquerade as provider freshness.
- Movers use `(latest_close - comparison_close) / comparison_close * 100`; select the latest complete UTC daily candle, require every daily bar through the 1/7/30-day comparison date for the same provider/provider-asset/currency, exclude zero changes, round half away from zero to six decimal places, then order by rounded change and stable asset/provider identifiers.
- Use versioned, parameter-complete Redis keys and bounded TTLs. On Redis failure, query PostgreSQL; if PostgreSQL is unavailable, serve an eligible cached value only with an explicit stale-cache indicator, otherwise return a stable unavailable error.
- Record the contract and notable choices in a new Phase 8 ADR. Add a migration only if measured query plans justify a schema/index change.

### Proposed REST surface
- `GET /api/v1/market/overview?quote_currency=USD` — available canonical assets/quotes and freshness coverage; do not report unsupported market-cap totals.
- `GET /api/v1/market/assets?search=bitcoin&limit=20&offset=0` and `GET /api/v1/market/assets/{asset_id}` — canonical catalog list/search and detail.
- `GET /api/v1/market/assets/{asset_id}/quote?quote_currency=USD` — latest quote with source/freshness metadata.
- `GET /api/v1/market/assets/{asset_id}/candles?quote_currency=USD&interval=1d&start_time=...&end_time=...&limit=100&offset=0` — bounded UTC history.
- `GET /api/v1/market/movers?direction=gainers&window=7d&quote_currency=USD&limit=20&offset=0` — corresponding `losers` and `1d`/`30d` values are supported too.

### Security and failure behavior
Validate UUIDs, currencies, directions, windows, timestamps, page sizes, and maximum history range at the HTTP boundary; keep SQL and business calculations out of handlers. Require mutual TLS for production gRPC traffic; treat PostgreSQL, Redis, and gRPC as fallible dependencies, keep metrics labels low-cardinality, and do not expose SQL/provider internals or secrets.

# Testing

### Validation approach
- Extend unit tests for input validation, decimal-safe mover calculations and six-place rounding, UTC window boundaries, freshness, and omission of incomplete/missing data.
- Extend `internal/platform/postgres/marketrepo` integration coverage for canonical listing/search, quote selection, history bounds/order, provider consistency, and mover queries; inspect query plans for hot paths before adding indexes.
- Test gRPC server/client interaction in-process, deadlines and error mapping, and HTTP handlers for response envelopes, pagination limits, and malformed/oversized parameters.
- Test mutual-TLS credential loading and authenticated gRPC handshakes; verify that production configuration cannot fall back to plaintext.
- Test cache hit/miss, versioned key separation, Redis outage fallback, stale-cache marking, and the unavailable response when neither cache nor database can serve data.
- Validate OpenAPI and Protobuf contracts with the existing `task contracts:check`; run SQL contract checks and the repository Go format/vet/test/build checks (`task db:contracts:check`, `task check`).

### Important edge cases
Duplicate symbols, unresolved mappings, absent quotes, stale and future-dated quote events, provider mismatch, insufficient candle history, missing daily bars, invalid/reversed/over-365-day ranges, pagination beyond the hard maximum, and Redis/PostgreSQL/gRPC failures.

# Postman cURL examples

Import each command into Postman using **Import → Raw text → cURL**. For asset-specific requests, replace `ASSET_UUID` with a canonical UUID returned by the asset-list endpoint. These endpoints are planned; they are not available until implemented.

```powershell
curl.exe --request GET 'http://localhost:8080/api/v1/market/overview?quote_currency=USD'
curl.exe --request GET 'http://localhost:8080/api/v1/market/assets?limit=20&offset=0'
curl.exe --request GET 'http://localhost:8080/api/v1/market/assets?search=bitcoin&limit=20&offset=0'
curl.exe --request GET 'http://localhost:8080/api/v1/market/assets/ASSET_UUID'
curl.exe --request GET 'http://localhost:8080/api/v1/market/assets/ASSET_UUID/quote?quote_currency=USD'
curl.exe --request GET 'http://localhost:8080/api/v1/market/assets/ASSET_UUID/candles?quote_currency=USD&interval=1d&start_time=2026-01-01T00%3A00%3A00Z&end_time=2026-01-04T00%3A00%3A00Z&limit=100&offset=0'
curl.exe --request GET 'http://localhost:8080/api/v1/market/movers?direction=gainers&window=7d&quote_currency=USD&limit=20&offset=0'
curl.exe --request GET 'http://localhost:8080/api/v1/market/movers?direction=losers&window=30d&quote_currency=USD&limit=20&offset=0'
```

# Delivery Steps

### ✓ Step 1: feat - marketdata grpc query foundation
The Public API can call a single bounded Market Data read service through a reproducible gRPC contract.
- Record the Phase 8 boundary, API scope, and cache/failure decisions in a new ADR under `docs/decisions/`.
- Extend `api/proto/marketdata/v1/marketdata.proto` for overview, canonical asset queries, latest quote, daily history, and movers, preserving exact decimal strings, provider identity, timestamps, pagination, and freshness metadata.
- Add reproducible Go binding generation and register the read service in `internal/platform/runtime/run.go` using the existing `internal/platform/grpcserver` lifecycle.
- Connect the Public API to the existing Market Data gRPC address with bounded deadlines and stable transport-error mapping; cover the contract and an in-process server/client round trip.
- Require mutual TLS in production with configurable client/server certificates and trusted CAs; allow plaintext only for local development and tests.

### ✓ Step 2: feat - market overview and asset catalog
The Public API serves canonical market overview, asset catalog/search/detail, and latest-quote endpoints with bounded pagination.
- Add SQLC query sources in `db/queries/market/assets.sql` and `quotes.sql` and implement read methods in `internal/platform/postgres/marketrepo/repository.go`.
- Add Market Data gRPC handlers and Public API HTTP handlers for overview, list/search, detail, and latest quote; keep handlers limited to validation and response translation.
- Return only canonical approved assets, use UUID identity, and include exact quote values, provider attribution, event/receive/process timestamps, and current freshness.
- Keep production responses disabled until `CHIRYPTO_MARKETDATA_PUBLIC_DISPLAY_ENABLED=true` is explicitly set after provider-term approval; retain local development access.
- Add the routes and schemas to `api/openapi/openapi.yaml`; test duplicate symbols, unapproved mappings, absent quotes, freshness transitions, and maximum-page enforcement.

### ✓ Step 3: feat - market candle history api
Clients can retrieve bounded USD daily candle history without fabricated bars or unsupported intervals.
- Add or extend SQLC candle range queries in `db/queries/market/candles.sql` and repository methods under `internal/platform/postgres/marketrepo` using the existing asset/time index where appropriate.
- Implement the gRPC and REST candle query path with strict UUID, UTC range, ordering, pagination, `1d` interval, USD currency, and 365-day maximum validation.
- Preserve provider identity, decimal OHLCV values, candle boundaries, and source timestamps; return missing bars as missing.
- Document the response and parameter limits in OpenAPI and test reversed/oversized ranges, paging, empty gaps, and provider/currency isolation.

### ✓ Step 4: feat - market gainers and losers
Clients can rank eligible assets by exact daily-candle percentage change over documented 1-, 7-, and 30-day windows.
- Add SQLC/repository support for the latest complete daily close and its 1/7/30-bar comparison close, requiring the same provider and quote currency.
- Implement gRPC and REST mover queries for `gainers` and `losers`; use six-place decimal-safe percentage calculations rounded half away from zero, exclude zero changes, and use deterministic ranking/tie behavior.
- Omit assets lacking either required candle or having a missing daily bar; never substitute another provider or invent data.
- Update OpenAPI and test window boundaries, tie ordering, duplicate symbols, insufficient history, missing bars, and mixed-provider exclusion.

### ✓ Step 5: feat - market api cache freshness metrics
Market query endpoints use bounded versioned Redis caching and expose explicit degraded-cache state and low-cardinality performance metrics.
- Add parameter-complete, versioned cache keys and bounded TTLs for query responses in the Market Data read path; test cache isolation across endpoint parameters.
- Bypass Redis and query PostgreSQL when caching is unavailable; only return an eligible cached response during database failure when the response clearly marks stale cache and preserves provider freshness metadata.
- Extend `internal/platform/observability/marketdata.go` for bounded-cardinality query latency/outcome/cache metrics on the existing private metrics listener; do not label by asset, symbol, provider ID, URL, or error text.
- Use query plans to decide whether any reviewed Goose migration/index is warranted; add dependency-failure and stale-cache tests, then run `task contracts:check`, `task db:contracts:check`, and `task check`.