# Market-data provider matrix

This document records the Phase 6 fixture and live-provider adapter, plus the use boundaries that must be reviewed before expanding provider use.

| Source | Status | Data / identity | Authentication and network | Attribution, terms, and use |
|---|---|---|---|---|
| `fixture.v1` | Implemented; local development only | Fixed synthetic assets, quotes, and one-minute candles; includes duplicate `TEST` symbols with distinct provider IDs and an unresolved asset mapping. Fixture event time is fixed at `2026-01-01T00:00:00Z`, so its values are normally classified stale. | No account, API key, or network request. | Response attribution: “Synthetic sample data; not a licensed market-data source.” It is test data, not a real quote or a source cleared for redistribution. |
| `demo.seed.v1` | Synthetic database sample; local development only | Three canonical sample assets, synthetic USD snapshots, and 31 complete UTC daily candles, loaded by `db/seeds/market/demo.sql` for read-API demonstrations. | No account, API key, or network request. | Synthetic sample data; not a licensed market-data source. Values are not real prices and must not be used outside local development. |
| `coinlore.v2` | Implemented; selected for private/local use | `/assets/` returns numeric provider IDs, symbols, and names. `/price/` returns exact USD price strings and `meta.synced_at` (provider snapshot time, not an exchange trade time). `/coin/ohlcv/` provides UTC daily USD candles, up to 365 days. Duplicate symbols remain separate provider identities. | No account or API key. Server-side HTTPS requests go only to `api.coinlore.net`; 10-second timeout, 8 MiB response limit, redirects disabled, and one-second request pacing. Transient GET failures may be retried up to three total attempts with jitter; valid `Retry-After` values up to 30 seconds are honored, while longer delays stop retries for that request. Each attempt consumes the shared request budget. After three failed GET operations (each including its bounded retries), an adapter-local breaker opens for 30 seconds and allows one recovery probe; health state is process-local. Quote batches are limited to 100 IDs; candle requests handle one asset. | Official usage page recommends about one request per second and caching reused data, and requires visible “Data provided by CoinLore” attribution. Owner confirmed private/local use. This review does not approve displaying or redistributing data to other users. |

## Phase 6 decisions

- Canonical asset IDs are stable UUIDs; symbols are searchable labels, not unique identifiers.
- Provider IDs and provider asset IDs are retained as source identity. A mapping stays `pending_review` until an explicit review associates it with a canonical asset; an unresolved or rejected mapping cannot normalize into a quote or candle.
- Prices and quantities use decimal strings and exact comparison; provider timestamps must include an RFC3339 timezone and normalize to UTC.
- Quote freshness defaults to fresh through 2 minutes, delayed through 10 minutes, then stale. Events more than 30 seconds in the future are rejected. These are fixture/default policy values, not an approved live provider SLA.
- Invalid observations are rejected and counted in process-local quality counters. Quote and daily candle persistence are implemented in Phase 7; durable quarantine and exported monitoring remain later ingestion/reliability work.
- The development route is `GET /dev/marketdata/fixtures` on the Market Data HTTP listener (`127.0.0.1:8081` by default). It is registered only when `CHIRYPTO_ENVIRONMENT=development`; it is not part of the versioned public REST API.

## CoinLore contract review

- Official API documentation: <https://api.coinlore.com/api/v2/docs/>
- Official usage information: <https://coinlore.com/cryptocurrency-data-api>
- Adapter capability is limited to provider assets, USD quote snapshots, and one-asset-at-a-time daily USD candles. Candle results are filtered to the requested half-open `[start,end)` window; the close boundary is the next UTC midnight after the provider's daily open timestamp.
- Quote `event_time` carries CoinLore's documented `meta.synced_at` snapshot timestamp. It is not a trade/exchange timestamp; freshness therefore reflects the age of CoinLore's snapshot.
- The adapter enforces a one-second minimum between requests. The opt-in Phase 7 runtime now schedules the collector under a PostgreSQL leadership lock and persists approved quote mappings with the outbox; shared process-local request pacing remains in place.
- The opt-in poll also persists USD `1d` candles only for approved provider mappings. It requests the most recent 364 complete UTC days initially, advances an end-exclusive UTC coverage cursor atomically with candle upserts, and re-requests detected missing opens from the provider's supported recent window. It processes at most ten mappings per poll, retries failed requests after five minutes, and schedules successful mappings for the next UTC day; absent provider bars are not synthesized. Candle rows do not yet emit `market.candle.closed.v1` events; review proposed ADR 0013 for the backfill policy.
- For persisted latest quotes, an observation replaces the current quote for the same canonical asset, currency, and provider only when its `event_time` is strictly newer. Equal-time and older observations are treated as duplicates/out-of-order and do not emit another update event; confirm this source policy before enabling broader use.
- Provider-to-canonical mappings still require explicit review; matching ticker symbols never creates an approved mapping.

## Phase 7 catalog polling

- The CoinLore adapter skips individually invalid asset records and counts them as `invalid_provider_asset`; duplicate valid provider IDs still reject the catalog. Polling is capped at `market.MaxProviderAssetsPerPoll` (20,000 accepted records), and mapping discovery uses transactional batches of 1,000. Repeat discovery advances `last_seen_at` monotonically without changing reviewed status or provider labels.

## Future use review gate

Before displaying CoinLore data to anyone beyond the confirmed private/local use, review the current provider terms for display, attribution, caching, storage/retention, historical use, and redistribution, and record the result. No API credentials are required or stored by this adapter.

## Future provider approval checklist

Before selecting another provider, record the provider’s official documentation and terms/pricing links and confirm:

1. Asset coverage and stable provider identifiers; how duplicate symbols and mapping changes are represented.
2. Quote/candle fields, decimal precision, timestamp meaning/timezone, publication delay, and supported intervals.
3. Authentication requirements, rate limits, quotas, costs, retries, and outage behavior.
4. Required attribution and permitted display, caching, storage, historical retention, and redistribution.
5. Intended audience: private/local use or data displayed to other people.

No account or credential is needed for Phase 6 fixture work. Do not send API keys or secrets in chat or commit them to the repository.