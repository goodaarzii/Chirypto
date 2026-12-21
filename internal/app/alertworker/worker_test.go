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
)

func TestWorkerAcknowledgesOnlyAfterSuccessfulPersistence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &eventStoreStub{}
	processor, err := NewProcessor(store, nil, time.Now)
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
	delivery := &deliveryStub{
		subject: event.EventType, body: event.Body,
		beforeAck:   func() bool { return len(store.ruleChanges) == 1 },
		cancelOnAck: cancel,
	}
	consumer := &pullConsumerStub{deliveries: []Delivery{delivery}}
	worker, err := NewWorker(consumer, processor, DefaultWorkerConfig(), func(error) {})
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
	config := DefaultWorkerConfig()
	worker, err := NewWorker(consumer, processor, config, func(error) { errorsSeen.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatalf("run worker: %v", err)
	}
	if delivery.ackCalls != 0 || delivery.nakCalls != 1 || errorsSeen.Load() != 1 || delivery.nakDelay != config.RetryDelay {
		t.Fatalf("delivery ack=%d nak=%d errors=%d delay=%s", delivery.ackCalls, delivery.nakCalls, errorsSeen.Load(), delivery.nakDelay)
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
	worker, err := NewWorker(consumer, processor, DefaultWorkerConfig(), func(error) { errorsSeen.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatalf("run worker: %v", err)
	}
	if consumer.fetchCalls != 2 || delivery.ackCalls != 1 || errorsSeen.Load() != 2 {
		t.Fatalf("fetches=%d ack=%d errors=%d", consumer.fetchCalls, delivery.ackCalls, errorsSeen.Load())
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
	worker, err := NewWorker(consumer, processor, DefaultWorkerConfig(), func(error) { errorsSeen.Add(1) })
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

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	store = &eventStoreStub{deadLetterErr: errors.New("database unavailable")}
	processor, err = NewProcessor(store, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	delivery = &deliveryStub{
		subject: market.QuoteUpdatedEventType, body: []byte(`{"malformed":true}`),
		deliveryCount: DefaultWorkerConfig().MaxDeliveryAttempts, cancelOnNak: cancel,
	}
	worker, err = NewWorker(&pullConsumerStub{deliveries: []Delivery{delivery}}, processor, DefaultWorkerConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Run(ctx); err != nil {
		t.Fatalf("run worker with dead-letter store failure: %v", err)
	}
	if delivery.termCalls != 0 || delivery.nakCalls != 1 || len(store.deadLetters) != 0 {
		t.Fatalf("dead-letter failure terms=%d naks=%d rows=%d", delivery.termCalls, delivery.nakCalls, len(store.deadLetters))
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
	subject         string
	body            []byte
	ackCalls        int
	nakCalls        int
	nakDelay        time.Duration
	deliveryCount   uint64
	ackErr          error
	termErr         error
	termCalls       int
	ackAfterPersist bool
	beforeAck       func() bool
	cancelOnAck     context.CancelFunc
	cancelOnNak     context.CancelFunc
	cancelOnTerm    context.CancelFunc
}

func (d *deliveryStub) Subject() string { return d.subject }

func (d *deliveryStub) Data() []byte { return append([]byte(nil), d.body...) }

func (d *deliveryStub) DeliveryCount() uint64 { return d.deliveryCount }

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
	return nil
}

func (d *deliveryStub) Term() error {
	d.termCalls++
	if d.cancelOnTerm != nil {
		d.cancelOnTerm()
	}
	return d.termErr
}
