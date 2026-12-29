package observability

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appalertworker "github.com/goodaarzii/Chirypto/internal/app/alertworker"
)

func TestAlertWorkerPrometheusExporterExposesBoundedOutcomes(t *testing.T) {
	metrics, handler, err := NewAlertWorker()
	if err != nil {
		t.Fatalf("create Alert Worker metrics: %v", err)
	}
	t.Cleanup(func() {
		if err := metrics.Shutdown(t.Context()); err != nil {
			t.Errorf("shutdown Alert Worker metrics: %v", err)
		}
	})

	metrics.ObserveProcessing(1250*time.Millisecond, appalertworker.ProcessingSucceeded)
	metrics.ObserveProcessing(10*time.Millisecond, appalertworker.ProcessingFailed)
	metrics.ObserveProcessing(time.Second, appalertworker.ProcessingCanceled)
	metrics.ObserveProcessing(-time.Second, appalertworker.ProcessingFailed)
	metrics.ObserveRetry(appalertworker.RetryScheduled)
	metrics.ObserveRetry(appalertworker.RetryFailed)
	metrics.ObserveRetry(appalertworker.RetryDeadLettered)
	metrics.ObserveAcknowledgement(appalertworker.AcknowledgementSucceeded)
	metrics.ObserveAcknowledgement(appalertworker.AcknowledgementFailed)
	metrics.ObserveNATS("fetch", "canceled", time.Millisecond)

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("metrics endpoint status = %d, want %d", response.Code, http.StatusOK)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read Alert Worker metrics: %v", err)
	}
	text := string(body)
	for _, expected := range []string{
		"alertworker_processing_events_total",
		"alertworker_processing_duration_seconds_bucket",
		"alertworker_retry_actions_total",
		"alertworker_acknowledgements_total",
		"nats_operations_total",
		`outcome="success"`,
		`outcome="failure"`,
		`outcome="canceled"`,
		`outcome="scheduled"`,
		`outcome="dead_lettered"`,
		`operation="fetch"`,
		`outcome="canceled"`,
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("Alert Worker metrics missing %q:\n%s", expected, text)
		}
	}
	if strings.Contains(text, "unknown-event-id") || strings.Contains(text, "private-error-text") {
		t.Fatalf("Alert Worker metrics exposed event identifiers or error text:\n%s", text)
	}
}
