package observability

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRealtimePrometheusExporterExposesBoundedOperationalMetrics(t *testing.T) {
	metrics, handler, err := NewRealtime()
	if err != nil {
		t.Fatalf("create realtime metrics: %v", err)
	}
	t.Cleanup(func() {
		if err := metrics.Shutdown(t.Context()); err != nil {
			t.Errorf("shutdown realtime metrics: %v", err)
		}
	})

	metrics.RecordHandshake("accepted")
	metrics.RecordHandshake("rate_limited")
	metrics.RecordHandshake("rate_limit_unavailable")
	metrics.RecordHandshake("ticket_unavailable")
	metrics.RecordHandshake("connection_limited")
	metrics.RecordHandshake("connection_limit_unavailable")
	metrics.RecordHandshake("unrecognized-outcome-with-sensitive-value")
	metrics.ConnectionOpened()
	metrics.RecordInboundMessage("subscribe")
	metrics.RecordInboundMessage("asset-id-secret")
	metrics.RecordQuoteDelivery("sent")
	metrics.RecordQuoteDelivery("failure-with-event-id-secret")
	metrics.ConnectionClosed()
	metrics.ObserveNATS("subscribe", "failure", time.Millisecond)

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("metrics endpoint status = %d, want %d", response.Code, http.StatusOK)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read metrics response: %v", err)
	}
	text := string(body)
	for _, sample := range []struct {
		name   string
		value  string
		labels []string
	}{
		{name: "realtime_websocket_connections_active", value: "0"},
		{name: "realtime_websocket_handshakes_total", value: "1", labels: []string{`outcome="accepted"`}},
		{name: "realtime_websocket_handshakes_total", value: "1", labels: []string{`outcome="rate_limited"`}},
		{name: "realtime_websocket_handshakes_total", value: "1", labels: []string{`outcome="rate_limit_unavailable"`}},
		{name: "realtime_websocket_handshakes_total", value: "1", labels: []string{`outcome="ticket_unavailable"`}},
		{name: "realtime_websocket_handshakes_total", value: "1", labels: []string{`outcome="connection_limited"`}},
		{name: "realtime_websocket_handshakes_total", value: "1", labels: []string{`outcome="connection_limit_unavailable"`}},
		{name: "realtime_websocket_handshakes_total", value: "1", labels: []string{`outcome="unknown"`}},
		{name: "realtime_websocket_messages_total", value: "1", labels: []string{`type="subscribe"`}},
		{name: "realtime_websocket_messages_total", value: "1", labels: []string{`type="unknown"`}},
		{name: "realtime_websocket_quote_deliveries_total", value: "1", labels: []string{`outcome="sent"`}},
		{name: "realtime_websocket_quote_deliveries_total", value: "1", labels: []string{`outcome="unknown"`}},
		{name: "nats_operations_total", value: "1", labels: []string{`operation="subscribe"`, `outcome="failure"`}},
	} {
		if !hasMetricSample(text, sample.name, sample.value, sample.labels...) {
			t.Errorf("metrics output missing %s sample with value %s and labels %v:\n%s", sample.name, sample.value, sample.labels, text)
		}
	}
	if strings.Contains(text, "asset-id-secret") || strings.Contains(text, "event-id-secret") || strings.Contains(text, "sensitive-value") {
		t.Fatalf("metrics output exposed unbounded input:\n%s", text)
	}
}
