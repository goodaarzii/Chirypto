package ingest

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestOutboxRelayPublishesAndMarksClaimedEvents(t *testing.T) {
	first := pendingQuoteEvent(t, 1)
	second := pendingQuoteEvent(t, 1)
	store := &outboxStoreStub{events: []ClaimedQuoteEvent{first, second}}
	publisher := &quoteEventPublisherStub{}
	relay, err := NewOutboxRelay(store, publisher, testOutboxRelayConfig(), func(error) {})
	if err != nil {
		t.Fatalf("create outbox relay: %v", err)
	}

	count, err := relay.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("relay pending events: %v", err)
	}
	if count != 2 || len(publisher.calls) != 2 || len(store.published) != 2 || len(store.retries) != 0 {
		t.Fatalf("relay result: published=%d, publish calls=%d, marked=%d, retries=%d", count, len(publisher.calls), len(store.published), len(store.retries))
	}
	for i, pending := range []ClaimedQuoteEvent{first, second} {
		call := publisher.calls[i]
		if call.subject != QuoteUpdatedEventType || call.messageID != pending.Event.ID.String() ||
			string(call.body) != string(pending.Event.Body) || call.traceParent != pending.Event.TraceParent {
			t.Errorf("publish call %d = %+v, want event ID %s and matching body", i, call, pending.Event.ID)
		}
		if store.published[i].eventID != pending.Event.ID || store.published[i].claimID != store.claimID {
			t.Errorf("published mark %d = %+v, want event ID %s and claim ID %s", i, store.published[i], pending.Event.ID, store.claimID)
		}
	}
	if store.limit != 2 || !store.leaseUntil.After(store.claimedAt) {
		t.Errorf("claim bounds: limit=%d, claimedAt=%s, leaseUntil=%s", store.limit, store.claimedAt, store.leaseUntil)
	}
}

func TestOutboxRelaySchedulesCappedRetryOnPublishFailure(t *testing.T) {
	now := time.Date(2026, 12, 16, 18, 0, 0, 0, time.UTC)
	pending := pendingQuoteEvent(t, 3)
	store := &outboxStoreStub{events: []ClaimedQuoteEvent{pending}}
	publisher := &quoteEventPublisherStub{err: errors.New("broker unavailable")}
	config := testOutboxRelayConfig()
	config.Now = func() time.Time { return now }
	config.RetryBase = 10 * time.Millisecond
	config.RetryMax = 25 * time.Millisecond
	relay, err := NewOutboxRelay(store, publisher, config, func(error) {})
	if err != nil {
		t.Fatalf("create outbox relay: %v", err)
	}

	count, err := relay.RunOnce(context.Background())
	if err == nil || count != 0 {
		t.Fatalf("relay failed publish: count=%d, error=%v", count, err)
	}
	if len(store.published) != 0 || len(store.retries) != 1 {
		t.Fatalf("publish failure state: marked=%d, retries=%d", len(store.published), len(store.retries))
	}
	want := now.Add(config.RetryMax)
	if !store.retries[0].nextAttemptAt.Equal(want) || store.retries[0].eventID != pending.Event.ID {
		t.Fatalf("retry = %+v, want event %s at %s", store.retries[0], pending.Event.ID, want)
	}
}

func TestOutboxRelayLeavesPublishedEventClaimedWhenMarkingFails(t *testing.T) {
	pending := pendingQuoteEvent(t, 1)
	store := &outboxStoreStub{events: []ClaimedQuoteEvent{pending}, markErr: errors.New("database unavailable")}
	publisher := &quoteEventPublisherStub{}
	relay, err := NewOutboxRelay(store, publisher, testOutboxRelayConfig(), func(error) {})
	if err != nil {
		t.Fatalf("create outbox relay: %v", err)
	}

	count, err := relay.RunOnce(context.Background())
	if err == nil || count != 0 {
		t.Fatalf("relay mark failure: count=%d, error=%v", count, err)
	}
	if len(publisher.calls) != 1 || len(store.published) != 0 || len(store.retries) != 0 {
		t.Fatalf("mark failure state: publish calls=%d, marked=%d, retries=%d", len(publisher.calls), len(store.published), len(store.retries))
	}
}

func TestOutboxRelayRetriesMalformedClaimedEvent(t *testing.T) {
	pending := pendingQuoteEvent(t, 1)
	pending.Event.Body = []byte(`{"unexpected":true}`)
	store := &outboxStoreStub{events: []ClaimedQuoteEvent{pending}}
	publisher := &quoteEventPublisherStub{}
	relay, err := NewOutboxRelay(store, publisher, testOutboxRelayConfig(), func(error) {})
	if err != nil {
		t.Fatalf("create outbox relay: %v", err)
	}

	count, err := relay.RunOnce(context.Background())
	if err == nil || count != 0 {
		t.Fatalf("relay malformed event: count=%d, error=%v", count, err)
	}
	if len(publisher.calls) != 0 || len(store.retries) != 1 {
		t.Fatalf("malformed event state: publish calls=%d, retries=%d", len(publisher.calls), len(store.retries))
	}
}

