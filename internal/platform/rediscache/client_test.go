package rediscache

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDefaultSettingsBoundConnectionRetries(t *testing.T) {
	settings := DefaultSettings()
	if settings.DialTimeout <= 0 || settings.ConnectTimeout <= 0 || settings.PoolSize < 1 ||
		settings.MaxActiveConns < settings.PoolSize || settings.MaxRetries < 0 || settings.MaxRetryBackoff <= 0 {
		t.Fatalf("invalid default Redis settings: %+v", settings)
	}
}

func TestNewClientFailureIsBoundedAndRedacted(t *testing.T) {
	settings := DefaultSettings()
	settings.ConnectTimeout = 100 * time.Millisecond
	settings.DialTimeout = 50 * time.Millisecond
	started := time.Now()
	_, err := NewClient(context.Background(), "redis://:secret@127.0.0.1:1/0", settings)
	if err == nil {
		t.Fatal("NewClient succeeded without a Redis server")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("connection error exposed a credential: %v", err)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("connection failure exceeded the expected bound: %s", time.Since(started))
	}
}

func TestNewClientWithoutPingAllowsMarketDataStartupDuringRedisOutage(t *testing.T) {
	client, err := NewClientWithoutPing("redis://:secret@127.0.0.1:1/0", DefaultSettings())
	if err != nil {
		t.Fatalf("construct lazy Redis client: %v", err)
	}
	defer client.Close()
	if _, found, err := client.Get(context.Background(), "market:read:v1:test:key"); err == nil || found {
		t.Fatalf("Redis read result = found %v, error %v; want outage error", found, err)
	}
	if err := client.Set(context.Background(), "market:read:v1:test:key", []byte("value"), time.Second); err == nil {
		t.Fatal("Redis cache write succeeded without a Redis server")
	}
}

func TestClientCloseIsSafeForNil(t *testing.T) {
	var client *Client
	if err := client.Close(); err != nil {
		t.Fatalf("Close on nil client: %v", err)
	}
}
