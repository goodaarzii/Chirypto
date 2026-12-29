package observability

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	otelprometheus "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/ingest"
)

type MarketData struct {
	provider *sdkmetric.MeterProvider

	polls                  metric.Int64Counter
	pollDuration           metric.Float64Histogram
	recordsPersisted       metric.Int64Counter
	qualityRejections      metric.Int64Counter
	outboxRelayRuns        metric.Int64Counter
	outboxRelayDuration    metric.Float64Histogram
	outboxEventsPublished  metric.Int64Counter
	outboxRetries          metric.Int64Counter
	retentionRuns          metric.Int64Counter
	retentionRowsDeleted   metric.Int64Counter
	providerCircuitState   metric.Int64Gauge
	providerCircuitFailure metric.Int64Gauge
	marketQueryRequests    metric.Int64Counter
	marketQueryDuration    metric.Float64Histogram
	freshnessObservations  metric.Int64Counter
	freshnessAge           metric.Float64Histogram
	nats                   *natsMetrics
}

func NewMarketData() (*MarketData, http.Handler, error) {
	registry := prometheus.NewRegistry()
	exporter, err := otelprometheus.New(otelprometheus.WithRegisterer(registry))
	if err != nil {
		return nil, nil, fmt.Errorf("create market data Prometheus exporter: %w", err)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(exporter))
	meter := provider.Meter("github.com/goodaarzii/Chirypto/internal/platform/observability")
	metrics := &MarketData{provider: provider}
	if metrics.polls, err = meter.Int64Counter("market_ingest_polls", metric.WithDescription("Market Data collection polls by provider and dataset")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.pollDuration, err = meter.Float64Histogram("market_ingest_poll_duration_seconds", metric.WithUnit("s"), metric.WithDescription("Market Data collection poll duration in seconds")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.recordsPersisted, err = meter.Int64Counter("market_ingest_records_persisted", metric.WithDescription("Market Data observations successfully persisted")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.qualityRejections, err = meter.Int64Counter("market_ingest_quality_rejections", metric.WithDescription("Market Data observations rejected by quality validation")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.outboxRelayRuns, err = meter.Int64Counter("market_outbox_relay_runs", metric.WithDescription("Market Data outbox relay iterations")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.outboxRelayDuration, err = meter.Float64Histogram("market_outbox_relay_duration_seconds", metric.WithUnit("s"), metric.WithDescription("Market Data outbox relay iteration duration in seconds")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.outboxEventsPublished, err = meter.Int64Counter("market_outbox_events_published", metric.WithDescription("Market Data outbox events acknowledged by JetStream and marked published")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.outboxRetries, err = meter.Int64Counter("market_outbox_retries", metric.WithDescription("Market Data outbox events scheduled for retry")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.retentionRuns, err = meter.Int64Counter("market_retention_runs", metric.WithDescription("Market Data retention passes")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.retentionRowsDeleted, err = meter.Int64Counter("market_retention_rows_deleted", metric.WithDescription("Market Data candle and published outbox rows deleted by retention")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.providerCircuitState, err = meter.Int64Gauge("market_provider_circuit_state", metric.WithDescription("CoinLore circuit state: 0 closed, 1 half-open, 2 open")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.providerCircuitFailure, err = meter.Int64Gauge("market_provider_circuit_consecutive_failures", metric.WithDescription("Consecutive failed CoinLore operations")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.marketQueryRequests, err = meter.Int64Counter("market_query_requests", metric.WithDescription("Market read query outcomes by operation and cache result")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.marketQueryDuration, err = meter.Float64Histogram("market_query_duration_seconds", metric.WithUnit("s"), metric.WithDescription("Market read query duration in seconds")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.freshnessObservations, err = meter.Int64Counter("market_quote_freshness_observations", metric.WithDescription("Market quote observations by canonical freshness classification and provider")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.freshnessAge, err = meter.Float64Histogram("market_quote_freshness_age_seconds", metric.WithUnit("s"), metric.WithDescription("Market quote age in seconds from event time by canonical freshness classification and provider")); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.nats, err = newNATSMetrics(meter); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	return metrics, promhttp.HandlerFor(registry, promhttp.HandlerOpts{}), nil
}

func closeMeterProvider(provider *sdkmetric.MeterProvider, cause error) error {
	return errors.Join(errors.New("create market data metric instruments"), cause, provider.Shutdown(context.Background()))
}

func (m *MarketData) Shutdown(ctx context.Context) error {
	if m == nil || m.provider == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("market data metrics shutdown context is required")
	}
	return m.provider.Shutdown(ctx)
}

func (m *MarketData) ObserveNATS(operation, outcome string, duration time.Duration) {
	if m != nil {
		m.nats.observe(operation, outcome, duration)
	}
}

func (m *MarketData) ObserveQuoteFreshness(provider market.ProviderID, freshness market.Freshness, age time.Duration) {
	if m == nil {
		return
	}
	freshnessValue := boundedMarketFreshness(freshness)
	if freshnessValue == "unknown" {
		return
	}
	if age < 0 {
		age = 0
	}
	attributes := metric.WithAttributes(
		attribute.String("provider", boundedMarketProvider(provider)),
		attribute.String("freshness", freshnessValue),
	)
	ctx := context.Background()
	m.freshnessObservations.Add(ctx, 1, attributes)
	m.freshnessAge.Record(ctx, age.Seconds(), attributes)
}

func (m *MarketData) ObserveCollection(provider market.ProviderID, dataset string, duration time.Duration, err error) {
	if m == nil || duration < 0 {
		return
	}
	ctx := context.Background()
	attrs := []attribute.KeyValue{
		attribute.String("provider", boundedMarketProvider(provider)),
		attribute.String("dataset", boundedMarketDataset(dataset)),
		attribute.String("outcome", outcome(err)),
	}
	m.polls.Add(ctx, 1, metric.WithAttributes(attrs...))
	m.pollDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(attrs...))
}

func (m *MarketData) ObserveMarketQuery(operation, result, cache string, duration time.Duration) {
	if m == nil || duration < 0 {
		return
	}
	attributes := metric.WithAttributes(
		attribute.String("operation", boundedMarketQueryOperation(operation)),
		attribute.String("outcome", boundedMarketQueryOutcome(result)),
		attribute.String("cache", boundedMarketQueryCache(cache)),
	)
	ctx := context.Background()
	m.marketQueryRequests.Add(ctx, 1, attributes)
	m.marketQueryDuration.Record(ctx, duration.Seconds(), attributes)
}

func boundedMarketQueryOperation(value string) string {
	switch value {
	case "overview", "asset_list", "asset", "quote", "candles", "movers":
		return value
	default:
		return "unknown"
	}
}

func boundedMarketQueryOutcome(value string) string {
	switch value {
	case "success", "failure":
		return value
	default:
		return "unknown"
	}
}

func boundedMarketQueryCache(value string) string {
	switch value {
	case "disabled", "hit", "miss", "read_error", "stale_candidate", "stale", "write_error", "corrupt":
		return value
	default:
		return "unknown"
	}
}

func (m *MarketData) RecordPersisted(provider market.ProviderID, dataset string, count int) {
	if m == nil || count <= 0 {
		return
	}
	m.recordsPersisted.Add(context.Background(), int64(count), metric.WithAttributes(
		attribute.String("provider", boundedMarketProvider(provider)), attribute.String("dataset", boundedMarketDataset(dataset)),
	))
}

func (m *MarketData) RecordMarketDataRejected(provider market.ProviderID, reason market.RejectionReason) {
	if m == nil {
		return
	}
	m.qualityRejections.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("provider", boundedMarketProvider(provider)), attribute.String("reason", boundedMarketRejectionReason(reason)),
	))
}

func (m *MarketData) ObserveOutboxRelay(duration time.Duration, published int, err error) {
	if m == nil || duration < 0 {
		return
	}
	ctx := context.Background()
	attrs := metric.WithAttributes(attribute.String("outcome", outcome(err)))
	m.outboxRelayRuns.Add(ctx, 1, attrs)
	m.outboxRelayDuration.Record(ctx, duration.Seconds(), attrs)
	if published > 0 {
		m.outboxEventsPublished.Add(ctx, int64(published), metric.WithAttributes(attribute.String("event_type", "market.quote.updated.v1")))
	}
}

func (m *MarketData) RecordOutboxRetry() {
	if m != nil {
		m.outboxRetries.Add(context.Background(), 1)
	}
}

func (m *MarketData) ObserveRetention(result ingest.RetentionResult, err error) {
	if m == nil {
		return
	}
	ctx := context.Background()
	m.retentionRuns.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome(err))))
	if result.CandlesDeleted > 0 {
		m.retentionRowsDeleted.Add(ctx, result.CandlesDeleted, metric.WithAttributes(attribute.String("table", "candles")))
	}
	if result.PublishedOutboxEventsDeleted > 0 {
		m.retentionRowsDeleted.Add(ctx, result.PublishedOutboxEventsDeleted, metric.WithAttributes(attribute.String("table", "outbox")))
	}
}

func (m *MarketData) RecordProviderHealth(provider market.ProviderID, state string, consecutiveFailures int) {
	if m == nil || consecutiveFailures < 0 {
		return
	}
	stateValue := int64(-1)
	switch state {
	case "closed":
		stateValue = 0
	case "half_open":
		stateValue = 1
	case "open":
		stateValue = 2
	}
	ctx := context.Background()
	attrs := metric.WithAttributes(attribute.String("provider", boundedMarketProvider(provider)))
	m.providerCircuitState.Record(ctx, stateValue, attrs)
	m.providerCircuitFailure.Record(ctx, int64(consecutiveFailures), attrs)
}

func boundedMarketProvider(provider market.ProviderID) string {
	switch provider {
	case "coinlore.v2", "fixture.v1":
		return string(provider)
	default:
		return "unknown"
	}
}

func boundedMarketDataset(dataset string) string {
	switch dataset {
	case ingest.CollectionQuotes, ingest.CollectionCandles:
		return dataset
	default:
		return "unknown"
	}
}

func boundedMarketRejectionReason(reason market.RejectionReason) string {
	switch reason {
	case market.RejectionInvalidMapping, market.RejectionInvalidDecimal, market.RejectionInvalidCurrency,
		market.RejectionInvalidTime, market.RejectionFutureTime, market.RejectionInvalidQuote,
		market.RejectionInvalidCandle, market.RejectionInvalidProviderAsset:
		return string(reason)
	default:
		return "unknown"
	}
}

func boundedMarketFreshness(freshness market.Freshness) string {
	switch freshness {
	case market.FreshnessFresh, market.FreshnessDelayed, market.FreshnessStale:
		return string(freshness)
	default:
		return "unknown"
	}
}

func outcome(err error) string {
	if err != nil {
		return "failure"
	}
	return "success"
}
