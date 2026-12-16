package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

func TestQuoteIngestorPersistsVersionedEnvelope(t *testing.T) {
	store := &quoteStoreStub{accepted: true}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	quote := validQuote()

	accepted, err := ingestor.PersistNormalizedQuote(context.Background(), quote, "poll-run-42")
	if err != nil {
		t.Fatalf("persist normalized quote: %v", err)
	}
	if !accepted || store.calls != 1 || store.quote != quote {
		t.Fatalf("persist result = %v, calls = %d, quote = %+v", accepted, store.calls, store.quote)
	}
	if err := store.event.Validate(); err != nil {
		t.Fatalf("validate stored event: %v", err)
	}
	var envelope struct {
		EventID       string `json:"event_id"`
		EventType     string `json:"event_type"`
		SchemaVersion int    `json:"schema_version"`
		Producer      string `json:"producer"`
		CorrelationID string `json:"correlation_id"`
		Payload       struct {
			AssetID       string            `json:"asset_id"`
			QuoteCurrency string            `json:"quote_currency"`
			Price         market.Decimal    `json:"price"`
			ProviderID    market.ProviderID `json:"provider_id"`
			Freshness     market.Freshness  `json:"freshness"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(store.event.Body, &envelope); err != nil {
		t.Fatalf("decode event envelope: %v", err)
	}
	if envelope.EventID != store.event.ID.String() || envelope.EventType != QuoteUpdatedEventType ||
		envelope.SchemaVersion != 1 || envelope.Producer != marketDataProducer || envelope.CorrelationID != "poll-run-42" {
		t.Fatalf("event envelope = %+v", envelope)
	}
	if envelope.Payload.AssetID != quote.AssetID.String() || envelope.Payload.QuoteCurrency != quote.QuoteCurrency ||
		envelope.Payload.Price != quote.Price || envelope.Payload.ProviderID != quote.ProviderID ||
		envelope.Payload.Freshness != quote.Freshness {
		t.Fatalf("event payload = %+v", envelope.Payload)
	}
}

func TestQuoteIngestorNormalizesTimestampsToDatabasePrecision(t *testing.T) {
	store := &quoteStoreStub{accepted: true}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	quote := validQuote()
	quote.EventTime = quote.EventTime.Add(123 * time.Nanosecond)
	quote.ReceivedAt = quote.ReceivedAt.Add(456 * time.Nanosecond)
	quote.ProcessedAt = quote.ProcessedAt.Add(789 * time.Nanosecond)

	if accepted, err := ingestor.PersistNormalizedQuote(context.Background(), quote, "poll-run"); err != nil || !accepted {
		t.Fatalf("persist normalized quote: accepted = %v, error = %v", accepted, err)
	}
	if store.quote.EventTime.Nanosecond()%int(time.Microsecond) != 0 ||
		store.quote.ReceivedAt.Nanosecond()%int(time.Microsecond) != 0 ||
		store.quote.ProcessedAt.Nanosecond()%int(time.Microsecond) != 0 {
		t.Fatalf("persisted quote timestamps were not normalized to microseconds: %+v", store.quote)
	}
	if err := store.event.ValidateForQuote(store.quote); err != nil {
		t.Fatalf("validate event after timestamp normalization: %v", err)
	}
}

func TestQuoteIngestorRejectsInvalidInputBeforePersistence(t *testing.T) {
	store := &quoteStoreStub{accepted: true}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	tests := []struct {
		name          string
		quote         market.Quote
		correlationID string
	}{
		{name: "invalid quote", quote: market.Quote{}, correlationID: "poll-run"},
		{name: "empty correlation", quote: validQuote()},
		{name: "oversized correlation", quote: validQuote(), correlationID: string(make([]byte, 129))},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ingestor.PersistNormalizedQuote(context.Background(), test.quote, test.correlationID); err == nil {
				t.Fatal("expected invalid input to be rejected")
			}
		})
	}
	if store.calls != 0 {
		t.Fatalf("store calls = %d, want 0", store.calls)
	}
}

func TestQuoteIngestorPropagatesStoreFailure(t *testing.T) {
	wantErr := errors.New("database unavailable")
	store := &quoteStoreStub{err: wantErr}
	ingestor, err := NewQuoteIngestor(store)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	if _, err := ingestor.PersistNormalizedQuote(context.Background(), validQuote(), "poll-run"); !errors.Is(err, wantErr) {
		t.Fatalf("persist error = %v, want wrapped store error", err)
	}
}

func TestQuoteEventRejectsInconsistentEnvelope(t *testing.T) {
	event, err := quoteUpdatedEvent(uuid.New(), validQuote(), "poll-run")
	if err != nil {
		t.Fatalf("build quote event: %v", err)
	}
	event.EventType = "market.candle.closed.v1"
	if err := event.Validate(); err == nil {
		t.Fatal("expected inconsistent event type to be rejected")
	}
}

func TestQuoteEventRejectsPayloadForDifferentQuote(t *testing.T) {
	quote := validQuote()
	event, err := NewQuoteUpdatedEvent(uuid.New(), quote, "poll-run")
	if err != nil {
		t.Fatalf("build quote event: %v", err)
	}
	differentQuote := quote
	differentQuote.Price = "99.00"
	if err := event.ValidateForQuote(differentQuote); err == nil {
		t.Fatal("expected event for a different quote to be rejected")
	}
}

type quoteStoreStub struct {
	accepted bool
	err      error
	calls    int
	quote    market.Quote
	event    QuoteEvent
}

func (s *quoteStoreStub) PersistLatestQuote(_ context.Context, quote market.Quote, event QuoteEvent) (bool, error) {
	s.calls++
	s.quote = quote
	s.event = event
	return s.accepted, s.err
}

func validQuote() market.Quote {
	now := time.Date(2026, 12, 16, 17, 0, 0, 0, time.UTC)
	return market.Quote{
		AssetID: uuid.New(), QuoteCurrency: "USD", Price: "47641.443684211", ProviderID: "coinlore.v2",
		EventTime: now.Add(-time.Minute), ReceivedAt: now, ProcessedAt: now.Add(time.Millisecond), Freshness: market.FreshnessFresh,
	}
}
