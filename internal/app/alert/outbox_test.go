package alert

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRuleOutboxRelayPublishesAndMarksOnlyAfterPublisherReturns(t *testing.T) {
	first, second := pendingRuleEvent(t, 1), pendingRuleEvent(t, 1)
	store := &ruleOutboxStoreStub{events: []RuleOutboxEvent{first, second}}
	publisher := &ruleEventPublisherStub{}
	relay, err := NewRuleOutboxRelay(store, publisher, testRuleOutboxConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	count, err := relay.RunOnce(context.Background())
	if err != nil || count != 2 || len(publisher.calls) != 2 || len(store.published) != 2 || len(store.retries) != 0 {
		t.Fatalf("relay count=%d error=%v publishes=%d marks=%d retries=%d", count, err, len(publisher.calls), len(store.published), len(store.retries))
	}
	for index, event := range []RuleOutboxEvent{first, second} {
		call := publisher.calls[index]
		if call.subject != event.EventType || call.messageID != event.ID.String() ||
			string(call.body) != string(event.Body) || call.traceParent != event.TraceParent {
			t.Errorf("publish call %d=%+v, want event %s", index, call, event.ID)
		}
		if store.published[index].eventID != event.ID || store.published[index].claimID != store.claimID {
			t.Errorf("mark %d=%+v, want event %s and claim %s", index, store.published[index], event.ID, store.claimID)
		}
	}
	if store.limit != 2 || !store.leaseUntil.After(store.claimedAt) {
		t.Fatalf("claim limit=%d claimed_at=%s lease_until=%s", store.limit, store.claimedAt, store.leaseUntil)
	}
}

func TestRuleOutboxRelayRetriesPublisherFailuresWithCappedBackoff(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	event := pendingRuleEvent(t, 3)
	store := &ruleOutboxStoreStub{events: []RuleOutboxEvent{event}}
	config := testRuleOutboxConfig()
	config.Now = func() time.Time { return now }
	config.RetryBase, config.RetryMax = 10*time.Millisecond, 25*time.Millisecond
	relay, err := NewRuleOutboxRelay(store, &ruleEventPublisherStub{err: errors.New("broker unavailable")}, config, func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	count, err := relay.RunOnce(context.Background())
	if err == nil || count != 0 || len(store.published) != 0 || len(store.retries) != 1 {
		t.Fatalf("retry result count=%d error=%v marks=%d retries=%d", count, err, len(store.published), len(store.retries))
	}
	if want := now.Add(config.RetryMax); !store.retries[0].nextAttemptAt.Equal(want) {
		t.Fatalf("retry at=%s, want %s", store.retries[0].nextAttemptAt, want)
	}
}

func TestRuleOutboxRelayRetriesInvalidRowsButDoesNotMarkPublishAcknowledgementFailure(t *testing.T) {
	invalid := pendingRuleEvent(t, 1)
	invalid.Body = []byte(`{"unexpected":true}`)
	store := &ruleOutboxStoreStub{events: []RuleOutboxEvent{invalid}}
	relay, err := NewRuleOutboxRelay(store, &ruleEventPublisherStub{}, testRuleOutboxConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := relay.RunOnce(context.Background()); err == nil || len(store.retries) != 1 {
		t.Fatalf("malformed event error=%v retries=%d", err, len(store.retries))
	}

	store = &ruleOutboxStoreStub{events: []RuleOutboxEvent{pendingRuleEvent(t, 1)}, markErr: errors.New("database unavailable")}
	relay, err = NewRuleOutboxRelay(store, &ruleEventPublisherStub{}, testRuleOutboxConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	if count, err := relay.RunOnce(context.Background()); err == nil || count != 0 || len(store.retries) != 0 || len(store.published) != 0 {
		t.Fatalf("mark failure count=%d error=%v retries=%d marks=%d", count, err, len(store.retries), len(store.published))
	}
}

func TestRuleOutboxRelayRejectsInvalidConfigurationAndCanceledContext(t *testing.T) {
	config := testRuleOutboxConfig()
	config.LeaseDuration = time.Second
	if _, err := NewRuleOutboxRelay(&ruleOutboxStoreStub{}, &ruleEventPublisherStub{}, config, func(error) {}); err == nil {
		t.Fatal("expected short lease to be rejected")
	}
	relay, err := NewRuleOutboxRelay(&ruleOutboxStoreStub{}, &ruleEventPublisherStub{}, testRuleOutboxConfig(), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := relay.RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled relay error=%v", err)
	}
}

func pendingRuleEvent(t *testing.T, attempts int32) RuleOutboxEvent {
	t.Helper()
	event, err := NewRuleUpsertedEvent(uuid.New(), validEventRule())
	if err != nil {
		t.Fatal(err)
	}
	event.TraceParent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	event.Attempts = attempts
	return event
}

func testRuleOutboxConfig() RuleOutboxRelayConfig {
	return RuleOutboxRelayConfig{
		BatchSize: 2, PollInterval: time.Millisecond, LeaseDuration: time.Minute,
		PublishTimeout: time.Second, OperationTimeout: time.Second,
		RetryBase: time.Millisecond, RetryMax: time.Second, Now: func() time.Time {
			return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		},
	}
}

type ruleOutboxStoreStub struct {
	events     []RuleOutboxEvent
	claimID    uuid.UUID
	claimedAt  time.Time
	leaseUntil time.Time
	limit      int
	published  []ruleOutboxMark
	retries    []ruleOutboxRetry
	claimErr   error
	markErr    error
}

func (s *ruleOutboxStoreStub) ClaimPendingRuleEvents(_ context.Context, claimID uuid.UUID, now, leaseUntil time.Time, limit int) ([]RuleOutboxEvent, error) {
	s.claimID, s.claimedAt, s.leaseUntil, s.limit = claimID, now, leaseUntil, limit
	return s.events, s.claimErr
}

func (s *ruleOutboxStoreStub) MarkRuleEventPublished(_ context.Context, eventID, claimID uuid.UUID, publishedAt time.Time) error {
	if s.markErr != nil {
		return s.markErr
	}
	s.published = append(s.published, ruleOutboxMark{eventID: eventID, claimID: claimID, publishedAt: publishedAt})
	return nil
}

func (s *ruleOutboxStoreStub) ScheduleRuleEventRetry(_ context.Context, eventID, claimID uuid.UUID, nextAttemptAt time.Time) error {
	s.retries = append(s.retries, ruleOutboxRetry{eventID: eventID, claimID: claimID, nextAttemptAt: nextAttemptAt})
	return nil
}

type ruleOutboxMark struct {
	eventID     uuid.UUID
	claimID     uuid.UUID
	publishedAt time.Time
}

type ruleOutboxRetry struct {
	eventID       uuid.UUID
	claimID       uuid.UUID
	nextAttemptAt time.Time
}

type rulePublishCall struct {
	subject     string
	messageID   string
	body        []byte
	traceParent string
}

type ruleEventPublisherStub struct {
	calls []rulePublishCall
	err   error
}

func (p *ruleEventPublisherStub) PublishWithTraceParent(_ context.Context, subject, messageID string, body []byte, traceParent string) error {
	p.calls = append(p.calls, rulePublishCall{subject: subject, messageID: messageID, body: append([]byte(nil), body...), traceParent: traceParent})
	return p.err
}
