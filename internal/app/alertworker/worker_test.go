package alertworker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/market"
	"go.opentelemetry.io/otel/trace"
)

func TestWorkerAcknowledgesOnlyAfterSuccessfulPersistence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &eventStoreStub{}
	processor, err := NewProcessor(store, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	parentSpanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}
	parentSpanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: parentSpanID, TraceFlags: trace.FlagsSampled, Remote: true,
	})
	now := time.Now().UTC()
	rule := appalert.Rule{
		ID: uuid.New(), OwnerID: uuid.New(), AssetID: uuid.New(), Type: appalert.PriceAbove,
		Threshold: "2", QuoteCurrency: "USD", CooldownSeconds: appalert.DefaultCooldownSeconds,
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	event, err := appalert.NewRuleUpsertedEvent(uuid.New(), rule)
	if err != nil {
		t.Fatal(err)
	}
	delivery := &deliveryStub{
		subject: event.EventType, body: event.Body,
		traceContext: trace.ContextWithRemoteSpanContext(ctx, parentSpanContext),
		beforeAck:    func() bool { return len(store.ruleChanges) == 1 },
		cancelOnAck:  cancel,
	}
	consumer := &pullConsumerStub{deliveries: []Delivery{delivery}}
	metrics := &workerMetricsObserver{}
	worker, err := NewWorker(consumer, processor, DefaultWorkerConfig(), func(error) {}, metrics)
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatalf("run worker: %v", err)
	}
	if delivery.ackCalls != 1 || delivery.nakCalls != 0 || !delivery.ackAfterPersist {
		t.Fatalf("delivery ack=%d nak=%d after_persist=%t", delivery.ackCalls, delivery.nakCalls, delivery.ackAfterPersist)
	}
	if store.cleanupCalls != 1 || store.cleanupBatchSize != DefaultWorkerConfig().InboxCleanupBatchSize {
		t.Fatalf("inbox cleanup calls=%d batch size=%d", store.cleanupCalls, store.cleanupBatchSize)
	}
	if got := trace.SpanContextFromContext(store.ruleContext); !got.IsValid() || got.TraceID() != traceID || delivery.finishTraceCalls != 1 {
		t.Fatalf("processed event trace=%v, delivery span finish calls=%d", got, delivery.finishTraceCalls)
	}
	if len(metrics.processing) != 1 || metrics.processing[0] != ProcessingSucceeded ||
		len(metrics.acknowledgements) != 1 || metrics.acknowledgements[0] != AcknowledgementSucceeded {
		t.Fatalf("successful processing metrics = %+v", metrics)
	}
}

func TestWorkerNaksProcessingFailuresAndStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	processor, err := NewProcessor(&eventStoreStub{}, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	delivery := &deliveryStub{subject: "market.quote.updated.v1", body: []byte(`{"bad":true}`), cancelOnNak: cancel}
	consumer := &pullConsumerStub{deliveries: []Delivery{delivery}}
	var errorsSeen atomic.Int32
	metrics := &workerMetricsObserver{}
	config := DefaultWorkerConfig()
	worker, err := NewWorker(consumer, processor, config, func(error) { errorsSeen.Add(1) }, metrics)
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatalf("run worker: %v", err)
	}
	if delivery.ackCalls != 0 || delivery.nakCalls != 1 || errorsSeen.Load() != 1 || delivery.nakDelay != config.RetryDelay {
		t.Fatalf("delivery ack=%d nak=%d errors=%d delay=%s", delivery.ackCalls, delivery.nakCalls, errorsSeen.Load(), delivery.nakDelay)
	}
	if len(metrics.processing) != 1 || metrics.processing[0] != ProcessingFailed ||
		len(metrics.retries) != 1 || metrics.retries[0] != RetryScheduled {
		t.Fatalf("failed processing metrics = %+v", metrics)
	}
}

func TestWorkerReportsFetchAndAckErrorsWithoutAcknowledgingEarly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	processor, err := NewProcessor(&eventStoreStub{}, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rule := appalert.Rule{
		ID: uuid.New(), OwnerID: uuid.New(), AssetID: uuid.New(), Type: appalert.PriceAbove,
		Threshold: "2", QuoteCurrency: "USD", CooldownSeconds: appalert.DefaultCooldownSeconds,
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	event, err := appalert.NewRuleUpsertedEvent(uuid.New(), rule)
	if err != nil {
		t.Fatal(err)
	}
	delivery := &deliveryStub{subject: event.EventType, body: event.Body, ackErr: errors.New("ack unavailable"), cancelOnAck: cancel}
	consumer := &pullConsumerStub{deliveries: []Delivery{delivery}, fetchErr: errors.New("temporary fetch error")}
	var errorsSeen atomic.Int32
	metrics := &workerMetricsObserver{}
	worker, err := NewWorker(consumer, processor, DefaultWorkerConfig(), func(error) { errorsSeen.Add(1) }, metrics)
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatalf("run worker: %v", err)
	}
	if consumer.fetchCalls != 2 || delivery.ackCalls != 1 || errorsSeen.Load() != 2 {
		t.Fatalf("fetches=%d ack=%d errors=%d", consumer.fetchCalls, delivery.ackCalls, errorsSeen.Load())
	}
	if len(metrics.processing) != 1 || metrics.processing[0] != ProcessingSucceeded ||
		len(metrics.acknowledgements) != 1 || metrics.acknowledgements[0] != AcknowledgementFailed {
		t.Fatalf("acknowledgement failure metrics = %+v", metrics)
	}
}

