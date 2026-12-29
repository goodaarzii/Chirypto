package messaging

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestPublishValidatesQuoteEventBeforeConnection(t *testing.T) {
	tests := []struct {
		name      string
		subject   string
		messageID string
		body      []byte
	}{
		{name: "unsupported subject", subject: "market.anything.v1", messageID: uuid.NewString(), body: []byte(`{}`)},
		{name: "unsupported alert subject", subject: "app.alert_rule.unknown.v1", messageID: uuid.NewString(), body: []byte(`{}`)},
		{name: "invalid message ID", subject: "market.quote.updated.v1", messageID: "not-a-uuid", body: []byte(`{}`)},
		{name: "empty body", subject: "market.quote.updated.v1", messageID: uuid.NewString()},
		{name: "oversized body", subject: "market.quote.updated.v1", messageID: uuid.NewString(), body: make([]byte, 64*1024+1)},
	}
	client := &Client{}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := client.Publish(context.Background(), test.subject, test.messageID, test.body); err == nil {
				t.Fatal("expected invalid publish request to be rejected before connecting")
			}
		})
	}
}

func TestPublishAllowsDocumentedAlertRuleSubjectsBeforeConnection(t *testing.T) {
	client := &Client{}
	for _, subject := range []string{AlertRuleUpsertedSubject, AlertRuleDeletedSubject} {
		err := client.Publish(context.Background(), subject, uuid.NewString(), []byte(`{}`))
		if err == nil || err.Error() != "NATS client is not initialized" {
			t.Errorf("publish subject %q error=%v, want initialized client error", subject, err)
		}
	}
}

func TestNewAlertWorkerPullConsumerValidatesBeforeBrokerUse(t *testing.T) {
	client := &Client{}
	for _, batchSize := range []int{0, 101} {
		if _, err := client.NewAlertWorkerPullConsumer(context.Background(), batchSize); err == nil {
			t.Errorf("batch size %d was accepted", batchSize)
		}
	}
	if _, err := client.NewAlertWorkerPullConsumer(context.Background(), 10); err == nil || err.Error() != "NATS client is not initialized" {
		t.Fatalf("uninitialized consumer error=%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.NewAlertWorkerPullConsumer(ctx, 10); err == nil || err != context.Canceled {
		t.Fatalf("canceled consumer setup error=%v", err)
	}
}

func TestNewAlertHistoryPullConsumerValidatesBeforeBrokerUse(t *testing.T) {
	client := &Client{}
	for _, batchSize := range []int{0, 101} {
		if _, err := client.NewAlertHistoryPullConsumer(context.Background(), batchSize); err == nil {
			t.Errorf("batch size %d was accepted", batchSize)
		}
	}
	if _, err := client.NewAlertHistoryPullConsumer(context.Background(), 10); err == nil || err.Error() != "NATS client is not initialized" {
		t.Fatalf("uninitialized consumer error=%v", err)
	}
}

func TestPublishRejectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	observer := &natsObserverStub{}
	err := (&Client{observer: observer}).Publish(ctx, "market.quote.updated.v1", uuid.NewString(), []byte(`{}`))
	if err != context.Canceled {
		t.Fatalf("publish error = %v, want context cancellation", err)
	}
	if len(observer.entries) != 1 || observer.entries[0] != (natsObservation{operation: "publish", outcome: "canceled"}) {
		t.Fatalf("canceled publish metric = %+v", observer.entries)
	}
}

func TestNATSPropagationConnectsProducerAndConsumerSpans(t *testing.T) {
	if got := boundedNATSSubject("user.private.event.123"); got != "other" {
		t.Fatalf("unrecognized NATS subject label = %q, want other", got)
	}
	previousProvider := otel.GetTracerProvider()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(exporter)))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown test tracer provider: %v", err)
		}
		otel.SetTracerProvider(previousProvider)
	})

	parentCtx, parent := otel.Tracer("nats-propagation-test").Start(context.Background(), "api request")
	producerCtx, producer := startNATSMessageSpan(parentCtx, "", MarketQuoteUpdatedSubject, trace.SpanKindProducer, "publish")
	headers := nats.Header{}
	propagation.TraceContext{}.Inject(producerCtx, natsHeaderCarrier{header: headers})
	producerSpanContext := producer.SpanContext()
	producer.End()
	if headers.Get("traceparent") == "" || headers.Get("baggage") != "" {
		t.Fatalf("NATS headers have unexpected propagation fields: %v", headers)
	}

	consumerCtx := propagation.TraceContext{}.Extract(context.Background(), natsHeaderCarrier{header: headers})
	_, consumer := startNATSMessageSpan(consumerCtx, "", MarketQuoteUpdatedSubject, trace.SpanKindConsumer, "process")
	consumerSpanContext := consumer.SpanContext()
	consumer.End()
	parentSpanContext := parent.SpanContext()
	parent.End()

	spans := exporter.GetSpans()
	if len(spans) != 3 {
		t.Fatalf("recorded spans = %d, want parent, producer, and consumer", len(spans))
	}
	if producerSpanContext.TraceID() != parentSpanContext.TraceID() || consumerSpanContext.TraceID() != parentSpanContext.TraceID() {
		t.Fatalf("span trace IDs are disconnected: parent=%s producer=%s consumer=%s", parentSpanContext.TraceID(), producerSpanContext.TraceID(), consumerSpanContext.TraceID())
	}
	var producerSpan, consumerSpan *tracetest.SpanStub
	for index := range spans {
		switch spans[index].Name {
		case "nats publish":
			producerSpan = &spans[index]
		case "nats process":
			consumerSpan = &spans[index]
		}
	}
	if producerSpan == nil || consumerSpan == nil {
		t.Fatalf("recorded spans missing NATS operations: %+v", spans)
	}
	if producerSpan.Parent.SpanID() != parentSpanContext.SpanID() || consumerSpan.Parent.SpanID() != producerSpan.SpanContext.SpanID() {
		t.Fatalf("span parentage is disconnected: parent=%s producer=%s consumer=%s", parentSpanContext.SpanID(), producerSpan.Parent.SpanID(), consumerSpan.Parent.SpanID())
	}
	for _, span := range spans {
		for _, attribute := range span.Attributes {
			if attribute.Key == "messaging.message.id" || attribute.Key == "messaging.message.payload" || attribute.Key == "user.id" {
				t.Errorf("span %q includes a prohibited attribute %q", span.Name, attribute.Key)
			}
		}
	}
}

