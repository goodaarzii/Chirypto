package observability

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/ingest"
)

func TestMarketDataPrometheusExporterExposesOperationalMetrics(t *testing.T) {
	metrics, handler, err := NewMarketData()
	if err != nil {
		t.Fatalf("create market data metrics: %v", err)
	}
	t.Cleanup(func() {
		if err := metrics.Shutdown(t.Context()); err != nil {
			t.Errorf("shutdown market data metrics: %v", err)
		}
	})

	metrics.ObserveCollection("coinlore.v2", ingest.CollectionQuotes, 1500*time.Millisecond, nil)
	metrics.RecordPersisted("coinlore.v2", ingest.CollectionQuotes, 2)
	qualityCounters := market.NewQualityCounters()
	qualityObserver := market.CombineQualityObservers(qualityCounters, metrics)
	qualityObserver.RecordMarketDataRejected("coinlore.v2", market.RejectionInvalidDecimal)
	qualityObserver.RecordMarketDataRejected("coinlore.v2", market.RejectionInvalidProviderAsset)
	if got := qualityCounters.Snapshot()[market.ProviderID("coinlore.v2")][market.RejectionInvalidDecimal]; got != 1 {
		t.Fatalf("quality rejection counter = %d, want 1", got)
	}
	if got := qualityCounters.Snapshot()[market.ProviderID("coinlore.v2")][market.RejectionInvalidProviderAsset]; got != 1 {
		t.Fatalf("invalid provider asset counter = %d, want 1", got)
	}
	metrics.ObserveOutboxRelay(10*time.Millisecond, 1, nil)
	metrics.RecordOutboxRetry()
	metrics.ObserveRetention(ingest.RetentionResult{CandlesDeleted: 3, PublishedOutboxEventsDeleted: 1}, nil)
	metrics.RecordProviderHealth("coinlore.v2", "open", 3)
	metrics.RecordProviderHealth("coinlore.v2", "closed", 0)
	metrics.ObserveMarketQuery("overview", "success", "hit", 10*time.Millisecond)
	metrics.ObserveMarketQuery("asset_id:secret", "unexpected", "provider_private", 20*time.Millisecond)

	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("metrics endpoint status = %d, want %d", response.Code, http.StatusOK)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read metrics response: %v", err)
	}
	text := string(body)
	for _, expected := range []string{
		"market_ingest_polls_total",
		"market_ingest_poll_duration_seconds",
		"market_ingest_records_persisted_total",
		"market_ingest_quality_rejections_total",
		"market_outbox_relay_runs_total",
		"market_outbox_events_published_total",
		"market_outbox_retries_total",
		"market_retention_rows_deleted_total",
		"market_provider_circuit_state",
		"market_query_requests_total",
		"market_query_duration_seconds",
		"outcome=\"success\"",
		"operation=\"overview\"",
		"cache=\"hit\"",
		"operation=\"unknown\"",
		"outcome=\"unknown\"",
		"cache=\"unknown\"",
		"reason=\"invalid_decimal\"",
		"reason=\"invalid_provider_asset\"",
		"provider=\"coinlore.v2\"",
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("metrics output missing %q:\n%s", expected, text)
		}
	}
	for _, sample := range []struct {
		name   string
		value  string
		labels []string
	}{
		{name: "market_ingest_quality_rejections_total", value: "1", labels: []string{`provider="coinlore.v2"`, `reason="invalid_decimal"`}},
		{name: "market_ingest_quality_rejections_total", value: "1", labels: []string{`provider="coinlore.v2"`, `reason="invalid_provider_asset"`}},
		{name: "market_provider_circuit_state", value: "0", labels: []string{`provider="coinlore.v2"`}},
		{name: "market_provider_circuit_consecutive_failures", value: "0", labels: []string{`provider="coinlore.v2"`}},
	} {
		if !hasMetricSample(text, sample.name, sample.value, sample.labels...) {
			t.Errorf("metrics output missing %s sample with value %s and labels %v:\n%s", sample.name, sample.value, sample.labels, text)
		}
	}
	if strings.Contains(text, "provider_asset_id") || strings.Contains(text, "event_body") ||
		strings.Contains(text, "asset_id:secret") || strings.Contains(text, "provider_private") {
		t.Fatalf("metrics output exposed provider identity or event payload details:\n%s", text)
	}
}

func hasMetricSample(metricsText, name, value string, labels ...string) bool {
	for _, line := range strings.Split(metricsText, "\n") {
		if !strings.HasPrefix(line, name+"{") || !strings.HasSuffix(line, " "+value) {
			continue
		}
		matchesLabels := true
		for _, label := range labels {
			if !strings.Contains(line, label) {
				matchesLabels = false
				break
			}
		}
		if matchesLabels {
			return true
		}
	}
	return false
}
