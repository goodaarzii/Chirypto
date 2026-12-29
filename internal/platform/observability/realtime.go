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

type Realtime struct {
	provider          *sdkmetric.MeterProvider
	activeConnections metric.Int64UpDownCounter
	handshakes        metric.Int64Counter
	inboundMessages   metric.Int64Counter
	quoteDeliveries   metric.Int64Counter
	nats              *natsMetrics
}

func NewRealtime() (*Realtime, http.Handler, error) {
	registry := prometheus.NewRegistry()
	exporter, err := otelprometheus.New(otelprometheus.WithRegisterer(registry))
	if err != nil {
		return nil, nil, fmt.Errorf("create realtime Prometheus exporter: %w", err)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(exporter))
	meter := provider.Meter("github.com/goodaarzii/Chirypto/internal/platform/observability")
	metrics := &Realtime{provider: provider}
	if metrics.activeConnections, err = meter.Int64UpDownCounter(
		"realtime_websocket_connections_active",
		metric.WithDescription("Currently active authenticated Realtime WebSocket connections"),
	); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.handshakes, err = meter.Int64Counter(
		"realtime_websocket_handshakes",
		metric.WithDescription("Realtime WebSocket handshake outcomes"),
	); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.inboundMessages, err = meter.Int64Counter(
		"realtime_websocket_messages",
		metric.WithDescription("Inbound Realtime WebSocket application messages by bounded type"),
	); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.quoteDeliveries, err = meter.Int64Counter(
		"realtime_websocket_quote_deliveries",
		metric.WithDescription("Realtime quote delivery outcomes"),
	); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	if metrics.nats, err = newNATSMetrics(meter); err != nil {
		return nil, nil, closeMeterProvider(provider, err)
	}
	return metrics, promhttp.HandlerFor(registry, promhttp.HandlerOpts{}), nil
}

func (m *Realtime) Shutdown(ctx context.Context) error {
	if m == nil || m.provider == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("realtime metrics shutdown context is required")
	}
	return m.provider.Shutdown(ctx)
}

func (m *Realtime) ObserveNATS(operation, outcome string, duration time.Duration) {
	if m != nil {
		m.nats.observe(operation, outcome, duration)
	}
}

func (m *Realtime) RecordHandshake(outcome string) {
	if m == nil {
		return
	}
	m.handshakes.Add(context.Background(), 1, metric.WithAttributes(attribute.String("outcome", boundedRealtimeHandshakeOutcome(outcome))))
}

func (m *Realtime) ConnectionOpened() {
	if m != nil {
		m.activeConnections.Add(context.Background(), 1)
	}
}

func (m *Realtime) ConnectionClosed() {
	if m != nil {
		m.activeConnections.Add(context.Background(), -1)
	}
}

func (m *Realtime) RecordInboundMessage(messageType string) {
	if m == nil {
		return
	}
	m.inboundMessages.Add(context.Background(), 1, metric.WithAttributes(attribute.String("type", boundedRealtimeMessageType(messageType))))
}

func (m *Realtime) RecordQuoteDelivery(outcome string) {
	if m == nil {
		return
	}
	m.quoteDeliveries.Add(context.Background(), 1, metric.WithAttributes(attribute.String("outcome", boundedRealtimeQuoteOutcome(outcome))))
}

func boundedRealtimeHandshakeOutcome(value string) string {
	switch value {
	case "accepted", "query_rejected", "origin_rejected", "unauthorized", "unavailable", "upgrade_failed", "rate_limited", "rate_limit_unavailable", "ticket_unavailable", "connection_limited", "connection_limit_unavailable":
		return value
	default:
		return "unknown"
	}
}

func boundedRealtimeMessageType(value string) string {
	switch value {
	case "ping", "subscribe", "unsubscribe":
		return value
	default:
		return "unknown"
	}
}

func boundedRealtimeQuoteOutcome(value string) string {
	switch value {
	case "sent", "failed":
		return value
	default:
		return "unknown"
	}
}
