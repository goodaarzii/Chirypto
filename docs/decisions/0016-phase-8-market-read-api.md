# ADR 0016: Phase 8 market read API boundary and behavior

- Status: Accepted for implementation; public redistribution remains gated on provider-term review
- Date: 2026-12-17
- Supersedes: None

## Context

Phase 8 adds read-only market information to the versioned Public API. Market Data owns canonical asset mappings, quotes, candles, its PostgreSQL database, and its Redis query cache. The existing Public API must not read Market Data tables directly, and CoinLore is approved only for private/local use under ADR 0008.

## Decision

- Extend the existing `marketdata.v1.MarketDataService` as the sole internal read boundary. Public REST handlers validate and translate requests; Market Data owns query execution, caching, and persistence.
- Provide overview, canonical asset list/search/detail, latest quote, daily candle history, and gainers/losers queries. Asset UUIDs are identities; symbols are searchable labels and may be duplicated. Only approved provider mappings contribute canonical results.
- Preserve decimal values as strings, provider identity, quote currency, source/event and receive/process timestamps, and freshness. Responses explicitly distinguish stale-cache service from provider freshness.
- Support only stored USD quotes and USD `1d` candles within the provider's 365-day capability. Movers compare the latest complete UTC daily close with the close one, seven, or thirty daily bars earlier; percentage change uses decimal-safe arithmetic. Require matching provider/currency and both bars, and omit missing or incomplete data.
- Return one mover per approved provider-specific series; require all daily bars between the latest complete UTC bar and its 1/7/30-day comparison bar. Calculate `(latest_close - comparison_close) / comparison_close * 100`, round to six decimal places with midpoint ties away from zero, exclude exact zero changes, and use stable asset/provider ordering for ties.
- Bound all collection pages and candle ranges. Do not synthesize candles, combine providers, report unsupported market-cap totals, or add trading, custody, wallet, or transaction behavior.
- Use versioned, parameter-complete Redis keys and bounded TTLs. On Redis failure, query PostgreSQL; on PostgreSQL failure, only serve eligible cached data with an explicit stale-cache marker. Otherwise return a stable unavailable error. Recompute quote freshness from event time at response time using the existing 2-minute fresh / 10-minute delayed thresholds.
- Require mutual TLS for production Public API-to-Market Data calls, with TLS 1.2 or newer. The Public API trusts the configured Market Data CA and presents its client certificate; Market Data verifies client certificates against its configured client CA. The target hostname must match the server certificate. Local development and tests may use plaintext; production startup fails when required certificate paths are missing.
- Keep production Public API market responses disabled unless `CHIRYPTO_MARKETDATA_PUBLIC_DISPLAY_ENABLED=true` is explicitly configured after the owner reviews current provider terms. Development and test environments remain enabled by default for local/private use.
- Add schema/index changes only when query-plan evidence supports them. Add bounded-cardinality query metrics on the existing private Market Data metrics listener.
- Keep the gRPC listener internal and restrict it to trusted service networking. Configure a dedicated client CA that trusts only authorized service identities, protect private-key files through deployment secret management, and restart services to rotate certificates.

## Consequences

- The Public API remains independent of Market Data's schema and can map internal gRPC failures to stable public error codes without exposing infrastructure details.
- Production gRPC calls are encrypted and mutually authenticated; certificate issuance, storage, rotation, and matching the gRPC target hostname to the server certificate remain deployment responsibilities.
- The production display switch is an operational owner attestation, not provider approval; it must remain false until a separate current-terms review authorizes the intended audience, attribution, caching, and retention.
- Cache availability and provider freshness are separate facts: serving cached data must not reset source timestamps or make old provider data appear fresh.
- No Phase 8 implementation grants permission to display or redistribute CoinLore data to other users. Review current provider terms, attribution, caching, retention, and redistribution before expanding beyond private/local use.
- Generated Go bindings are reproducible through the pinned Buf plugins in `buf.gen.yaml` and the `proto:generate` task.