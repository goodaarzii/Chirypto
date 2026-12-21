package messaging

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestPublishValidatesQuoteEventBeforeConnection(t *testing.T) {
	tests := []struct {
		name      string
		subject   string
		messageID string
		body      []byte
	}{
		{name: "unsupported subject", subject: "market.anything.v1", messageID: uuid.NewString(), body: []byte(`{}`)},
		{name: "unsupported alert subject", subject: "app.alert_rule.unknown.v1", messageID: uuid.NewString(), body: []byte(`{}`)},
		{name: "invalid message ID", subject: "market.quote.updated.v1", messageID: "not-a-uuid", body: []byte(`{}`)},
		{name: "empty body", subject: "market.quote.updated.v1", messageID: uuid.NewString()},
		{name: "oversized body", subject: "market.quote.updated.v1", messageID: uuid.NewString(), body: make([]byte, 64*1024+1)},
	}
	client := &Client{}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := client.Publish(context.Background(), test.subject, test.messageID, test.body); err == nil {
				t.Fatal("expected invalid publish request to be rejected before connecting")
			}
		})
	}
}

func TestPublishAllowsDocumentedAlertRuleSubjectsBeforeConnection(t *testing.T) {
	client := &Client{}
	for _, subject := range []string{AlertRuleUpsertedSubject, AlertRuleDeletedSubject} {
		err := client.Publish(context.Background(), subject, uuid.NewString(), []byte(`{}`))
		if err == nil || err.Error() != "NATS client is not initialized" {
			t.Errorf("publish subject %q error=%v, want initialized client error", subject, err)
		}
	}
}

func TestNewAlertWorkerPullConsumerValidatesBeforeBrokerUse(t *testing.T) {
	client := &Client{}
	for _, batchSize := range []int{0, 101} {
		if _, err := client.NewAlertWorkerPullConsumer(context.Background(), batchSize); err == nil {
			t.Errorf("batch size %d was accepted", batchSize)
		}
	}
	if _, err := client.NewAlertWorkerPullConsumer(context.Background(), 10); err == nil || err.Error() != "NATS client is not initialized" {
		t.Fatalf("uninitialized consumer error=%v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.NewAlertWorkerPullConsumer(ctx, 10); err == nil || err != context.Canceled {
		t.Fatalf("canceled consumer setup error=%v", err)
	}
}

func TestNewAlertHistoryPullConsumerValidatesBeforeBrokerUse(t *testing.T) {
	client := &Client{}
	for _, batchSize := range []int{0, 101} {
		if _, err := client.NewAlertHistoryPullConsumer(context.Background(), batchSize); err == nil {
			t.Errorf("batch size %d was accepted", batchSize)
		}
	}
	if _, err := client.NewAlertHistoryPullConsumer(context.Background(), 10); err == nil || err.Error() != "NATS client is not initialized" {
		t.Fatalf("uninitialized consumer error=%v", err)
	}
}

func TestPublishRejectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := (&Client{}).Publish(ctx, "market.quote.updated.v1", uuid.NewString(), []byte(`{}`))
	if err != context.Canceled {
		t.Fatalf("publish error = %v, want context cancellation", err)
	}
}

func TestSubscribeValidatesBeforeConnection(t *testing.T) {
	client := &Client{}
	handler := func([]byte) {}
	tests := []struct {
		name    string
		subject string
		handler func([]byte)
	}{
		{name: "unsupported subject", subject: "market.anything.v1", handler: handler},
		{name: "missing handler", subject: MarketQuoteUpdatedSubject},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := client.Subscribe(context.Background(), test.subject, test.handler); err == nil {
				t.Fatal("expected invalid subscription request to be rejected")
			}
		})
	}
	if _, err := client.Subscribe(context.Background(), MarketQuoteUpdatedSubject, handler); err == nil {
		t.Fatal("expected uninitialized NATS connection to be rejected")
	}
}

func TestSubscribeRejectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&Client{}).Subscribe(ctx, MarketQuoteUpdatedSubject, func([]byte) {})
	if err != context.Canceled {
		t.Fatalf("subscribe error = %v, want context cancellation", err)
	}
}

func TestDefaultSettingsRetryNATSReconnectsUntilClosed(t *testing.T) {
	settings := DefaultSettings()
	if settings.MaxReconnects != -1 {
		t.Fatalf("default maximum reconnects = %d, want -1 (unlimited)", settings.MaxReconnects)
	}
	if err := validateSettings(settings); err != nil {
		t.Fatalf("validate default NATS settings: %v", err)
	}
}

func TestValidateSettingsRejectsUnsupportedNegativeReconnectCount(t *testing.T) {
	settings := DefaultSettings()
	settings.MaxReconnects = -2
	if err := validateSettings(settings); err == nil {
		t.Fatal("expected reconnect counts below the unlimited sentinel to be rejected")
	}
}
