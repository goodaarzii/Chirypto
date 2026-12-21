package market

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDecodeQuoteUpdatedEventPreservesProviderAndFreshness(t *testing.T) {
	eventID := uuid.New()
	processedAt := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	body := quoteEventJSON(t, eventID, "market.quote.updated.v1", map[string]any{
		"asset_id": uuid.New().String(), "quote_currency": "USD", "price": "123.4500", "provider_id": "coinlore",
		"event_time": processedAt.Add(-time.Minute), "received_at": processedAt.Add(-time.Second),
		"processed_at": processedAt, "freshness": "fresh",
	})
	event, err := DecodeQuoteUpdatedEvent(body)
	if err != nil {
		t.Fatal(err)
	}
	if event.EventID != eventID || event.Quote.ProviderID != "coinlore" || event.Quote.Price != Decimal("123.4500") ||
		event.Quote.Freshness != FreshnessFresh || !event.OccurredAt.Equal(processedAt) {
		t.Fatalf("decoded quote event=%+v", event)
	}
}

func TestDecodeQuoteUpdatedEventRejectsMalformedOrInconsistentData(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	valid := map[string]any{
		"asset_id": uuid.New().String(), "quote_currency": "USD", "price": "1", "provider_id": "coinlore",
		"event_time": now, "received_at": now, "processed_at": now, "freshness": "fresh",
	}
	tests := []struct {
		name string
		body []byte
	}{
		{name: "empty", body: nil},
		{name: "malformed JSON", body: []byte(`{"event_id":`)},
		{name: "unsupported type", body: quoteEventJSON(t, uuid.New(), "market.unknown.v1", valid)},
		{name: "unknown field", body: quoteEventJSON(t, uuid.New(), QuoteUpdatedEventType, map[string]any{
			"asset_id": uuid.New().String(), "quote_currency": "USD", "price": "1", "provider_id": "coinlore",
			"event_time": now, "received_at": now, "processed_at": now, "freshness": "fresh", "owner_id": uuid.New().String(),
		})},
		{name: "invalid decimal", body: quoteEventJSON(t, uuid.New(), QuoteUpdatedEventType, map[string]any{
			"asset_id": uuid.New().String(), "quote_currency": "USD", "price": "1e3", "provider_id": "coinlore",
			"event_time": now, "received_at": now, "processed_at": now, "freshness": "fresh",
		})},
		{name: "occurred time mismatch", body: quoteEventJSONAt(t, uuid.New(), QuoteUpdatedEventType, now.Add(time.Second), valid)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := DecodeQuoteUpdatedEvent(test.body); err == nil {
				t.Fatal("expected invalid quote event to be rejected")
			}
		})
	}
}

func quoteEventJSON(t *testing.T, eventID uuid.UUID, eventType string, payload map[string]any) []byte {
	t.Helper()
	processedAt, ok := payload["processed_at"].(time.Time)
	if !ok {
		processedAt = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	}
	return quoteEventJSONAt(t, eventID, eventType, processedAt, payload)
}

func quoteEventJSONAt(t *testing.T, eventID uuid.UUID, eventType string, occurredAt time.Time, payload map[string]any) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"event_id": eventID.String(), "event_type": eventType, "schema_version": 1,
		"occurred_at": occurredAt, "producer": MarketDataProducer, "correlation_id": "market-test", "payload": payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}
