package postgres

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestDefaultSettingsAreBounded(t *testing.T) {
	settings := DefaultSettings()
	if settings.MaxConns < 1 || settings.MinConns < 0 || settings.MinConns > settings.MaxConns ||
		settings.ConnectTimeout <= 0 || settings.MaxConnLifetime <= 0 || settings.MaxConnIdleTime <= 0 {
		t.Fatalf("invalid default pool settings: %+v", settings)
	}
}

func TestNewPoolRejectsInvalidSettings(t *testing.T) {
	settings := DefaultSettings()
	settings.MaxConns = 0
	if _, err := NewPool(context.Background(), "postgres://user:secret@127.0.0.1/db", settings); err == nil {
		t.Fatal("NewPool accepted invalid settings")
	}
}

func TestNewPoolConnectionFailureIsBoundedAndRedacted(t *testing.T) {
	settings := DefaultSettings()
	settings.ConnectTimeout = 100 * time.Millisecond
	started := time.Now()
	_, err := NewPool(context.Background(), "postgres://user:secret@127.0.0.1:1/db?sslmode=disable", settings)
	if err == nil {
		t.Fatal("NewPool succeeded without a PostgreSQL server")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("connection error exposed a credential: %v", err)
	}
	if time.Since(started) > 2*time.Second {
		t.Fatalf("connection failure exceeded the expected bound: %s", time.Since(started))
	}
}

func TestNewPoolWithoutPingAllowsStartupWhenDatabaseIsUnavailable(t *testing.T) {
	settings := DefaultSettings()
	settings.ConnectTimeout = 100 * time.Millisecond

	pool, err := NewPoolWithoutPing(context.Background(), "postgres://user:secret@127.0.0.1:1/db?sslmode=disable", settings)
	if err != nil {
		t.Fatalf("construct PostgreSQL pool without startup ping: %v", err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err == nil {
		t.Fatal("pool unexpectedly connected to an unavailable PostgreSQL server")
	}
}
