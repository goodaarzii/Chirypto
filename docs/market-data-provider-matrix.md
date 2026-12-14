# Market-data provider matrix

This document records the source used by the Phase 6 adapter and the review required before connecting a live provider.

| Source | Status | Data / identity | Authentication and network | Attribution, terms, and use |
|---|---|---|---|---|
| `fixture.v1` | Implemented; local development only | Fixed synthetic assets, quotes, and one-minute candles; includes duplicate `TEST` symbols with distinct provider IDs and an unresolved asset mapping. Fixture event time is fixed at `2026-01-01T00:00:00Z`, so its values are normally classified stale. | No account, API key, or network request. | Response attribution: “Synthetic sample data; not a licensed market-data source.” It is test data, not a real quote or a source cleared for redistribution. |
| Live provider | Not selected | Coverage, stable provider asset IDs, quote/candle fields, event-time semantics, freshness, and supported intervals must be checked against its official docs. | Must use an approved server-side adapter with explicit destinations, timeouts, response-size limits, and rate/quota controls. Never put credentials in clients. | Before selection, review official API documentation and current terms/pricing for attribution, display, caching, storage/retention, historical use, and redistribution. Confirm whether the intended product is private or shown to other people. |

## Phase 6 decisions

- Canonical asset IDs are stable UUIDs; symbols are searchable labels, not unique identifiers.
- Provider IDs and provider asset IDs are retained as source identity. A mapping stays `pending_review` until an explicit review associates it with a canonical asset; an unresolved or rejected mapping cannot normalize into a quote or candle.
- Prices and quantities use decimal strings and exact comparison; provider timestamps must include an RFC3339 timezone and normalize to UTC.
- Quote freshness defaults to fresh through 2 minutes, delayed through 10 minutes, then stale. Events more than 30 seconds in the future are rejected. These are fixture/default policy values, not an approved live provider SLA.
- Invalid observations are rejected and counted in process-local quality counters. Durable quarantine, exported monitoring, and ingestion persistence belong to later ingestion/reliability work.
- The development route is `GET /dev/marketdata/fixtures` on the Market Data HTTP listener (`127.0.0.1:8081` by default). It is registered only when `CHIRYPTO_ENVIRONMENT=development`; it is not part of the versioned public REST API.

## Live-provider approval checklist

Before implementing a live adapter, record the provider’s official documentation and terms/pricing links and confirm:

1. Asset coverage and stable provider identifiers; how duplicate symbols and mapping changes are represented.
2. Quote/candle fields, decimal precision, timestamp meaning/timezone, publication delay, and supported intervals.
3. Authentication requirements, rate limits, quotas, costs, retries, and outage behavior.
4. Required attribution and permitted display, caching, storage, historical retention, and redistribution.
5. Intended audience: private/local use or data displayed to other people.

No account or credential is needed for Phase 6 fixture work. Do not send API keys or secrets in chat or commit them to the repository.