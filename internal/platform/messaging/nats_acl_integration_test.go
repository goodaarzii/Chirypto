package messaging

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

func TestLocalNATSServicePermissions(t *testing.T) {
	urls := map[string]string{
		"admin":       integrationNATSURL(t, "CHIRYPTO_TEST_NATS_ADMIN_URL"),
		"api":         integrationNATSURL(t, "CHIRYPTO_TEST_NATS_API_URL"),
		"marketdata":  integrationNATSURL(t, "CHIRYPTO_TEST_NATS_MARKETDATA_URL"),
		"realtime":    integrationNATSURL(t, "CHIRYPTO_TEST_NATS_REALTIME_URL"),
		"alertworker": integrationNATSURL(t, "CHIRYPTO_TEST_NATS_ALERTWORKER_URL"),
	}
	for _, connectionURL := range urls {
		if connectionURL == "" {
			t.Skip("local NATS service URLs are not configured")
		}
	}

	admin := newIntegrationNATSClient(t, urls["admin"])
	js, err := jetstream.New(admin.connection)
	if err != nil {
		t.Fatalf("initialize local NATS JetStream admin client: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = js.Stream(ctx, AlertEventsStreamName)
	streamCreatedForTest := err != nil
	if streamCreatedForTest {
		_, err = js.CreateStream(ctx, jetstream.StreamConfig{
			Name: AlertEventsStreamName,
			Subjects: []string{
				MarketQuoteUpdatedSubject, "market.candle.closed.v1", "market.provider.status_changed.v1",
				AlertRuleUpsertedSubject, AlertRuleDeletedSubject, AlertTriggeredSubject, NotificationDeliverySubject,
			},
			Storage: jetstream.MemoryStorage,
			MaxAge:  time.Minute,
		})
		if err != nil {
			t.Fatalf("create temporary local NATS event stream: %v", err)
		}
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cleanupCancel()
			if err := js.DeleteStream(cleanupCtx, AlertEventsStreamName); err != nil {
				t.Errorf("remove temporary local NATS event stream: %v", err)
			}
		})
	}

	api := newIntegrationNATSClient(t, urls["api"])
	worker := newIntegrationNATSClient(t, urls["alertworker"])
	marketData := newIntegrationNATSClient(t, urls["marketdata"])
	realtime := newIntegrationNATSClient(t, urls["realtime"])

	if streamCreatedForTest {
		for _, test := range []struct {
			name    string
			client  *Client
			subject string
		}{
			{name: "Market Data quote producer", client: marketData, subject: MarketQuoteUpdatedSubject},
			{name: "API rule producer", client: api, subject: AlertRuleUpsertedSubject},
			{name: "Alert Worker event producer", client: worker, subject: AlertTriggeredSubject},
		} {
			t.Run(test.name, func(t *testing.T) {
				if err := test.client.Publish(ctx, test.subject, uuid.NewString(), []byte(`{}`)); err != nil {
					t.Fatalf("allowed JetStream publish failed: %v", err)
				}
			})
		}
	} else {
		t.Log("existing CHIRYPTO_EVENTS stream found; skipped publishing test events to avoid changing its retained data")
	}

	if _, err := api.NewAlertHistoryPullConsumer(ctx, 1); err != nil {
		t.Fatalf("API identity could not create its history consumer: %v", err)
	}
	if _, err := worker.NewAlertWorkerPullConsumer(ctx, 1); err != nil {
		t.Fatalf("Alert Worker identity could not create its durable consumer: %v", err)
	}

	if _, err := realtime.Subscribe(ctx, MarketQuoteUpdatedSubject, func(context.Context, []byte) {}); err != nil {
		t.Fatalf("Realtime identity could not subscribe to quote updates: %v", err)
	}
	marketDataJS, err := jetstream.New(marketData.connection)
	if err != nil {
		t.Fatalf("initialize Market Data JetStream client: %v", err)
	}
	if _, err := marketDataJS.Stream(ctx, AlertEventsStreamName); err != nil {
		t.Fatalf("Market Data identity could not inspect the event stream: %v", err)
	}
	for _, test := range []struct {
		name    string
		url     string
		publish string
	}{
		{name: "API cannot publish market quotes", url: urls["api"], publish: MarketQuoteUpdatedSubject},
		{name: "Market Data cannot publish alert rules", url: urls["marketdata"], publish: AlertRuleUpsertedSubject},
		{name: "Realtime cannot publish", url: urls["realtime"], publish: MarketQuoteUpdatedSubject},
		{name: "Alert Worker cannot publish rules", url: urls["alertworker"], publish: AlertRuleDeletedSubject},
	} {
		t.Run(test.name, func(t *testing.T) {
			expectNATSPermissionDenied(t, test.url, true, test.publish)
		})
	}
	for _, test := range []struct {
		name string
		url  string
	}{
		{name: "API cannot subscribe to quote subject", url: urls["api"]},
		{name: "Market Data cannot subscribe to quote subject", url: urls["marketdata"]},
		{name: "Alert Worker cannot subscribe to quote subject", url: urls["alertworker"]},
	} {
		t.Run(test.name, func(t *testing.T) {
			expectNATSPermissionDenied(t, test.url, false, MarketQuoteUpdatedSubject)
		})
	}
}

func integrationNATSURL(t *testing.T, environmentName string) string {
	t.Helper()
	return strings.TrimSpace(os.Getenv(environmentName))
}

func newIntegrationNATSClient(t *testing.T, connectionURL string) *Client {
	t.Helper()
	client, err := NewNATSClient(context.Background(), "nats-acl-integration-test", connectionURL, DefaultSettings())
	if err != nil {
		t.Fatalf("connect local NATS identity: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func expectNATSPermissionDenied(t *testing.T, connectionURL string, publish bool, subject string) {
	t.Helper()

	errorsSeen := make(chan error, 1)
	connection, err := nats.Connect(connectionURL,
		nats.Timeout(3*time.Second),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			select {
			case errorsSeen <- err:
			default:
			}
		}),
	)
	if err != nil {
		t.Fatalf("connect local NATS identity for denial check: %v", err)
	}
	defer connection.Close()

	if publish {
		err = connection.Publish(subject, []byte("acl-denial-check"))
	} else {
		_, err = connection.Subscribe(subject, func(*nats.Msg) {})
	}
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "permission") {
		return
	}
	if err != nil {
		t.Fatalf("start denied NATS operation: %v", err)
	}
	if err := connection.FlushTimeout(2 * time.Second); err != nil && strings.Contains(strings.ToLower(err.Error()), "permission") {
		return
	}
	select {
	case permissionErr := <-errorsSeen:
		if !strings.Contains(strings.ToLower(permissionErr.Error()), "permission") {
			t.Fatalf("NATS operation failed for a non-permission reason: %v", permissionErr)
		}
	case <-time.After(time.Second):
		t.Fatalf("NATS broker allowed unexpected operation on %q", subject)
	}
}
