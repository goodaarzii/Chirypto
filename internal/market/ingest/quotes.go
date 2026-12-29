package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const (
	QuoteUpdatedEventType = "market.quote.updated.v1"
	marketDataProducer    = "marketdata"
)

type QuoteEvent struct {
	ID          uuid.UUID
	EventType   string
	OccurredAt  time.Time
	Body        []byte
	TraceParent string
}

func (e QuoteEvent) Validate() error {
	if e.ID == uuid.Nil || e.EventType != QuoteUpdatedEventType || e.OccurredAt.IsZero() {
		return errors.New("market quote outbox event is invalid")
	}
	if len(e.Body) == 0 || len(e.Body) > maxQuoteEventBodyBytes {
		return errors.New("market quote outbox event body size is invalid")
	}
	envelope, err := e.decode()
	if err != nil {
		return err
	}
	if envelope.EventID != e.ID.String() || envelope.EventType != e.EventType || envelope.SchemaVersion != 1 ||
		!envelope.OccurredAt.Equal(e.OccurredAt) || envelope.Producer != marketDataProducer ||
		!envelope.OccurredAt.Equal(envelope.Payload.ProcessedAt) || !validCorrelationID(envelope.CorrelationID) {
		return errors.New("market quote outbox event envelope is inconsistent")
	}
	if err := envelope.Payload.quote().Validate(); err != nil {
		return fmt.Errorf("validate market quote event payload: %w", err)
	}
	return nil
}

func (e QuoteEvent) ValidateForQuote(quote market.Quote) error {
	if err := quote.Validate(); err != nil {
		return fmt.Errorf("validate market quote: %w", err)
	}
	if err := e.Validate(); err != nil {
		return err
	}
	envelope, err := e.decode()
	if err != nil {
		return err
	}
	if !envelope.Payload.matches(quote) {
		return errors.New("market quote outbox event payload does not match quote")
	}
	return nil
}

func (e QuoteEvent) decode() (quoteEventEnvelope, error) {
	if !json.Valid(e.Body) {
		return quoteEventEnvelope{}, errors.New("market quote outbox event envelope is invalid")
	}
	decoder := json.NewDecoder(bytes.NewReader(e.Body))
	decoder.DisallowUnknownFields()
	var envelope quoteEventEnvelope
	if err := decoder.Decode(&envelope); err != nil {
		return quoteEventEnvelope{}, fmt.Errorf("decode market quote outbox event envelope: %w", err)
	}
	return envelope, nil
}

type QuoteStore interface {
	PersistLatestQuote(context.Context, market.Quote, QuoteEvent) (bool, error)
}

type QuoteIngestor struct {
	store QuoteStore
}

func NewQuoteIngestor(store QuoteStore) (*QuoteIngestor, error) {
	if store == nil {
		return nil, errors.New("market quote store is required")
	}
	return &QuoteIngestor{store: store}, nil
}

