package marketrepo

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMarketRetentionIsBoundedAndPreservesUnpublishedEvents(t *testing.T) {
	connectionURL := os.Getenv("CHIRYPTO_TEST_MARKET_DATABASE_URL")
	if connectionURL == "" {
		t.Skip("set CHIRYPTO_TEST_MARKET_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	poolConfig, err := pgxpool.ParseConfig(connectionURL)
	if err != nil {
		t.Fatalf("parse integration database URL: %v", err)
	}
	poolConfig.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatalf("connect to integration database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping integration database: %v", err)
	}
	connection, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire integration database connection: %v", err)
	}
	_, err = connection.Exec(ctx, `CREATE TEMP TABLE market_candles (
		provider_id text NOT NULL,
		provider_asset_id text NOT NULL,
		quote_currency text NOT NULL,
		interval text NOT NULL,
		open_time timestamptz NOT NULL,
		PRIMARY KEY (provider_id, provider_asset_id, quote_currency, interval, open_time)
	)`)
	if err == nil {
		_, err = connection.Exec(ctx, `CREATE TEMP TABLE market_outbox_events (id uuid PRIMARY KEY, published_at timestamptz, created_at timestamptz NOT NULL)`)
	}
	connection.Release()
	if err != nil {
		t.Fatalf("create isolated retention tables: %v", err)
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create market repository: %v", err)
	}

	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `INSERT INTO market_candles (provider_id, provider_asset_id, quote_currency, interval, open_time) VALUES ('retention.test', 'asset-1', 'USD', '1d', $1), ('retention.test', 'asset-1', 'USD', '1d', $2), ('retention.test', 'asset-1', 'USD', '1d', $3)`, cutoff.Add(-48*time.Hour), cutoff.Add(-24*time.Hour), cutoff); err != nil {
		t.Fatalf("insert candle retention fixtures: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO market_outbox_events (id, published_at, created_at) VALUES
		('00000000-0000-0000-0000-000000000001', $1, $1),
		('00000000-0000-0000-0000-000000000002', $2, $2),
		('00000000-0000-0000-0000-000000000003', $3, $3),
		('00000000-0000-0000-0000-000000000004', NULL, $1)`,
		cutoff.Add(-48*time.Hour), cutoff.Add(-24*time.Hour), cutoff); err != nil {
		t.Fatalf("insert outbox retention fixtures: %v", err)
	}

	deleted, err := repository.DeleteExpiredMarketCandles(ctx, cutoff, 1)
	if err != nil || deleted != 1 {
		t.Fatalf("first candle cleanup deleted %d rows, error = %v; want one row", deleted, err)
	}
	assertRetentionCount(t, ctx, pool, `SELECT count(*) FROM market_candles WHERE open_time < $1`, 1, cutoff)
	deleted, err = repository.DeleteExpiredMarketCandles(ctx, cutoff, 1)
	if err != nil || deleted != 1 {
		t.Fatalf("second candle cleanup deleted %d rows, error = %v; want one row", deleted, err)
	}
	assertRetentionCount(t, ctx, pool, `SELECT count(*) FROM market_candles`, 1)

	deleted, err = repository.DeletePublishedMarketOutboxEvents(ctx, cutoff, 1)
	if err != nil || deleted != 1 {
		t.Fatalf("first outbox cleanup deleted %d rows, error = %v; want one row", deleted, err)
	}
	assertRetentionCount(t, ctx, pool, `SELECT count(*) FROM market_outbox_events WHERE published_at IS NOT NULL AND published_at < $1`, 1, cutoff)
	deleted, err = repository.DeletePublishedMarketOutboxEvents(ctx, cutoff, 1)
	if err != nil || deleted != 1 {
		t.Fatalf("second outbox cleanup deleted %d rows, error = %v; want one row", deleted, err)
	}
	assertRetentionCount(t, ctx, pool, `SELECT count(*) FROM market_outbox_events`, 2)
}

func assertRetentionCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, want int, args ...any) {
	t.Helper()
	var got int
	if err := pool.QueryRow(ctx, query, args...).Scan(&got); err != nil {
		t.Fatalf("count retention rows: %v", err)
	}
	if got != want {
		t.Fatalf("retained row count = %d, want %d", got, want)
	}
}
