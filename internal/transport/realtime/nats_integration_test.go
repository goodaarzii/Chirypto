package realtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"

	"github.com/goodaarzii/Chirypto/internal/platform/messaging"
	apprealtime "github.com/goodaarzii/Chirypto/internal/realtime"
)

func TestLiveNATSQuoteReachesSubscribedWebSocket(t *testing.T) {
	natsURL := os.Getenv("CHIRYPTO_TEST_NATS_URL")
	if natsURL == "" {
		t.Skip("set CHIRYPTO_TEST_NATS_URL to run the live NATS-to-WebSocket integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	hub := apprealtime.NewHub()
	natsClient, err := messaging.NewNATSClient(ctx, "chirypto-realtime-ws-integration-"+uuid.NewString(), natsURL, messaging.DefaultSettings())
	if err != nil {
		t.Fatalf("connect realtime NATS subscriber: %v", err)
	}
	t.Cleanup(func() { _ = natsClient.Close() })

	subscriptionErrors := make(chan error, 1)
	unsubscribe, err := natsClient.Subscribe(ctx, messaging.MarketQuoteUpdatedSubject, func(_ context.Context, body []byte) {
		quote, err := apprealtime.DecodeQuoteEvent(body)
		if err == nil {
			err = hub.Publish(quote)
		}
		if err != nil {
			select {
			case subscriptionErrors <- err:
			default:
			}
		}
	})
	if err != nil {
		t.Fatalf("subscribe realtime NATS client: %v", err)
	}
	t.Cleanup(func() {
		if err := unsubscribe(); err != nil {
			t.Errorf("unsubscribe realtime NATS client: %v", err)
		}
	})

	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		ctx, verifier, hub, testAssetLookup{}, nil, newTestUserAssetLimiter(),
	))
	t.Cleanup(server.Close)
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("dial realtime WebSocket: %v", err)
	}
	t.Cleanup(func() { _ = connection.CloseNow() })

	assetID := uuid.NewString()
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "live-nats-subscribe", AssetIDs: []string{assetID}, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "subscribed" {
		t.Fatalf("subscribe response = %+v, want subscribed", response)
	}

	processedAt := time.Now().UTC().Truncate(time.Millisecond)
	eventBody, err := json.Marshal(map[string]any{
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
			"provider_id":    "test-provider",
			"event_time":     processedAt,
			"received_at":    processedAt,
			"processed_at":   processedAt,
			"freshness":      "fresh",
		},
	})
	if err != nil {
		t.Fatalf("encode quote event: %v", err)
	}
	publisher, err := nats.Connect(natsURL,
		nats.Name("chirypto-realtime-ws-publisher-"+uuid.NewString()),
		nats.Timeout(3*time.Second),
	)
	if err != nil {
		t.Fatalf("connect quote publisher: %v", err)
	}
	defer publisher.Close()
	if err := publisher.Publish(messaging.MarketQuoteUpdatedSubject, eventBody); err != nil {
		t.Fatalf("publish quote event: %v", err)
	}
	if err := publisher.FlushWithContext(ctx); err != nil {
		t.Fatalf("flush quote event: %v", err)
	}

	response := readRealtimeMessage(t, connection, ctx)
	if response.Type != "quote_update" || response.AssetID != assetID || response.Price != "12.34" ||
		response.ProviderID != "test-provider" || response.EventTime == "" || response.ReceivedAt == "" {
		t.Fatalf("quote response = %+v, want source-tagged update for asset %q", response, assetID)
	}
	select {
	case err := <-subscriptionErrors:
		t.Fatalf("NATS quote handler rejected published event: %v", err)
	default:
	}
}
