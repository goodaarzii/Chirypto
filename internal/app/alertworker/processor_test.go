package alertworker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/ingest"
)

func TestProcessorStoresValidatedRuleAndQuoteEvents(t *testing.T) {
	store := &eventStoreStub{}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	processor, err := NewProcessor(store, nil, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	rule := appalert.Rule{
		ID: uuid.New(), OwnerID: uuid.New(), AssetID: uuid.New(), Type: appalert.PriceAbove,
		Threshold: "123.45", QuoteCurrency: "USD", CooldownSeconds: appalert.DefaultCooldownSeconds,
		Revision: 1, CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Minute),
	}
	ruleEvent, err := appalert.NewRuleUpsertedEvent(uuid.New(), rule)
	if err != nil {
		t.Fatal(err)
	}
	if err := processor.Process(context.Background(), ruleEvent.EventType, ruleEvent.Body); err != nil {
		t.Fatalf("process rule event: %v", err)
	}
	if len(store.ruleChanges) != 1 || store.ruleChanges[0].EventID != ruleEvent.ID || len(store.ruleIdentities) != 1 ||
		store.ruleIdentities[0].EventID != ruleEvent.ID ||
		!store.projectedAt.Equal(now) || store.ruleChanges[0].Rule.ID != rule.ID {
		t.Fatalf("stored rule changes=%+v projected_at=%s", store.ruleChanges, store.projectedAt)
	}

	quote := market.Quote{
		AssetID: rule.AssetID, QuoteCurrency: "USD", Price: market.Decimal("150.25"), ProviderID: "coinlore",
		EventTime: now.Add(-time.Minute), ReceivedAt: now.Add(-time.Second), ProcessedAt: now,
		Freshness: market.FreshnessFresh,
	}
	quoteEvent, err := ingest.NewQuoteUpdatedEvent(uuid.New(), quote, "poll-run")
	if err != nil {
		t.Fatal(err)
	}
	if err := processor.Process(context.Background(), quoteEvent.EventType, quoteEvent.Body); err != nil {
		t.Fatalf("process quote event: %v", err)
	}
	if len(store.quotes) != 1 || store.quotes[0].identity.EventID != quoteEvent.ID || store.quotes[0].quote.ProviderID != quote.ProviderID {
		t.Fatalf("stored quote cursors=%+v", store.quotes)
	}
}

func TestProcessorRejectsMalformedMismatchedAndUnsupportedEvents(t *testing.T) {
	store := &eventStoreStub{}
	processor, err := NewProcessor(store, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		subject string
		body    []byte
	}{
		{name: "malformed", subject: market.QuoteUpdatedEventType, body: []byte(`{"event_type":`)},
		{name: "subject mismatch", subject: appalert.RuleUpsertedEventType, body: []byte(`{"event_type":"market.quote.updated.v1"}`)},
		{name: "unsupported", subject: "market.unsupported.v1", body: []byte(`{"event_type":"market.unsupported.v1"}`)},
		{name: "oversized", subject: market.QuoteUpdatedEventType, body: make([]byte, 64*1024+1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := processor.Process(context.Background(), test.subject, test.body); !errors.Is(err, ErrInvalidEvent) {
				t.Fatalf("process error=%v, want invalid event", err)
			}
		})
	}
	if len(store.ruleChanges) != 0 || len(store.quotes) != 0 {
		t.Fatalf("invalid event reached persistence: rules=%d quotes=%d", len(store.ruleChanges), len(store.quotes))
	}
}

func TestProcessorReturnsStorageFailureForRedelivery(t *testing.T) {
	store := &eventStoreStub{ruleErr: errors.New("database unavailable")}
	processor, err := NewProcessor(store, nil, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rule := appalert.Rule{
		ID: uuid.New(), OwnerID: uuid.New(), AssetID: uuid.New(), Type: appalert.PriceAbove,
		Threshold: "1", QuoteCurrency: "USD", CooldownSeconds: appalert.DefaultCooldownSeconds,
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	event, err := appalert.NewRuleUpsertedEvent(uuid.New(), rule)
	if err != nil {
		t.Fatal(err)
	}
	if err := processor.Process(context.Background(), event.EventType, event.Body); err == nil {
		t.Fatal("expected persistence failure")
	}
}

type storedQuote struct {
	identity EventIdentity
	quote    market.Quote
}

type eventStoreStub struct {
	ruleChanges      []appalert.RuleChangeEvent
	ruleIdentities   []EventIdentity
	ruleContext      context.Context
	projectedAt      time.Time
	quotes           []storedQuote
	ruleErr          error
	quoteErr         error
	processed        bool
	hasPercentRules  bool
	cleanupCalls     int
	cleanupBatchSize int
	deadLetters      []DeadLetterRecord
	deadLetterErr    error
}

func (s *eventStoreStub) ApplyRuleChange(ctx context.Context, event appalert.RuleChangeEvent, identity EventIdentity, projectedAt time.Time) error {
	if s.ruleErr != nil {
		return s.ruleErr
	}
	s.ruleChanges = append(s.ruleChanges, event)
	s.ruleIdentities = append(s.ruleIdentities, identity)
	s.ruleContext = ctx
	s.projectedAt = projectedAt
	return nil
}

func (s *eventStoreStub) WasProcessed(context.Context, EventIdentity) (bool, error) {
	return s.processed, nil
}

func (s *eventStoreStub) HasActivePercentRules(context.Context, uuid.UUID, string) (bool, error) {
	return s.hasPercentRules, nil
}

func (s *eventStoreStub) ProcessQuote(_ context.Context, identity EventIdentity, quote market.Quote, _ *market.Candle, _ bool, _ *RuleEvaluator) error {
	if s.quoteErr != nil {
		return s.quoteErr
	}
	s.quotes = append(s.quotes, storedQuote{identity: identity, quote: quote})
	return nil
}

func (s *eventStoreStub) CleanupEventInbox(_ context.Context, _ time.Time, batchSize int) (int64, error) {
	s.cleanupCalls++
	s.cleanupBatchSize = batchSize
	return 0, nil
}

func (s *eventStoreStub) DeadLetter(_ context.Context, record DeadLetterRecord) error {
	if s.deadLetterErr != nil {
		return s.deadLetterErr
	}
	s.deadLetters = append(s.deadLetters, record)
	return nil
}
