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
	metrics.RecordMarketDataRejected("coinlore.v2", market.RejectionInvalidDecimal)
	metrics.ObserveOutboxRelay(10*time.Millisecond, 1, nil)
	metrics.RecordOutboxRetry()
	metrics.ObserveRetention(ingest.RetentionResult{CandlesDeleted: 3, PublishedOutboxEventsDeleted: 1}, nil)
	metrics.RecordProviderHealth("coinlore.v2", "open", 3)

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
		"outcome=\"success\"",
		"reason=\"invalid_decimal\"",
		"provider=\"coinlore.v2\"",
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("metrics output missing %q:\n%s", expected, text)
		}
	}
	if strings.Contains(text, "provider_asset_id") || strings.Contains(text, "event_body") {
		t.Fatalf("metrics output exposed provider identity or event payload details:\n%s", text)
	}
}
