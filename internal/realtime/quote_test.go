package realtime

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDecodeQuoteEvent(t *testing.T) {
	processedAt := time.Now().UTC().Truncate(time.Second)
	body := testQuoteEventBody(t, quoteEventEnvelope{
		EventID:       uuid.NewString(),
		EventType:     "market.quote.updated.v1",
		SchemaVersion: 1,
		OccurredAt:    processedAt,
		Producer:      "marketdata",
		CorrelationID: uuid.NewString(),
		Payload: mustMarshal(t, quoteEventPayload{
			AssetID:       uuid.NewString(),
			QuoteCurrency: "USD",
			Price:         "123.4500",
			ProviderID:    "coinlore",
			EventTime:     processedAt.Add(-time.Second),
			ReceivedAt:    processedAt.Add(-time.Second / 2),
			ProcessedAt:   processedAt,
			Freshness:     "fresh",
		}),
	})

	quote, err := DecodeQuoteEvent(body)
	if err != nil {
		t.Fatalf("decode valid quote event: %v", err)
	}
	if quote.Price != "123.4500" || quote.QuoteCurrency != "USD" || quote.Freshness != "fresh" {
		t.Fatalf("decoded quote = %+v, want exact event values", quote)
	}
}

func TestDecodeQuoteEventRejectsInvalidEvents(t *testing.T) {
	processedAt := time.Now().UTC().Truncate(time.Second)
	validPayload := quoteEventPayload{
		AssetID:       uuid.NewString(),
		QuoteCurrency: "USD",
		Price:         "12.34",
		ProviderID:    "coinlore",
		EventTime:     processedAt.Add(-time.Second),
		ReceivedAt:    processedAt.Add(-time.Second / 2),
		ProcessedAt:   processedAt,
		Freshness:     "delayed",
	}
	validEnvelope := quoteEventEnvelope{
		EventID:       uuid.NewString(),
		EventType:     "market.quote.updated.v1",
		SchemaVersion: 1,
		OccurredAt:    processedAt,
		Producer:      "marketdata",
		CorrelationID: uuid.NewString(),
		Payload:       mustMarshal(t, validPayload),
	}
	validEnvelopeBody := testQuoteEventBody(t, validEnvelope)
	unknownEnvelopeBody := append([]byte(nil), validEnvelopeBody[:len(validEnvelopeBody)-1]...)
	unknownEnvelopeBody = append(unknownEnvelopeBody, []byte(`,"unexpected":true}`)...)
	tests := []struct {
		name string
		body []byte
	}{
		{name: "malformed JSON", body: []byte(`{"event_id":`)},
		{name: "wrong event type", body: testQuoteEventBody(t, withEventType(validEnvelope, "market.candle.closed.v1"))},
		{name: "unsupported schema", body: testQuoteEventBody(t, withSchemaVersion(validEnvelope, 2))},
		{name: "unknown envelope field", body: unknownEnvelopeBody},
		{name: "negative price", body: testQuoteEventBody(t, withPayload(t, validEnvelope, withPrice(validPayload, "-1")))},
		{name: "noncanonical price", body: testQuoteEventBody(t, withPayload(t, validEnvelope, withPrice(validPayload, "01.0")))},
		{name: "oversized price", body: testQuoteEventBody(t, withPayload(t, validEnvelope, withPrice(validPayload, strings.Repeat("9", 129))))},
		{name: "unknown payload field", body: testQuoteEventBody(t, withPayload(t, validEnvelope, map[string]any{
			"asset_id": validPayload.AssetID, "quote_currency": "USD", "price": "12.34", "provider_id": "coinlore",
			"event_time": validPayload.EventTime, "received_at": validPayload.ReceivedAt,
			"processed_at": validPayload.ProcessedAt, "freshness": "fresh", "extra": true,
		}))},
		{name: "invalid occurred time", body: testQuoteEventBody(t, withOccurredAt(validEnvelope, processedAt.Add(-time.Second)))},
		{name: "oversized event", body: []byte(strings.Repeat("x", maxQuoteEventBytes+1))},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := DecodeQuoteEvent(test.body); err == nil {
				t.Fatal("expected invalid event to be rejected")
			}
		})
	}
}

func testQuoteEventBody(t *testing.T, envelope quoteEventEnvelope) []byte {
	t.Helper()
	body := mustMarshal(t, envelope)
	return body
}

func mustMarshal(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal test value: %v", err)
	}
	return body
}

func withEventType(envelope quoteEventEnvelope, eventType string) quoteEventEnvelope {
	envelope.EventType = eventType
	return envelope
}

func withSchemaVersion(envelope quoteEventEnvelope, version int) quoteEventEnvelope {
	envelope.SchemaVersion = version
	return envelope
}

func withPayload(t *testing.T, envelope quoteEventEnvelope, payload any) quoteEventEnvelope {
	t.Helper()
	envelope.Payload = mustMarshal(t, payload)
	return envelope
}

func withPrice(payload quoteEventPayload, price string) quoteEventPayload {
	payload.Price = price
	return payload
}

func withOccurredAt(envelope quoteEventEnvelope, occurredAt time.Time) quoteEventEnvelope {
	envelope.OccurredAt = occurredAt
	return envelope
}
