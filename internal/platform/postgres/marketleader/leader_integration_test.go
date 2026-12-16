package marketleader

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgreSQLMarketLeadershipLockIsExclusiveAndReleased(t *testing.T) {
	connectionURL := os.Getenv("CHIRYPTO_TEST_MARKET_DATABASE_URL")
	if connectionURL == "" {
		t.Skip("set CHIRYPTO_TEST_MARKET_DATABASE_URL to a disposable Market Data database to run PostgreSQL leadership integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, connectionURL)
	if err != nil {
		t.Fatalf("connect to integration database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping integration database: %v", err)
	}
	first, err := New(pool)
	if err != nil {
		t.Fatalf("create first market leader: %v", err)
	}
	second, err := New(pool)
	if err != nil {
		t.Fatalf("create second market leader: %v", err)
	}
	firstLease, acquired, err := first.TryAcquire(ctx)
	if err != nil || !acquired {
		t.Fatalf("first leader acquisition = (%v, %v), want an acquired lease", acquired, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if err := firstLease.Release(cleanupCtx); err != nil {
			t.Errorf("release first market leader lease: %v", err)
		}
	})
	if lease, acquired, err := second.TryAcquire(ctx); err != nil || acquired || lease != nil {
		t.Fatalf("second leader acquisition = (lease %v, acquired %v, error %v), want no lease while first is active", lease, acquired, err)
	}
	if err := firstLease.Release(ctx); err != nil {
		t.Fatalf("release first leader lease: %v", err)
	}
	secondLease, acquired, err := second.TryAcquire(ctx)
	if err != nil || !acquired {
		t.Fatalf("second leader acquisition after release = (%v, %v), want an acquired lease", acquired, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if err := secondLease.Release(cleanupCtx); err != nil {
			t.Errorf("release second market leader lease: %v", err)
		}
	})
	if err := secondLease.Release(ctx); err != nil {
		t.Fatalf("release second leader lease: %v", err)
	}
}
