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
)

type API struct {
	provider        *sdkmetric.MeterProvider
	requests        metric.Int64Counter
	requestDuration metric.Float64Histogram
	nats            *natsMetrics
}

func NewAPI() (*API, http.Handler, error) {
	registry := prometheus.NewRegistry()
	exporter, err := otelprometheus.New(otelprometheus.WithRegisterer(registry))
	if err != nil {
		return nil, nil, fmt.Errorf("create API Prometheus exporter: %w", err)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(exporter))
	meter := provider.Meter("github.com/goodaarzii/Chirypto/internal/platform/observability")
	metrics := &API{provider: provider}
	if metrics.requests, err = meter.Int64Counter("api_http_requests", metric.WithDescription("API HTTP requests by normalized route, method, and status class")); err != nil {
		return nil, nil, closeAPIMeterProvider(provider, err)
	}
	if metrics.requestDuration, err = meter.Float64Histogram("api_http_request_duration_seconds", metric.WithUnit("s"), metric.WithDescription("API HTTP request duration in seconds by normalized route, method, and status class")); err != nil {
		return nil, nil, closeAPIMeterProvider(provider, err)
	}
	if metrics.nats, err = newNATSMetrics(meter); err != nil {
		return nil, nil, closeAPIMeterProvider(provider, err)
	}
	return metrics, promhttp.HandlerFor(registry, promhttp.HandlerOpts{}), nil
}

func closeAPIMeterProvider(provider *sdkmetric.MeterProvider, cause error) error {
	return errors.Join(errors.New("create API metric instruments"), cause, provider.Shutdown(context.Background()))
}

func (m *API) Shutdown(ctx context.Context) error {
	if m == nil || m.provider == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("API metrics shutdown context is required")
	}
	return m.provider.Shutdown(ctx)
}

func (m *API) ObserveNATS(operation, outcome string, duration time.Duration) {
	if m != nil {
		m.nats.observe(operation, outcome, duration)
	}
}

func (m *API) InstrumentHandler(routes *http.ServeMux, next http.Handler) http.Handler {
	if m == nil || next == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := "unmatched"
		if routes != nil {
			_, route = routes.Handler(r)
			if route == "" {
				route = "unmatched"
			}
		}
		method := normalizedHTTPMethod(r.Method)
		started := time.Now()
		response := &statusRecorder{ResponseWriter: w}
		defer func() {
			status := httpStatusClass(response.status)
			if response.status == 0 {
				status = httpStatusClass(http.StatusOK)
			}
			attributes := metric.WithAttributes(
				attribute.String("method", method),
				attribute.String("route", route),
				attribute.String("status_class", status),
			)
			m.requests.Add(r.Context(), 1, attributes)
			m.requestDuration.Record(r.Context(), time.Since(started).Seconds(), attributes)
		}()
		next.ServeHTTP(response, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(status int) {
	if w.status == 0 || status >= http.StatusOK {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func (w *statusRecorder) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func normalizedHTTPMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions, http.MethodTrace, http.MethodConnect:
		return method
	default:
		return "other"
	}
}

func httpStatusClass(status int) string {
	switch {
	case status >= 100 && status < 200:
		return "1xx"
	case status >= 200 && status < 300:
		return "2xx"
	case status >= 300 && status < 400:
		return "3xx"
	case status >= 400 && status < 500:
		return "4xx"
	case status >= 500 && status < 600:
		return "5xx"
	default:
		return "unknown"
	}
}
