package observability

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAPIRequestMetricsUseNormalizedRoutesAndBoundedLabels(t *testing.T) {
	metrics, metricsHandler, err := NewAPI()
	if err != nil {
		t.Fatalf("create API metrics: %v", err)
	}
	t.Cleanup(func() {
		if err := metrics.Shutdown(t.Context()); err != nil {
			t.Errorf("shutdown API metrics: %v", err)
		}
	})
	metrics.ObserveNATS("publish", "success", time.Millisecond)
	metrics.ObserveNATS("private-operation-name", "private-error-text", time.Second)

	router := http.NewServeMux()
	router.HandleFunc("GET /api/v1/users/{userID}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	router.HandleFunc("GET /health/live", func(http.ResponseWriter, *http.Request) {})
	handler := metrics.InstrumentHandler(router, router)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/users/user-private-123?token=query-private", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("API response status = %d, want %d", response.Code, http.StatusCreated)
	}
	implicitOK := httptest.NewRecorder()
	handler.ServeHTTP(implicitOK, httptest.NewRequest(http.MethodGet, "/health/live", nil))
	if implicitOK.Code != http.StatusOK {
		t.Fatalf("implicit response status = %d, want %d", implicitOK.Code, http.StatusOK)
	}

	unmatched := httptest.NewRecorder()
	handler.ServeHTTP(unmatched, httptest.NewRequest(http.MethodGet, "/private-path-456", nil))
	if unmatched.Code != http.StatusNotFound {
		t.Fatalf("unmatched response status = %d, want %d", unmatched.Code, http.StatusNotFound)
	}

	metricsResponse := httptest.NewRecorder()
	metricsHandler.ServeHTTP(metricsResponse, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if metricsResponse.Code != http.StatusOK {
		t.Fatalf("metrics endpoint status = %d, want %d", metricsResponse.Code, http.StatusOK)
	}
	body, err := io.ReadAll(metricsResponse.Body)
	if err != nil {
		t.Fatalf("read API metrics: %v", err)
	}
	text := string(body)
	for _, expected := range []string{
		"api_http_requests_total",
		"api_http_request_duration_seconds_bucket",
		"nats_operations_total",
		`operation="publish"`,
		`outcome="success"`,
		`operation="unknown"`,
		`outcome="unknown"`,
		`method="GET"`,
		`route="GET /api/v1/users/{userID}"`,
		`route="GET /health/live"`,
		`route="unmatched"`,
		`status_class="2xx"`,
		`status_class="4xx"`,
	} {
		if !strings.Contains(text, expected) {
			t.Errorf("API metrics missing %q:\n%s", expected, text)
		}
	}
	for _, sensitive := range []string{"user-private-123", "query-private", "private-path-456", "private-operation-name", "private-error-text"} {
		if strings.Contains(text, sensitive) {
			t.Errorf("API metrics exposed request data %q:\n%s", sensitive, text)
		}
	}
	if !strings.Contains(text, "api_http_request_duration_seconds_sum{") {
		t.Errorf("API request duration metric did not contain observations:\n%s", text)
	}
}
