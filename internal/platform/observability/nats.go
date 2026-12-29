package observability

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type natsMetrics struct {
	operations metric.Int64Counter
	duration   metric.Float64Histogram
}

func newNATSMetrics(meter metric.Meter) (*natsMetrics, error) {
	metrics := &natsMetrics{}
	var err error
	if metrics.operations, err = meter.Int64Counter("nats_operations", metric.WithDescription("NATS operations by fixed operation and outcome")); err != nil {
		return nil, err
	}
	if metrics.duration, err = meter.Float64Histogram("nats_operation_duration_seconds", metric.WithUnit("s"), metric.WithDescription("NATS operation duration in seconds by fixed operation and outcome")); err != nil {
		return nil, err
	}
	return metrics, nil
}

func (m *natsMetrics) observe(operation, outcome string, duration time.Duration) {
	if m == nil || duration < 0 {
		return
	}
	attributes := metric.WithAttributes(
		attribute.String("operation", boundedNATSOperation(operation)),
		attribute.String("outcome", boundedNATSOutcome(outcome)),
	)
	ctx := context.Background()
	m.operations.Add(ctx, 1, attributes)
	m.duration.Record(ctx, duration.Seconds(), attributes)
}

func boundedNATSOperation(operation string) string {
	switch operation {
	case "connect", "health_check", "publish", "consumer_setup", "fetch", "ack", "nak", "term", "subscribe":
		return operation
	default:
		return "unknown"
	}
}

func boundedNATSOutcome(outcome string) string {
	switch outcome {
	case "success", "failure", "canceled":
		return outcome
	default:
		return "unknown"
	}
}
