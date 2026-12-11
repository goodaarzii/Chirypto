package httpmiddleware

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func TestMiddlewareGeneratesRequestIDAndPropagatesCorrelationID(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	var gotIDs IDs
	var gotRequestLogger *slog.Logger
	handler := Middleware(logger, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIDs, _ = IDsFromContext(r.Context())
		gotRequestLogger = LoggerFromContext(r.Context(), nil)
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "/health/live?token=do-not-log", nil)
	request.Header.Set(correlationIDHeader, "trace-123")
	request.Header.Set(requestIDHeader, "client-controlled")
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1},
		SpanID:     trace.SpanID{1},
		TraceFlags: trace.FlagsSampled,
	})
	request = request.WithContext(trace.ContextWithSpanContext(request.Context(), spanContext))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	requestID := response.Header().Get(requestIDHeader)
	if len(requestID) != 32 {
		t.Fatalf("request ID = %q, want 32 hexadecimal characters", requestID)
	}
	if response.Header().Get(correlationIDHeader) != "trace-123" {
		t.Errorf("correlation ID = %q, want propagated ID", response.Header().Get(correlationIDHeader))
	}
	if requestID == "client-controlled" || gotIDs.Request != requestID || gotIDs.Correlation != "trace-123" {
		t.Errorf("context IDs = %+v, request ID header = %q", gotIDs, requestID)
	}
	if gotRequestLogger == nil {
		t.Fatal("request-scoped logger was not added to context")
	}
	if response.Code != http.StatusNoContent {
		t.Errorf("status = %d, want %d", response.Code, http.StatusNoContent)
	}
	if strings.Contains(logs.String(), "do-not-log") {
		t.Errorf("request query was logged: %s", logs.String())
	}
	if !strings.Contains(logs.String(), spanContext.TraceID().String()) {
		t.Errorf("trace ID was not included in request log: %s", logs.String())
	}
}

func TestMiddlewareReplacesInvalidCorrelationID(t *testing.T) {
	handler := Middleware(slog.New(slog.NewJSONHandler(io.Discard, nil)), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header[correlationIDHeader] = []string{"bad/id"}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Header().Get(correlationIDHeader) != response.Header().Get(requestIDHeader) {
		t.Errorf("invalid correlation ID was not replaced: request=%q correlation=%q", response.Header().Get(requestIDHeader), response.Header().Get(correlationIDHeader))
	}
}

func TestLoggerFromContextUsesFallback(t *testing.T) {
	fallback := slog.New(slog.NewJSONHandler(io.Discard, nil))
	if got := LoggerFromContext(context.Background(), fallback); got != fallback {
		t.Error("LoggerFromContext did not return the fallback logger")
	}
}
