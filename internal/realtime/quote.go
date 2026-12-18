package realtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
)

const maxQuoteEventBytes = 64 << 10

type QuoteUpdate struct {
	EventID       string
	AssetID       string
	QuoteCurrency string
	Price         string
	ProviderID    string
	EventTime     time.Time
	ReceivedAt    time.Time
	ProcessedAt   time.Time
	Freshness     string
}

type quoteEventEnvelope struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	SchemaVersion int             `json:"schema_version"`
	OccurredAt    time.Time       `json:"occurred_at"`
	Producer      string          `json:"producer"`
	CorrelationID string          `json:"correlation_id"`
	CausationID   string          `json:"causation_id,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

type quoteEventPayload struct {
	AssetID       string    `json:"asset_id"`
	QuoteCurrency string    `json:"quote_currency"`
	Price         string    `json:"price"`
	ProviderID    string    `json:"provider_id"`
	EventTime     time.Time `json:"event_time"`
	ReceivedAt    time.Time `json:"received_at"`
	ProcessedAt   time.Time `json:"processed_at"`
	Freshness     string    `json:"freshness"`
}

func DecodeQuoteEvent(body []byte) (QuoteUpdate, error) {
	if len(body) == 0 || len(body) > maxQuoteEventBytes {
		return QuoteUpdate{}, errors.New("quote event size is invalid")
	}
	var envelope quoteEventEnvelope
	if err := decodeStrictJSON(body, &envelope); err != nil {
		return QuoteUpdate{}, errors.New("quote event envelope is invalid")
	}
	eventID, err := uuid.Parse(envelope.EventID)
	if err != nil || eventID == uuid.Nil || eventID.String() != envelope.EventID ||
		envelope.EventType != "market.quote.updated.v1" || envelope.SchemaVersion != 1 ||
		envelope.OccurredAt.IsZero() || envelope.Producer != "marketdata" ||
		!validBoundedString(envelope.CorrelationID, 128) ||
		(envelope.CausationID != "" && !validBoundedString(envelope.CausationID, 128)) {
		return QuoteUpdate{}, errors.New("quote event envelope fields are invalid")
	}
	var payload quoteEventPayload
	if err := decodeStrictJSON(envelope.Payload, &payload); err != nil {
		return QuoteUpdate{}, errors.New("quote event payload is invalid")
	}
	quote := QuoteUpdate{
		EventID:       envelope.EventID,
		AssetID:       payload.AssetID,
		QuoteCurrency: payload.QuoteCurrency,
		Price:         payload.Price,
		ProviderID:    payload.ProviderID,
		EventTime:     payload.EventTime,
		ReceivedAt:    payload.ReceivedAt,
		ProcessedAt:   payload.ProcessedAt,
		Freshness:     payload.Freshness,
	}
	if !envelope.OccurredAt.Equal(quote.ProcessedAt) || quote.Validate() != nil {
		return QuoteUpdate{}, errors.New("quote event payload fields are invalid")
	}
	return quote, nil
}

func (q QuoteUpdate) Validate() error {
	assetID, err := uuid.Parse(q.AssetID)
	if err != nil || assetID == uuid.Nil || assetID.String() != q.AssetID {
		return errors.New("quote asset ID is invalid")
	}
	eventID, err := uuid.Parse(q.EventID)
	if err != nil || eventID == uuid.Nil || eventID.String() != q.EventID {
		return errors.New("quote event ID is invalid")
	}
	if !validCurrency(q.QuoteCurrency) || !validDecimal(q.Price) || !validProviderID(q.ProviderID) ||
		q.EventTime.IsZero() || q.ReceivedAt.IsZero() || q.ProcessedAt.IsZero() {
		return errors.New("quote fields are invalid")
	}
	switch q.Freshness {
	case "fresh", "delayed", "stale":
		return nil
	default:
		return errors.New("quote freshness is invalid")
	}
}

func decodeStrictJSON(body []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("JSON message contains trailing data")
	}
	return nil
}

func validBoundedString(value string, maxLength int) bool {
	return value != "" && len(value) <= maxLength && strings.TrimSpace(value) == value
}

func validCurrency(value string) bool {
	if len(value) < 3 || len(value) > 8 {
		return false
	}
	for _, char := range value {
		if char < 'A' || char > 'Z' {
			return false
		}
	}
	return true
}

func validDecimal(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	position := 0
	for position < len(value) && value[position] >= '0' && value[position] <= '9' {
		position++
	}
	if position == 0 || (position > 1 && value[0] == '0') {
		return false
	}
	if position < len(value) && value[position] == '.' {
		position++
		fractionStart := position
		for position < len(value) && value[position] >= '0' && value[position] <= '9' {
			position++
		}
		if position == fractionStart {
			return false
		}
	}
	return position == len(value)
}

func validProviderID(value string) bool {
	if !validBoundedString(value, 64) {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') && char != '.' && char != '_' && char != '-' {
			return false
		}
	}
	return true
}