// PersistNormalizedQuote stores a validated quote and its event atomically through the repository.
// The correlation ID should identify the poll or collection run that produced the quote.
func (i *QuoteIngestor) PersistNormalizedQuote(ctx context.Context, quote market.Quote, correlationID string) (bool, error) {
	if i == nil || i.store == nil {
		return false, errors.New("market quote ingestor is not initialized")
	}
	if ctx == nil {
		return false, errors.New("market quote ingestion context is required")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	quote = normalizeQuoteTimestamps(quote)
	if err := quote.Validate(); err != nil {
		return false, fmt.Errorf("validate normalized market quote: %w", err)
	}
	if !validCorrelationID(correlationID) {
		return false, errors.New("market quote correlation ID is invalid")
	}
	eventID, err := uuid.NewRandom()
	if err != nil {
		return false, fmt.Errorf("generate market quote event ID: %w", err)
	}
	event, err := NewQuoteUpdatedEvent(eventID, quote, correlationID)
	if err != nil {
		return false, fmt.Errorf("build market quote event: %w", err)
	}
	accepted, err := i.store.PersistLatestQuote(ctx, quote, event)
	if err != nil {
		return false, fmt.Errorf("persist normalized market quote: %w", err)
	}
	return accepted, nil
}

type quoteEventEnvelope struct {
	EventID       string              `json:"event_id"`
	EventType     string              `json:"event_type"`
	SchemaVersion int                 `json:"schema_version"`
	OccurredAt    time.Time           `json:"occurred_at"`
	Producer      string              `json:"producer"`
	CorrelationID string              `json:"correlation_id"`
	Payload       quoteUpdatedPayload `json:"payload"`
}

type quoteUpdatedPayload struct {
	AssetID       uuid.UUID         `json:"asset_id"`
	QuoteCurrency string            `json:"quote_currency"`
	Price         market.Decimal    `json:"price"`
	ProviderID    market.ProviderID `json:"provider_id"`
	EventTime     time.Time         `json:"event_time"`
	ReceivedAt    time.Time         `json:"received_at"`
	ProcessedAt   time.Time         `json:"processed_at"`
	Freshness     market.Freshness  `json:"freshness"`
}

func (p quoteUpdatedPayload) quote() market.Quote {
	return market.Quote{
		AssetID: p.AssetID, QuoteCurrency: p.QuoteCurrency, Price: p.Price, ProviderID: p.ProviderID,
		EventTime: p.EventTime, ReceivedAt: p.ReceivedAt, ProcessedAt: p.ProcessedAt, Freshness: p.Freshness,
	}
}

func (p quoteUpdatedPayload) matches(quote market.Quote) bool {
	return p.AssetID == quote.AssetID && p.QuoteCurrency == quote.QuoteCurrency && p.Price == quote.Price &&
		p.ProviderID == quote.ProviderID && p.EventTime.Equal(quote.EventTime) && p.ReceivedAt.Equal(quote.ReceivedAt) &&
		p.ProcessedAt.Equal(quote.ProcessedAt) && p.Freshness == quote.Freshness
}

func NewQuoteUpdatedEvent(id uuid.UUID, quote market.Quote, correlationID string) (QuoteEvent, error) {
	if id == uuid.Nil {
		return QuoteEvent{}, errors.New("market quote event ID is required")
	}
	if err := quote.Validate(); err != nil {
		return QuoteEvent{}, fmt.Errorf("validate market quote: %w", err)
	}
	if !validCorrelationID(correlationID) {
		return QuoteEvent{}, errors.New("market quote correlation ID is invalid")
	}
	event, err := quoteUpdatedEvent(id, quote, correlationID)
	if err != nil {
		return QuoteEvent{}, err
	}
	if err := event.ValidateForQuote(quote); err != nil {
		return QuoteEvent{}, err
	}
	return event, nil
}

func quoteUpdatedEvent(id uuid.UUID, quote market.Quote, correlationID string) (QuoteEvent, error) {
	occurredAt := quote.ProcessedAt.UTC()
	envelope := quoteEventEnvelope{
		EventID: id.String(), EventType: QuoteUpdatedEventType, SchemaVersion: 1,
		OccurredAt: occurredAt, Producer: marketDataProducer, CorrelationID: correlationID,
		Payload: quoteUpdatedPayload{
			AssetID: quote.AssetID, QuoteCurrency: quote.QuoteCurrency, Price: quote.Price,
			ProviderID: quote.ProviderID, EventTime: quote.EventTime.UTC(), ReceivedAt: quote.ReceivedAt.UTC(),
			ProcessedAt: quote.ProcessedAt.UTC(), Freshness: quote.Freshness,
		},
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		return QuoteEvent{}, fmt.Errorf("marshal market quote event envelope: %w", err)
	}
	return QuoteEvent{ID: id, EventType: QuoteUpdatedEventType, OccurredAt: occurredAt, Body: body}, nil
}

func validCorrelationID(value string) bool {
	return value != "" && len(value) <= 128 && strings.TrimSpace(value) == value
}

func normalizeQuoteTimestamps(quote market.Quote) market.Quote {
	quote.EventTime = quote.EventTime.UTC().Truncate(time.Microsecond)
	quote.ReceivedAt = quote.ReceivedAt.UTC().Truncate(time.Microsecond)
	quote.ProcessedAt = quote.ProcessedAt.UTC().Truncate(time.Microsecond)
	return quote
}
