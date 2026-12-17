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

func TestPublishRejectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := (&Client{}).Publish(ctx, "market.quote.updated.v1", uuid.NewString(), []byte(`{}`))
	if err != context.Canceled {
		t.Fatalf("publish error = %v, want context cancellation", err)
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
