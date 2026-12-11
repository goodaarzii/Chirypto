package messaging

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDefaultSettingsBoundReconnects(t *testing.T) {
	settings := DefaultSettings()
	if settings.ConnectTimeout <= 0 || settings.ReconnectWait <= 0 || settings.MaxReconnects < 0 {
		t.Fatalf("invalid default NATS settings: %+v", settings)
	}
}

func TestNewNATSClientFailureIsBoundedAndRedacted(t *testing.T) {
	settings := DefaultSettings()
	settings.ConnectTimeout = 100 * time.Millisecond
	started := time.Now()
	_, err := NewNATSClient(context.Background(), "test", "nats://user:secret@127.0.0.1:1", settings)
	if err == nil {
		t.Fatal("NewNATSClient succeeded without a NATS server")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("connection error exposed a credential: %v", err)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("connection failure exceeded the expected bound: %s", time.Since(started))
	}
}

func TestClientCloseIsSafeForNil(t *testing.T) {
	var client *Client
	if err := client.Close(); err != nil {
		t.Fatalf("Close on nil client: %v", err)
	}
}