func TestOutboxRelayContinuesAfterErrorsAndStopsOnCancellation(t *testing.T) {
	store := &outboxStoreStub{claimErr: errors.New("database unavailable")}
	var reported atomic.Int32
	relay, err := NewOutboxRelay(store, &quoteEventPublisherStub{}, testOutboxRelayConfig(), func(error) { reported.Add(1) })
	if err != nil {
		t.Fatalf("create outbox relay: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- relay.Run(ctx) }()
	waitFor(t, func() bool { return reported.Load() >= 2 })
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stop outbox relay: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("outbox relay did not stop after cancellation")
	}
}

func TestNewOutboxRelayValidatesConfiguration(t *testing.T) {
	config := testOutboxRelayConfig()
	config.LeaseDuration = time.Millisecond
	if _, err := NewOutboxRelay(&outboxStoreStub{}, &quoteEventPublisherStub{}, config, func(error) {}); err == nil {
		t.Fatal("expected lease shorter than maximum batch processing time to be rejected")
	}
	if _, err := NewOutboxRelay(nil, &quoteEventPublisherStub{}, testOutboxRelayConfig(), func(error) {}); err == nil {
		t.Fatal("expected missing outbox store to be rejected")
	}
	if _, err := NewOutboxRelay(&outboxStoreStub{}, nil, testOutboxRelayConfig(), func(error) {}); err == nil {
		t.Fatal("expected missing publisher to be rejected")
	}
}

type outboxStoreStub struct {
	events     []ClaimedQuoteEvent
	claimErr   error
	markErr    error
	claimID    uuid.UUID
	claimedAt  time.Time
	leaseUntil time.Time
	limit      int
	published  []publishedMark
	retries    []retryMark
}

func (s *outboxStoreStub) ClaimPendingQuoteEvents(_ context.Context, claimID uuid.UUID, now, leaseUntil time.Time, limit int) ([]ClaimedQuoteEvent, error) {
	s.claimID, s.claimedAt, s.leaseUntil, s.limit = claimID, now, leaseUntil, limit
	return s.events, s.claimErr
}

func (s *outboxStoreStub) MarkQuoteEventPublished(_ context.Context, eventID, claimID uuid.UUID, _ time.Time) error {
	if s.markErr != nil {
		return s.markErr
	}
	s.published = append(s.published, publishedMark{eventID: eventID, claimID: claimID})
	return nil
}

func (s *outboxStoreStub) ScheduleQuoteEventRetry(_ context.Context, eventID, claimID uuid.UUID, nextAttemptAt time.Time) error {
	s.retries = append(s.retries, retryMark{eventID: eventID, claimID: claimID, nextAttemptAt: nextAttemptAt})
	return nil
}

type quoteEventPublisherStub struct {
	calls []publishCall
	err   error
}

func (s *quoteEventPublisherStub) PublishWithTraceParent(_ context.Context, subject, messageID string, body []byte, traceParent string) error {
	s.calls = append(s.calls, publishCall{subject: subject, messageID: messageID, body: append([]byte(nil), body...), traceParent: traceParent})
	return s.err
}

type publishCall struct {
	subject     string
	messageID   string
	body        []byte
	traceParent string
}

type publishedMark struct {
	eventID uuid.UUID
	claimID uuid.UUID
}

type retryMark struct {
	eventID       uuid.UUID
	claimID       uuid.UUID
	nextAttemptAt time.Time
}

func pendingQuoteEvent(t *testing.T, attempts int32) ClaimedQuoteEvent {
	t.Helper()
	event, err := NewQuoteUpdatedEvent(uuid.New(), validQuote(), "relay-test")
	if err != nil {
		t.Fatalf("create quote event: %v", err)
	}
	event.TraceParent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	return ClaimedQuoteEvent{Event: event, Attempts: attempts}
}

func testOutboxRelayConfig() OutboxRelayConfig {
	config := DefaultOutboxRelayConfig()
	config.BatchSize = 2
	config.PollInterval = 5 * time.Millisecond
	config.LeaseDuration = time.Second
	config.PublishTimeout = 10 * time.Millisecond
	config.OperationTimeout = 10 * time.Millisecond
	config.RetryBase = 10 * time.Millisecond
	config.RetryMax = time.Second
	return config
}
