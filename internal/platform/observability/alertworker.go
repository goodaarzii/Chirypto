package observability

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	appalertworker "github.com/goodaarzii/Chirypto/internal/app/alertworker"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	otelprometheus "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

type AlertWorker struct {
	provider           *sdkmetric.MeterProvider
	processingEvents   metric.Int64Counter
	processingDuration metric.Float64Histogram
	retryActions       metric.Int64Counter
	acknowledgements   metric.Int64Counter
	nats               *natsMetrics
}

func NewAlertWorker() (*AlertWorker, http.Handler, error) {
	registry := prometheus.NewRegistry()
	exporter, err := otelprometheus.New(otelprometheus.WithRegisterer(registry))
	if err != nil {
		return nil, nil, fmt.Errorf("create Alert Worker Prometheus exporter: %w", err)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(exporter))
	meter := provider.Meter("github.com/goodaarzii/Chirypto/internal/platform/observability")
	metrics := &AlertWorker{provider: provider}
	if metrics.processingEvents, err = meter.Int64Counter("alertworker_processing_events", metric.WithDescription("Alert events processed by outcome")); err != nil {
		return nil, nil, closeAlertWorkerMeterProvider(provider, err)
	}
	if metrics.processingDuration, err = meter.Float64Histogram("alertworker_processing_duration_seconds", metric.WithUnit("s"), metric.WithDescription("Alert event processing duration in seconds by outcome")); err != nil {
		return nil, nil, closeAlertWorkerMeterProvider(provider, err)
	}
	if metrics.retryActions, err = meter.Int64Counter("alertworker_retry_actions", metric.WithDescription("Alert event retry and dead-letter actions by outcome")); err != nil {
		return nil, nil, closeAlertWorkerMeterProvider(provider, err)
	}
	if metrics.acknowledgements, err = meter.Int64Counter("alertworker_acknowledgements", metric.WithDescription("Alert event acknowledgements by outcome")); err != nil {
		return nil, nil, closeAlertWorkerMeterProvider(provider, err)
	}
	if metrics.nats, err = newNATSMetrics(meter); err != nil {
		return nil, nil, closeAlertWorkerMeterProvider(provider, err)
	}
	return metrics, promhttp.HandlerFor(registry, promhttp.HandlerOpts{}), nil
}

func closeAlertWorkerMeterProvider(provider *sdkmetric.MeterProvider, cause error) error {
	return errors.Join(errors.New("create Alert Worker metric instruments"), cause, provider.Shutdown(context.Background()))
}

func (m *AlertWorker) Shutdown(ctx context.Context) error {
	if m == nil || m.provider == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("Alert Worker metrics shutdown context is required")
	}
	return m.provider.Shutdown(ctx)
}

func (m *AlertWorker) ObserveNATS(operation, outcome string, duration time.Duration) {
	if m != nil {
		m.nats.observe(operation, outcome, duration)
	}
}

func (m *AlertWorker) ObserveProcessing(duration time.Duration, outcome appalertworker.ProcessingOutcome) {
	if m == nil || duration < 0 {
		return
	}
	attributes := metric.WithAttributes(attribute.String("outcome", processingOutcome(outcome)))
	m.processingEvents.Add(context.Background(), 1, attributes)
	m.processingDuration.Record(context.Background(), duration.Seconds(), attributes)
}

func (m *AlertWorker) ObserveRetry(outcome appalertworker.RetryOutcome) {
	if m == nil {
		return
	}
	m.retryActions.Add(context.Background(), 1, metric.WithAttributes(attribute.String("outcome", retryOutcome(outcome))))
}

func (m *AlertWorker) ObserveAcknowledgement(outcome appalertworker.AcknowledgementOutcome) {
	if m == nil {
		return
	}
	m.acknowledgements.Add(context.Background(), 1, metric.WithAttributes(attribute.String("outcome", acknowledgementOutcome(outcome))))
}

func processingOutcome(outcome appalertworker.ProcessingOutcome) string {
	switch outcome {
	case appalertworker.ProcessingSucceeded:
		return "success"
	case appalertworker.ProcessingFailed:
		return "failure"
	case appalertworker.ProcessingCanceled:
		return "canceled"
	default:
		return "unknown"
	}
}

func retryOutcome(outcome appalertworker.RetryOutcome) string {
	switch outcome {
	case appalertworker.RetryScheduled:
		return "scheduled"
	case appalertworker.RetryFailed:
		return "failed"
	case appalertworker.RetryDeadLettered:
		return "dead_lettered"
	default:
		return "unknown"
	}
}

func acknowledgementOutcome(outcome appalertworker.AcknowledgementOutcome) string {
	switch outcome {
	case appalertworker.AcknowledgementSucceeded:
		return "success"
	case appalertworker.AcknowledgementFailed:
		return "failure"
	default:
		return "unknown"
	}
}
