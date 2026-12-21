package market

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	QuoteUpdatedEventType = "market.quote.updated.v1"
	MarketDataProducer    = "marketdata"
	maximumQuoteEventSize = 64 * 1024
)

type QuoteUpdatedEvent struct {
	EventID       uuid.UUID
	OccurredAt    time.Time
	CorrelationID string
	Quote         Quote
}

type quoteEventEnvelope struct {
	EventID       string            `json:"event_id"`
	EventType     string            `json:"event_type"`
	SchemaVersion int               `json:"schema_version"`
	OccurredAt    time.Time         `json:"occurred_at"`
	Producer      string            `json:"producer"`
	CorrelationID string            `json:"correlation_id"`
	CausationID   string            `json:"causation_id,omitempty"`
	Payload       quoteEventPayload `json:"payload"`
}

type quoteEventPayload struct {
	AssetID       uuid.UUID  `json:"asset_id"`
	QuoteCurrency string     `json:"quote_currency"`
	Price         Decimal    `json:"price"`
	ProviderID    ProviderID `json:"provider_id"`
	EventTime     time.Time  `json:"event_time"`
	ReceivedAt    time.Time  `json:"received_at"`
	ProcessedAt   time.Time  `json:"processed_at"`
	Freshness     Freshness  `json:"freshness"`
}

func DecodeQuoteUpdatedEvent(body []byte) (QuoteUpdatedEvent, error) {
	if len(body) == 0 || len(body) > maximumQuoteEventSize {
		return QuoteUpdatedEvent{}, errors.New("market quote event body size is invalid")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var envelope quoteEventEnvelope
	if err := decoder.Decode(&envelope); err != nil {
		return QuoteUpdatedEvent{}, errors.New("market quote event envelope is invalid")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return QuoteUpdatedEvent{}, errors.New("market quote event must contain one JSON value")
	}
	eventID, err := uuid.Parse(envelope.EventID)
	if err != nil || eventID == uuid.Nil || envelope.EventID != eventID.String() ||
		envelope.EventType != QuoteUpdatedEventType || envelope.SchemaVersion != 1 ||
		envelope.Producer != MarketDataProducer || !validMarketEventID(envelope.CorrelationID) ||
		(envelope.CausationID != "" && !validMarketEventID(envelope.CausationID)) ||
		envelope.OccurredAt.IsZero() || !envelope.OccurredAt.Equal(envelope.Payload.ProcessedAt) {
		return QuoteUpdatedEvent{}, errors.New("market quote event envelope fields are invalid")
	}
	quote := Quote{
		AssetID: envelope.Payload.AssetID, QuoteCurrency: envelope.Payload.QuoteCurrency,
		Price: envelope.Payload.Price, ProviderID: envelope.Payload.ProviderID,
		EventTime: envelope.Payload.EventTime, ReceivedAt: envelope.Payload.ReceivedAt,
		ProcessedAt: envelope.Payload.ProcessedAt, Freshness: envelope.Payload.Freshness,
	}
	if err := quote.Validate(); err != nil {
		return QuoteUpdatedEvent{}, errors.New("market quote event payload is invalid")
	}
	return QuoteUpdatedEvent{
		EventID: eventID, OccurredAt: envelope.OccurredAt.UTC(), CorrelationID: envelope.CorrelationID, Quote: quote,
	}, nil
}

func validMarketEventID(value string) bool {
	return value != "" && len(value) <= 128 && strings.TrimSpace(value) == value
}
