package messaging

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
)

func TestIndependentGatewaySubscriptionsReceiveQuoteBroadcast(t *testing.T) {
	natsURL := os.Getenv("CHIRYPTO_TEST_NATS_URL")
	if natsURL == "" {
		t.Skip("set CHIRYPTO_TEST_NATS_URL to run the live NATS gateway broadcast integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	received := [2]chan []byte{make(chan []byte, 1), make(chan []byte, 1)}
	for index := range received {
		client, err := NewNATSClient(ctx, "chirypto-realtime-integration-"+uuid.NewString(), natsURL, DefaultSettings())
		if err != nil {
			t.Fatalf("create gateway NATS client %d: %v", index+1, err)
		}
		t.Cleanup(func() { _ = client.Close() })

		unsubscribe, err := client.Subscribe(ctx, MarketQuoteUpdatedSubject, func(_ context.Context, body []byte) {
			select {
			case received[index] <- body:
			default:
			}
		})
		if err != nil {
			t.Fatalf("subscribe gateway client %d to quote events: %v", index+1, err)
		}
		t.Cleanup(func() {
			if err := unsubscribe(); err != nil {
				t.Errorf("unsubscribe gateway client %d: %v", index+1, err)
			}
		})
	}

	publisher, err := nats.Connect(natsURL,
		nats.Name("chirypto-realtime-integration-publisher-"+uuid.NewString()),
		nats.Timeout(3*time.Second),
	)
	if err != nil {
		t.Fatal("connect integration quote publisher")
	}
	defer publisher.Close()

	processedAt := time.Now().UTC()
	assetID := uuid.NewString()
	body, err := json.Marshal(map[string]any{
		"event_id":       uuid.NewString(),
		"event_type":     "market.quote.updated.v1",
		"schema_version": 1,
		"occurred_at":    processedAt,
		"producer":       "marketdata",
		"correlation_id": uuid.NewString(),
		"payload": map[string]any{
			"asset_id":       assetID,
			"quote_currency": "USD",
			"price":          "12.34",
			"provider_id":    "test",
			"event_time":     processedAt,
			"received_at":    processedAt,
			"processed_at":   processedAt,
			"freshness":      "fresh",
		},
	})
	if err != nil {
		t.Fatalf("encode integration quote event: %v", err)
	}
	if err := publisher.Publish(MarketQuoteUpdatedSubject, body); err != nil {
		t.Fatal("publish integration quote event")
	}
	if err := publisher.FlushWithContext(ctx); err != nil {
		t.Fatal("flush integration quote event")
	}

	for index, messages := range received {
		select {
		case actual := <-messages:
			if string(actual) != string(body) {
				t.Errorf("gateway client %d received %q, want the published quote event", index+1, actual)
			}
		case <-ctx.Done():
			t.Fatalf("gateway client %d did not receive the broadcast quote: %v", index+1, ctx.Err())
		}
	}
}
