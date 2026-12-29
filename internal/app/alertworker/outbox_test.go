package alertworker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
)

func TestOutboxRelayPublishesAndMarksOnlyAfterBrokerAcknowledgement(t *testing.T) {
	first, second := pendingWorkerOutboxEvent(t, 1), pendingWorkerOutboxEvent(t, 1)
	store := &workerOutboxStoreStub{events: []appalert.WorkerOutboxEvent{first, second}}
	publisher := &workerEventPublisherStub{}
	relay, err := NewOutboxRelay(store, publisher, testOutboxRelayConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	count, err := relay.RunOnce(context.Background())
	if err != nil || count != 2 || len(publisher.calls) != 2 || len(store.published) != 2 || len(store.retries) != 0 {
		t.Fatalf("relay count=%d error=%v publishes=%d marks=%d retries=%d", count, err, len(publisher.calls), len(store.published), len(store.retries))
	}
	for index, event := range []appalert.WorkerOutboxEvent{first, second} {
		call := publisher.calls[index]
		if call.subject != event.EventType || call.messageID != event.ID.String() ||
			string(call.body) != string(event.Body) || call.traceParent != event.TraceParent {
			t.Errorf("publish call %d=%+v", index, call)
		}
		if store.published[index].eventID != event.ID || store.published[index].claimID != store.claimID {
			t.Errorf("published mark %d=%+v", index, store.published[index])
		}
	}
}

func TestOutboxRelayRetriesBrokerFailuresAndRetainsUnpublishedRows(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	event := pendingWorkerOutboxEvent(t, 3)
	store := &workerOutboxStoreStub{events: []appalert.WorkerOutboxEvent{event}}
	config := testOutboxRelayConfig()
	config.Now = func() time.Time { return now }
	config.RetryBase, config.RetryMax = 10*time.Millisecond, 25*time.Millisecond
	relay, err := NewOutboxRelay(store, &workerEventPublisherStub{err: errors.New("broker unavailable")}, config, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	if count, err := relay.RunOnce(context.Background()); err == nil || count != 0 || len(store.retries) != 1 || len(store.published) != 0 {
		t.Fatalf("retry count=%d error=%v retries=%d published=%d", count, err, len(store.retries), len(store.published))
	}
	if want := now.Add(config.RetryMax); !store.retries[0].nextAttemptAt.Equal(want) {
		t.Fatalf("retry time=%s, want %s", store.retries[0].nextAttemptAt, want)
	}
}

func TestOutboxRelayRejectsInvalidRowsAndMarkFailures(t *testing.T) {
	invalid := pendingWorkerOutboxEvent(t, 1)
	invalid.Body = []byte(`{"unexpected":true}`)
	store := &workerOutboxStoreStub{events: []appalert.WorkerOutboxEvent{invalid}}
	relay, err := NewOutboxRelay(store, &workerEventPublisherStub{}, testOutboxRelayConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := relay.RunOnce(context.Background()); err == nil || len(store.retries) != 1 {
		t.Fatalf("invalid event error=%v retries=%d", err, len(store.retries))
	}

	store = &workerOutboxStoreStub{events: []appalert.WorkerOutboxEvent{pendingWorkerOutboxEvent(t, 1)}, markErr: errors.New("database unavailable")}
	relay, err = NewOutboxRelay(store, &workerEventPublisherStub{}, testOutboxRelayConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	if count, err := relay.RunOnce(context.Background()); err == nil || count != 0 || len(store.published) != 0 || len(store.retries) != 0 {
		t.Fatalf("mark failure count=%d error=%v retries=%d marks=%d", count, err, len(store.retries), len(store.published))
	}
}

func TestOutboxRelayRejectsShortLeaseAndHonorsCancellation(t *testing.T) {
	config := testOutboxRelayConfig()
	config.LeaseDuration = time.Second
	if _, err := NewOutboxRelay(&workerOutboxStoreStub{}, &workerEventPublisherStub{}, config, func(error) {}); err == nil {
		t.Fatal("short lease was accepted")
	}
	relay, err := NewOutboxRelay(&workerOutboxStoreStub{}, &workerEventPublisherStub{}, testOutboxRelayConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := relay.RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled relay error=%v", err)
	}
}

func pendingWorkerOutboxEvent(t *testing.T, attempts int32) appalert.WorkerOutboxEvent {
	t.Helper()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	quoteEventID := uuid.New()
	trigger, err := appalert.NewTriggerOutboxEvent(uuid.New(), appalert.Trigger{
		ID: uuid.New(), NotificationID: uuid.New(), AlertRuleID: uuid.New(), OwnerID: uuid.New(), AssetID: uuid.New(),
		RuleType: appalert.PriceAbove, RuleRevision: 1, QuoteCurrency: "USD", ProviderID: "coinlore",
		QuoteEventID: quoteEventID, ConditionWindowEventID: quoteEventID,
		Threshold: "10", Price: "11", TriggeredAt: now, DetectedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	trigger.TraceParent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	trigger.Attempts = attempts
	return trigger
}

func testOutboxRelayConfig() OutboxRelayConfig {
	return OutboxRelayConfig{
		BatchSize: 2, PollInterval: time.Millisecond, LeaseDuration: time.Minute,
		PublishTimeout: time.Second, OperationTimeout: time.Second,
		RetryBase: time.Millisecond, RetryMax: time.Second, Now: func() time.Time {
			return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		},
	}
}

type workerOutboxStoreStub struct {
	events    []appalert.WorkerOutboxEvent
	claimID   uuid.UUID
	published []workerOutboxMark
	retries   []workerOutboxRetry
	markErr   error
}

func (s *workerOutboxStoreStub) ClaimPendingWorkerEvents(_ context.Context, claimID uuid.UUID, _, _ time.Time, _ int) ([]appalert.WorkerOutboxEvent, error) {
	s.claimID = claimID
	return s.events, nil
}

func (s *workerOutboxStoreStub) MarkWorkerEventPublished(_ context.Context, eventID, claimID uuid.UUID, publishedAt time.Time) error {
	if s.markErr != nil {
		return s.markErr
	}
	s.published = append(s.published, workerOutboxMark{eventID: eventID, claimID: claimID, publishedAt: publishedAt})
	return nil
}

func (s *workerOutboxStoreStub) ScheduleWorkerEventRetry(_ context.Context, eventID, claimID uuid.UUID, nextAttemptAt time.Time) error {
	s.retries = append(s.retries, workerOutboxRetry{eventID: eventID, claimID: claimID, nextAttemptAt: nextAttemptAt})
	return nil
}

type workerOutboxMark struct {
	eventID     uuid.UUID
	claimID     uuid.UUID
	publishedAt time.Time
}

type workerOutboxRetry struct {
	eventID       uuid.UUID
	claimID       uuid.UUID
	nextAttemptAt time.Time
}

type workerEventPublishCall struct {
	subject     string
	messageID   string
	body        []byte
	traceParent string
}

type workerEventPublisherStub struct {
	calls []workerEventPublishCall
	err   error
}

func (p *workerEventPublisherStub) PublishWithTraceParent(_ context.Context, subject, messageID string, body []byte, traceParent string) error {
	p.calls = append(p.calls, workerEventPublishCall{subject: subject, messageID: messageID, body: append([]byte(nil), body...), traceParent: traceParent})
	return p.err
}