func TestNATSOperationsReportFixedOutcomes(t *testing.T) {
	observer := &natsObserverStub{}
	client := &Client{observer: observer}
	if err := client.Publish(context.Background(), MarketQuoteUpdatedSubject, uuid.NewString(), []byte(`{}`)); err == nil {
		t.Fatal("publish with an uninitialized connection unexpectedly succeeded")
	}
	if _, err := client.NewAlertWorkerPullConsumer(context.Background(), 10); err == nil {
		t.Fatal("consumer setup with an uninitialized connection unexpectedly succeeded")
	}
	if _, err := (&AlertWorkerPullConsumer{observer: observer}).Fetch(context.Background(), 10, time.Second); err == nil {
		t.Fatal("fetch with an uninitialized consumer unexpectedly succeeded")
	}
	if err := (alertWorkerNATSDelivery{observer: observer}).Ack(context.Background()); err == nil {
		t.Fatal("acknowledgement with an empty delivery unexpectedly succeeded")
	}
	if err := (alertWorkerNATSDelivery{observer: observer}).NakWithDelay(time.Second); err == nil {
		t.Fatal("negative acknowledgement with an empty delivery unexpectedly succeeded")
	}
	if err := (alertWorkerNATSDelivery{observer: observer}).Term(); err == nil {
		t.Fatal("termination with an empty delivery unexpectedly succeeded")
	}
	if _, err := client.Subscribe(context.Background(), MarketQuoteUpdatedSubject, func(context.Context, []byte) {}); err == nil {
		t.Fatal("subscription with an uninitialized connection unexpectedly succeeded")
	}

	wantOperations := []string{"publish", "consumer_setup", "fetch", "ack", "nak", "term", "subscribe"}
	if len(observer.entries) != len(wantOperations) {
		t.Fatalf("NATS metric observations = %+v, want %d operations", observer.entries, len(wantOperations))
	}
	for index, expectedOperation := range wantOperations {
		if observer.entries[index] != (natsObservation{operation: expectedOperation, outcome: "failure"}) {
			t.Errorf("NATS observation %d = %+v, want %s/failure", index, observer.entries[index], expectedOperation)
		}
	}
}

func TestSubscribeValidatesBeforeConnection(t *testing.T) {
	client := &Client{}
	handler := func(context.Context, []byte) {}
	tests := []struct {
		name    string
		subject string
		handler func(context.Context, []byte)
	}{
		{name: "unsupported subject", subject: "market.anything.v1", handler: handler},
		{name: "missing handler", subject: MarketQuoteUpdatedSubject},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := client.Subscribe(context.Background(), test.subject, test.handler); err == nil {
				t.Fatal("expected invalid subscription request to be rejected")
			}
		})
	}
	if _, err := client.Subscribe(context.Background(), MarketQuoteUpdatedSubject, handler); err == nil {
		t.Fatal("expected uninitialized NATS connection to be rejected")
	}
}

func TestSubscribeRejectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&Client{}).Subscribe(ctx, MarketQuoteUpdatedSubject, func(context.Context, []byte) {})
	if err != context.Canceled {
		t.Fatalf("subscribe error = %v, want context cancellation", err)
	}
}

func TestDefaultSettingsRetryNATSReconnectsUntilClosed(t *testing.T) {
	settings := DefaultSettings()
	if settings.MaxReconnects != -1 {
		t.Fatalf("default maximum reconnects = %d, want -1 (unlimited)", settings.MaxReconnects)
	}
	if err := validateSettings(settings); err != nil {
		t.Fatalf("validate default NATS settings: %v", err)
	}
}

func TestValidateSettingsRejectsUnsupportedNegativeReconnectCount(t *testing.T) {
	settings := DefaultSettings()
	settings.MaxReconnects = -2
	if err := validateSettings(settings); err == nil {
		t.Fatal("expected reconnect counts below the unlimited sentinel to be rejected")
	}
}

type natsObservation struct {
	operation string
	outcome   string
}

type natsObserverStub struct {
	entries []natsObservation
}

func (o *natsObserverStub) ObserveNATS(operation, outcome string, _ time.Duration) {
	o.entries = append(o.entries, natsObservation{operation: operation, outcome: outcome})
}
