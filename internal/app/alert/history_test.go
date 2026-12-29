package alert

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
)

func TestHistoryProjectorPassesValidatedEventDigestToStore(t *testing.T) {
	storedAt := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	store := &historyRepositoryStub{}
	projector, err := NewHistoryProjector(store, func() time.Time { return storedAt })
	if err != nil {
		t.Fatal(err)
	}
	trigger := historyTestTrigger()
	event, err := NewTriggerOutboxEvent(uuid.New(), trigger)
	if err != nil {
		t.Fatal(err)
	}
	if err := projector.Process(context.Background(), event.EventType, event.Body); err != nil {
		t.Fatalf("process alert trigger event: %v", err)
	}
	if len(store.events) != 1 || store.events[0].EventID != event.ID ||
		store.events[0].Trigger == nil || store.events[0].Trigger.ID != trigger.ID ||
		store.hashes[0] != sha256.Sum256(event.Body) || !store.processedAt.Equal(storedAt) {
		t.Fatalf("stored events=%+v processed_at=%s", store.events, store.processedAt)
	}
}

func TestHistoryProjectorRejectsMismatchedSubjectAndPropagatesStoreFailure(t *testing.T) {
	store := &historyRepositoryStub{}
	projector, err := NewHistoryProjector(store, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	event, err := NewTriggerOutboxEvent(uuid.New(), historyTestTrigger())
	if err != nil {
		t.Fatal(err)
	}
	if err := projector.Process(context.Background(), NotificationDeliveryEventType, event.Body); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("mismatched subject error=%v", err)
	}
	if len(store.events) != 0 {
		t.Fatalf("mismatched event reached storage: %d", len(store.events))
	}
	store.err = errors.New("database unavailable")
	if err := projector.Process(context.Background(), event.EventType, event.Body); err == nil {
		t.Fatal("expected store failure")
	}
}

func TestHistoryProjectorAcceptsNotificationStateEvent(t *testing.T) {
	store := &historyRepositoryStub{}
	projector, err := NewHistoryProjector(store, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	update := NotificationUpdate{
		ID: uuid.New(), TriggerID: uuid.New(), AlertRuleID: uuid.New(), OwnerID: uuid.New(),
		Status: NotificationNotConfigured, Revision: 1, LastErrorCode: NotificationProviderNotConfigured,
		UpdatedAt: time.Now().UTC(),
	}
	event, err := NewNotificationUpdateOutboxEvent(uuid.New(), update)
	if err != nil {
		t.Fatal(err)
	}
	if err := projector.Process(context.Background(), event.EventType, event.Body); err != nil {
		t.Fatalf("process notification event: %v", err)
	}
	if len(store.events) != 1 || store.events[0].Notification == nil || store.events[0].Notification.ID != update.ID {
		t.Fatalf("stored notification event=%+v", store.events)
	}
}

func TestHistoryProjectorBuildsMetadataOnlyDeadLetter(t *testing.T) {
	store := &historyRepositoryStub{}
	projector, err := NewHistoryProjector(store, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"event_id":"not-a-uuid"}`)
	if err := projector.DeadLetter(context.Background(), TriggerEventType, body, 12, "invalid_event", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if len(store.deadLetters) != 1 || store.deadLetters[0].EventID != uuid.Nil || store.deadLetters[0].DeliveryCount != 12 ||
		store.deadLetters[0].FailureCode != "invalid_event" || store.deadLetters[0].BodySHA256 != sha256.Sum256(body) {
		t.Fatalf("history dead letters=%+v", store.deadLetters)
	}
}

func TestHistoryRunnerProcessesAndAcknowledgesUnderEventTraceContext(t *testing.T) {
	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	parentSpanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}
	parent := trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: parentSpanID, TraceFlags: trace.FlagsSampled, Remote: true})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &historyRepositoryStub{}
	projector, err := NewHistoryProjector(store, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	event, err := NewTriggerOutboxEvent(uuid.New(), historyTestTrigger())
	if err != nil {
		t.Fatal(err)
	}
	delivery := &historyDeliveryStub{
		subject: event.EventType, body: event.Body,
		traceContext: trace.ContextWithRemoteSpanContext(ctx, parent), cancelOnAck: cancel,
	}
	consumer := &historyConsumerStub{delivery: delivery}
	runner, err := NewHistoryRunner(projector, consumer, DefaultHistoryRunnerConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	if err := runner.Run(ctx); err != nil {
		t.Fatalf("run history projection: %v", err)
	}
	if len(store.events) != 1 || trace.SpanContextFromContext(store.eventContext).TraceID() != traceID ||
		delivery.ackCalls != 1 || delivery.finishTraceCalls != 1 {
		t.Fatalf("history events=%d context=%v ack calls=%d finish calls=%d", len(store.events), store.eventContext, delivery.ackCalls, delivery.finishTraceCalls)
	}
}

type historyRepositoryStub struct {
	events       []AlertWorkerEvent
	hashes       [][32]byte
	deadLetters  []HistoryDeadLetterRecord
	processedAt  time.Time
	eventContext context.Context
	err          error
}

func (s *historyRepositoryStub) ApplyWorkerEvent(ctx context.Context, event AlertWorkerEvent, bodyHash [32]byte, processedAt time.Time) error {
	if s.err != nil {
		return s.err
	}
	s.events = append(s.events, event)
	s.hashes = append(s.hashes, bodyHash)
	s.processedAt = processedAt
	s.eventContext = ctx
	return nil
}

type historyConsumerStub struct {
	delivery HistoryDelivery
}

func (s *historyConsumerStub) Fetch(context.Context, int, time.Duration) ([]HistoryDelivery, error) {
	return []HistoryDelivery{s.delivery}, nil
}

type historyDeliveryStub struct {
	subject          string
	body             []byte
	traceContext     context.Context
	cancelOnAck      context.CancelFunc
	ackCalls         int
	finishTraceCalls int
}

func (d *historyDeliveryStub) Subject() string       { return d.subject }
func (d *historyDeliveryStub) Data() []byte          { return d.body }
func (d *historyDeliveryStub) DeliveryCount() uint64 { return 1 }
func (d *historyDeliveryStub) Ack(context.Context) error {
	d.ackCalls++
	d.cancelOnAck()
	return nil
}
func (d *historyDeliveryStub) NakWithDelay(time.Duration) error { return nil }
func (d *historyDeliveryStub) Term() error                      { return nil }
func (d *historyDeliveryStub) TraceContext() context.Context    { return d.traceContext }
func (d *historyDeliveryStub) FinishTrace(error)                { d.finishTraceCalls++ }

func (s *historyRepositoryStub) DeadLetterHistoryEvent(_ context.Context, record HistoryDeadLetterRecord) error {
	s.deadLetters = append(s.deadLetters, record)
	return nil
}

func (s *historyRepositoryStub) CleanupHistoryEvents(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func historyTestTrigger() Trigger {
	triggeredAt := time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)
	quoteEventID := uuid.New()
	return Trigger{
		ID: uuid.New(), NotificationID: uuid.New(), AlertRuleID: uuid.New(), OwnerID: uuid.New(), AssetID: uuid.New(),
		RuleType: PriceAbove, RuleRevision: 1, QuoteCurrency: "USD", ProviderID: "coinlore",
		QuoteEventID: quoteEventID, ConditionWindowEventID: quoteEventID,
		Threshold: "10", Price: "11", TriggeredAt: triggeredAt, DetectedAt: triggeredAt.Add(time.Minute),
	}
}
