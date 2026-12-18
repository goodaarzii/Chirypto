package realtime

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestHubPublishesOnlyToMatchingSubscriptionsAndDeduplicates(t *testing.T) {
	hub := NewHub()
	assetID := uuid.NewString()
	matching := hub.Register()
	unmatched := hub.Register()
	defer matching.Close()
	defer unmatched.Close()
	if !matching.Subscribe(uuid.NewString(), []string{assetID}, "USD") {
		t.Fatal("subscribe matching client")
	}
	if !unmatched.Subscribe(uuid.NewString(), []string{uuid.NewString()}, "USD") {
		t.Fatal("subscribe unmatched client")
	}

	quote := testQuoteUpdate(assetID)
	if err := hub.Publish(quote); err != nil {
		t.Fatalf("publish quote: %v", err)
	}
	select {
	case received := <-matching.Deliveries():
		if received.Quote == nil || received.Quote.EventID != quote.EventID {
			t.Fatalf("received delivery = %+v, want quote event %q", received, quote.EventID)
		}
	default:
		t.Fatal("matching subscriber did not receive quote")
	}
	select {
	case received := <-unmatched.Deliveries():
		t.Fatalf("unmatched subscriber received quote: %+v", received)
	default:
	}

	if err := hub.Publish(quote); err != nil {
		t.Fatalf("publish duplicate quote: %v", err)
	}
	select {
	case received := <-matching.Deliveries():
		t.Fatalf("duplicate event was delivered: %+v", received)
	default:
	}
}

func TestHubUnsubscribeReleasesOnlyItsAssetReferences(t *testing.T) {
	hub := NewHub()
	client := hub.Register()
	defer client.Close()
	assetID := uuid.NewString()
	firstSubscription := uuid.NewString()
	secondSubscription := uuid.NewString()
	if !client.Subscribe(firstSubscription, []string{assetID}, "USD") ||
		!client.Subscribe(secondSubscription, []string{assetID}, "USD") {
		t.Fatal("create overlapping subscriptions")
	}
	if !client.Unsubscribe(firstSubscription) {
		t.Fatal("unsubscribe first subscription")
	}
	quote := testQuoteUpdate(assetID)
	if err := hub.Publish(quote); err != nil {
		t.Fatalf("publish quote with remaining subscription: %v", err)
	}
	select {
	case delivery := <-client.Deliveries():
		if delivery.Quote == nil || delivery.Quote.EventID != quote.EventID {
			t.Fatalf("remaining subscription delivery = %+v", delivery)
		}
	default:
		t.Fatal("remaining overlapping subscription did not receive quote")
	}
	if !client.Unsubscribe(secondSubscription) {
		t.Fatal("unsubscribe second subscription")
	}
	quote.EventID = uuid.NewString()
	if err := hub.Publish(quote); err != nil {
		t.Fatalf("publish quote after unsubscribe: %v", err)
	}
	select {
	case received := <-client.Deliveries():
		t.Fatalf("quote delivered after all subscriptions ended: %+v", received)
	default:
	}
}

func TestHubDisconnectsSlowClientAtBoundedQueueCapacity(t *testing.T) {
	hub := NewHub()
	client := hub.Register()
	assetID := uuid.NewString()
	if !client.Subscribe(uuid.NewString(), []string{assetID}, "USD") {
		t.Fatal("subscribe client")
	}
	for range QuoteQueueCapacity {
		if err := hub.Publish(testQuoteUpdate(assetID)); err != nil {
			t.Fatalf("publish quote into bounded queue: %v", err)
		}
	}
	if got := len(client.Deliveries()); got != QuoteQueueCapacity {
		t.Fatalf("queued quote count = %d, want queue capacity %d", got, QuoteQueueCapacity)
	}
	if err := hub.Publish(testQuoteUpdate(assetID)); err != nil {
		t.Fatalf("publish quote to full queue: %v", err)
	}
	select {
	case <-client.Done():
	default:
		t.Fatal("slow client was not disconnected after its queue filled")
	}
	if !client.IsSlow() {
		t.Fatal("client close was not marked as a slow-client disconnect")
	}
	client.Close()
}

func TestHubOrdersSubscriptionAcknowledgementAndQuoteDelivery(t *testing.T) {
	hub := NewHub()
	client := hub.Register()
	defer client.Close()
	assetID := uuid.NewString()
	subscriptionID := uuid.NewString()
	if !client.SubscribeAndSend(subscriptionID, []string{assetID}, "USD", []byte(`{"type":"subscribed"}`)) {
		t.Fatal("subscribe and queue acknowledgement")
	}
	quote := testQuoteUpdate(assetID)
	firstEventID := quote.EventID
	if err := hub.Publish(quote); err != nil {
		t.Fatalf("publish quote after subscription: %v", err)
	}
	if !client.UnsubscribeAndSend(subscriptionID, []byte(`{"type":"unsubscribed"}`)) {
		t.Fatal("unsubscribe and queue acknowledgement")
	}
	quote.EventID = uuid.NewString()
	if err := hub.Publish(quote); err != nil {
		t.Fatalf("publish quote after unsubscribe: %v", err)
	}
	first := <-client.Deliveries()
	second := <-client.Deliveries()
	third := <-client.Deliveries()
	if string(first.Payload) != `{"type":"subscribed"}` || first.Quote != nil {
		t.Fatalf("first delivery = %+v, want subscribe acknowledgement", first)
	}
	if second.Quote == nil || second.Quote.EventID != firstEventID {
		t.Fatalf("second delivery = %+v, want quote before unsubscribe acknowledgement", second)
	}
	if string(third.Payload) != `{"type":"unsubscribed"}` || third.Quote != nil {
		t.Fatalf("third delivery = %+v, want unsubscribe acknowledgement", third)
	}
	select {
	case delivery := <-client.Deliveries():
		t.Fatalf("delivery queued after unsubscribe acknowledgement: %+v", delivery)
	default:
	}
}

func TestClientSubscriptionLimitsAreEnforcedByHub(t *testing.T) {
	hub := NewHub()
	client := hub.Register()
	defer client.Close()
	assets := make([]string, maxClientAssets)
	for index := range assets {
		assets[index] = uuid.NewString()
	}
	if !client.Subscribe(uuid.NewString(), assets, "USD") {
		t.Fatal("subscribe at asset limit")
	}
	if client.Subscribe(uuid.NewString(), []string{uuid.NewString()}, "USD") {
		t.Fatal("hub accepted subscription beyond the asset limit")
	}
	if client.Subscribe(uuid.NewString(), []string{uuid.NewString()}, "EUR") {
		t.Fatal("hub accepted unsupported currency")
	}
}

func testQuoteUpdate(assetID string) QuoteUpdate {
	processedAt := time.Now().UTC().Truncate(time.Second)
	return QuoteUpdate{
		EventID:       uuid.NewString(),
		AssetID:       assetID,
		QuoteCurrency: "USD",
		Price:         "12.34",
		ProviderID:    "coinlore",
		EventTime:     processedAt.Add(-time.Second),
		ReceivedAt:    processedAt.Add(-time.Second / 2),
		ProcessedAt:   processedAt,
		Freshness:     "fresh",
	}
}
