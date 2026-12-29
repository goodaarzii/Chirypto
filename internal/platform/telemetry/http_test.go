package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestInstrumentHTTPHandlerPropagatesContextWithoutRecordingURL(t *testing.T) {
	previousProvider := otel.GetTracerProvider()
	previousPropagator := otel.GetTextMapPropagator()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(exporter)))
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown test tracer provider: %v", err)
		}
		otel.SetTracerProvider(previousProvider)
		otel.SetTextMapPropagator(previousPropagator)
	})

	parentCtx, parent := otel.Tracer("http-middleware-test").Start(context.Background(), "api request")
	parentSpanContext := parent.SpanContext()
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(parentCtx, carrier)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/alerts/opaque-id?access_token=secret", nil)
	request.Header.Set("traceparent", carrier.Get("traceparent"))
	handler := InstrumentHTTPHandler(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		if got := trace.SpanFromContext(request.Context()).SpanContext(); got.TraceID() != parentSpanContext.TraceID() {
			t.Errorf("handler trace ID=%s, want propagated ID %s", got.TraceID(), parentSpanContext.TraceID())
		}
	}), "api")
	handler.ServeHTTP(httptest.NewRecorder(), request)
	parent.End()

	spans := exporter.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("recorded spans = %d, want parent and HTTP server span", len(spans))
	}
	var serverSpan *tracetest.SpanStub
	for index := range spans {
		if spans[index].Name == "api http request" {
			serverSpan = &spans[index]
		}
	}
	if serverSpan == nil || serverSpan.Parent.SpanID() != parentSpanContext.SpanID() {
		t.Fatalf("HTTP server span parent = %+v, want %s", serverSpan, parentSpanContext.SpanID())
	}
	for _, spanAttribute := range serverSpan.Attributes {
		key, value := string(spanAttribute.Key), spanAttribute.Value.AsString()
		if strings.Contains(key, "url") || strings.Contains(value, "opaque-id") || strings.Contains(value, "secret") {
			t.Errorf("HTTP span includes sensitive URL-derived data %q=%q", key, value)
		}
	}
}
