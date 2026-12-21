package alert

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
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

type historyRepositoryStub struct {
	events      []AlertWorkerEvent
	hashes      [][32]byte
	deadLetters []HistoryDeadLetterRecord
	processedAt time.Time
	err         error
}

func (s *historyRepositoryStub) ApplyWorkerEvent(_ context.Context, event AlertWorkerEvent, bodyHash [32]byte, processedAt time.Time) error {
	if s.err != nil {
		return s.err
	}
	s.events = append(s.events, event)
	s.hashes = append(s.hashes, bodyHash)
	s.processedAt = processedAt
	return nil
}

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
