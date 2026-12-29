# Phase 15 SLI/SLO proposal

**Status:** Draft for owner review. Candidate objectives below are not approved or adopted.

## Scope and guardrails

This proposal uses the existing API and Market Data metrics for an initial local evaluation. It does not adopt targets, define alert thresholds, change application behavior, or claim production reliability. Separate local Prometheus operational rules use provisional thresholds; they do not implement SLO or error-budget alerting. The candidate percentages are discussion values, not targets derived from measured traffic or an availability commitment.

The local Prometheus TSDB is bounded to seven days and 1 GB; the size limit can shorten the available history below seven days. A seven-day rolling window is therefore only a local pilot window, not a durable operational SLO period. A longer production window requires an approved telemetry retention and storage design.

Missing samples, a zero denominator, or a down scrape target mean **no data**, not 100% success. Scrape health (`up`) is a separate observability-coverage signal and is not included in request-based service SLIs. Current local verification had no host application processes running, so the service targets were down and no real service baseline was available.

## Candidate objectives

| Service objective | SLI definition | Candidate objective and window | Error budget |
|---|---|---|---|
| Public API availability | Eligible API responses in `2xx` or `3xx` divided by eligible responses in `2xx`, `3xx`, or `5xx`. Exclude `4xx` caller errors and the startup/live/ready health routes. | At least 99.5% over a rolling 7 days. | At most 0.5% of eligible requests may be unsuccessful. This is request-based, not a promise of equivalent continuous uptime. |
| Public API latency | Eligible `2xx`/`3xx` API responses completed within 500 ms divided by eligible `2xx`/`3xx` responses. | At least 95% within 500 ms over a rolling 7 days. | At most 5% of eligible successful responses may exceed 500 ms. |
| Market Data read success | Successful instrumented read-through query outcomes divided by all instrumented outcomes. Stale-if-error fallback results are recorded as successful reads and freshness is evaluated separately. | At least 99.5% over a rolling 7 days. | At most 0.5% of instrumented read-through outcomes may fail. |
| Quote freshness on reads | Freshness observations classified `fresh` divided by all recorded freshness observations from successful quote reads. The existing policy classifies age through 2 minutes as fresh, through 10 minutes as delayed, and older as stale. | At least 95% fresh over a rolling 7 days. | At most 5% of recorded successful quote reads may be delayed or stale. |

### PromQL candidates

These expressions use the metric names and bounded labels already exported by the services. The health-route matcher follows the API `ServeMux` route labels.

API availability:

```promql
sum(increase(api_http_requests_total{route!~"GET /health/(startup|live|ready)",status_class=~"2xx|3xx"}[7d]))
/
sum(increase(api_http_requests_total{route!~"GET /health/(startup|live|ready)",status_class=~"2xx|3xx|5xx"}[7d]))
```

API latency:

```promql
sum(increase(api_http_request_duration_seconds_bucket{le="0.5",route!~"GET /health/(startup|live|ready)",status_class=~"2xx|3xx"}[7d]))
/
sum(increase(api_http_request_duration_seconds_count{route!~"GET /health/(startup|live|ready)",status_class=~"2xx|3xx"}[7d]))
```

Market Data read success:

```promql
sum(increase(market_query_requests_total{outcome="success"}[7d]))
/
sum(increase(market_query_requests_total[7d]))
```

Fresh quote reads:

```promql
sum(increase(market_quote_freshness_observations_total{freshness="fresh"}[7d]))
/
sum(increase(market_quote_freshness_observations_total[7d]))
```

If the denominator is zero or the service series are absent, render the SLI as unavailable; do not substitute zero or one. Do not aggregate unrelated SLI values into one score.

## Signals not yet suitable for end-user objectives

- **Alert Worker:** processing success is counted per delivery attempt before the separate acknowledgement result. The current metrics do not measure event age/consumer lag or end-to-end completion time, and retries can produce multiple attempts for one event. Use processing, retry, dead-letter, and acknowledgement metrics diagnostically until durable end-to-end latency/lag is measured.
- **Realtime:** `sent` means the server-side WebSocket write succeeded, not that a client received or applied the quote. Handshake outcomes also include expected authentication and rate-limit rejections. These are operational indicators, not a client delivery SLO.
- **NATS and provider polling:** operation outcomes and poll success help diagnose dependencies, but neither proves that a business event completed or that users received fresh data. Use the Market Data query and freshness indicators for those user-facing aspects.
- **Market Data freshness:** the observer runs only for successful `GetQuote` reads. This is weighted by quote-read traffic and does not measure freshness for every asset or provider inventory; query failures are covered separately by the read-success SLI.

## Error-budget interpretation and review

For each request- or observation-based SLI, the candidate allowed bad-event count is `eligible events × (1 − target)` over the same rolling window. Budgets are informational only in this draft: there is no release freeze, paging policy, or automated enforcement. The separate local operational thresholds are not derived from these candidate objectives; SLO/burn-rate alerts and any production paging policy require approved SLOs.

Owner review is needed for the candidate percentages, the seven-day pilot window, the `4xx` and health-route exclusions, and whether stale-if-error reads should count as successful Market Data reads when freshness is tracked separately. Revisit the candidates after representative service traffic is available; production retention, deployment, and objective attainment remain unverified.