func TestWorkerDeadLettersOnlyAfterDurableDeadLetterWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &eventStoreStub{}
	processor, err := NewProcessor(store, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	delivery := &deliveryStub{
		subject: market.QuoteUpdatedEventType, body: []byte(`{"malformed":true}`),
		deliveryCount: DefaultWorkerConfig().MaxDeliveryAttempts, cancelOnTerm: cancel,
	}
	consumer := &pullConsumerStub{deliveries: []Delivery{delivery}}
	var errorsSeen atomic.Int32
	metrics := &workerMetricsObserver{}
	worker, err := NewWorker(consumer, processor, DefaultWorkerConfig(), func(error) { errorsSeen.Add(1) }, metrics)
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatalf("run worker: %v", err)
	}
	if delivery.termCalls != 1 || delivery.nakCalls != 0 || len(store.deadLetters) != 1 ||
		store.deadLetters[0].FailureCode != "invalid_event" || errorsSeen.Load() != 1 {
		t.Fatalf("terms=%d naks=%d dead letters=%+v errors=%d", delivery.termCalls, delivery.nakCalls, store.deadLetters, errorsSeen.Load())
	}
	if len(metrics.processing) != 1 || metrics.processing[0] != ProcessingFailed || len(metrics.retries) != 1 || metrics.retries[0] != RetryDeadLettered {
		t.Fatalf("durable dead-letter metrics = %+v", metrics)
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	store = &eventStoreStub{deadLetterErr: errors.New("database unavailable")}
	processor, err = NewProcessor(store, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	delivery = &deliveryStub{
		subject: market.QuoteUpdatedEventType, body: []byte(`{"malformed":true}`),
		deliveryCount: DefaultWorkerConfig().MaxDeliveryAttempts, cancelOnNak: cancel, nakErr: errors.New("negative acknowledgement unavailable"),
	}
	metrics = &workerMetricsObserver{}
	worker, err = NewWorker(&pullConsumerStub{deliveries: []Delivery{delivery}}, processor, DefaultWorkerConfig(), func(error) {}, metrics)
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatalf("run worker with dead-letter store failure: %v", err)
	}
	if delivery.termCalls != 0 || delivery.nakCalls != 1 || len(store.deadLetters) != 0 {
		t.Fatalf("dead-letter failure terms=%d naks=%d rows=%d", delivery.termCalls, delivery.nakCalls, len(store.deadLetters))
	}
	if len(metrics.processing) != 1 || metrics.processing[0] != ProcessingFailed || len(metrics.retries) != 1 || metrics.retries[0] != RetryFailed {
		t.Fatalf("failed dead-letter/retry metrics = %+v", metrics)
	}
}

func TestWorkerRejectsInvalidConfiguration(t *testing.T) {
	processor, err := NewProcessor(&eventStoreStub{}, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewWorker(&pullConsumerStub{}, processor, WorkerConfig{}, func(error) {}); err == nil {
		t.Fatal("expected invalid worker configuration")
	}
}

type pullConsumerStub struct {
	deliveries []Delivery
	fetchErr   error
	fetchCalls int
	cancel     context.CancelFunc
}

func (c *pullConsumerStub) Fetch(_ context.Context, _ int, _ time.Duration) ([]Delivery, error) {
	c.fetchCalls++
	if c.fetchErr != nil && c.fetchCalls == 1 {
		return nil, c.fetchErr
	}
	return c.deliveries, nil
}

type deliveryStub struct {
	subject          string
	body             []byte
	ackCalls         int
	nakCalls         int
	nakDelay         time.Duration
	nakErr           error
	deliveryCount    uint64
	ackErr           error
	termErr          error
	termCalls        int
	ackAfterPersist  bool
	beforeAck        func() bool
	cancelOnAck      context.CancelFunc
	cancelOnNak      context.CancelFunc
	cancelOnTerm     context.CancelFunc
	traceContext     context.Context
	traceErr         error
	finishTraceCalls int
}

func (d *deliveryStub) Subject() string { return d.subject }

func (d *deliveryStub) Data() []byte { return append([]byte(nil), d.body...) }

func (d *deliveryStub) DeliveryCount() uint64 { return d.deliveryCount }

func (d *deliveryStub) TraceContext() context.Context { return d.traceContext }

func (d *deliveryStub) FinishTrace(err error) {
	d.traceErr = err
	d.finishTraceCalls++
}

func (d *deliveryStub) Ack(context.Context) error {
	d.ackCalls++
	if d.beforeAck != nil {
		d.ackAfterPersist = d.beforeAck()
	}
	if d.cancelOnAck != nil {
		d.cancelOnAck()
	}
	return d.ackErr
}

func (d *deliveryStub) NakWithDelay(delay time.Duration) error {
	d.nakCalls++
	d.nakDelay = delay
	if d.cancelOnNak != nil {
		d.cancelOnNak()
	}
	return d.nakErr
}

func (d *deliveryStub) Term() error {
	d.termCalls++
	if d.cancelOnTerm != nil {
		d.cancelOnTerm()
	}
	return d.termErr
}

type workerMetricsObserver struct {
	processing       []ProcessingOutcome
	retries          []RetryOutcome
	acknowledgements []AcknowledgementOutcome
}

func (m *workerMetricsObserver) ObserveProcessing(_ time.Duration, outcome ProcessingOutcome) {
	m.processing = append(m.processing, outcome)
}

func (m *workerMetricsObserver) ObserveRetry(outcome RetryOutcome) {
	m.retries = append(m.retries, outcome)
}

func (m *workerMetricsObserver) ObserveAcknowledgement(outcome AcknowledgementOutcome) {
	m.acknowledgements = append(m.acknowledgements, outcome)
}
