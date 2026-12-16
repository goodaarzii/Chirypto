package marketrepo

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/goodaarzii/Chirypto/internal/market"
)

func TestMarketCandlesPersistIdempotentlyWithBackfillCursor(t *testing.T) {
	connectionURL := os.Getenv("CHIRYPTO_TEST_MARKET_DATABASE_URL")
	if connectionURL == "" {
		t.Skip("set CHIRYPTO_TEST_MARKET_DATABASE_URL to a disposable migrated market_db to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, connectionURL)
	if err != nil {
		t.Fatalf("connect to integration database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping integration database: %v", err)
	}
	var schemaReady bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('market_candles') IS NOT NULL AND to_regclass('market_candle_backfill_state') IS NOT NULL`).Scan(&schemaReady); err != nil {
		t.Fatalf("check market candle schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("market candle schema is missing; apply market_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create market repository: %v", err)
	}
	assetID := uuid.New()
	providerAssetID := "candle-test-" + uuid.NewString()
	providerID := market.ProviderID("candleintegration." + uuid.NewString())
	now := time.Now().UTC().Truncate(time.Microsecond)
	coveredThrough := now.Truncate(24 * time.Hour)
	nextAttemptAt := coveredThrough.Add(24 * time.Hour)
	asset := market.Asset{ID: assetID, Symbol: "CDL", Name: "Candle Integration Test", AssetType: market.AssetTypeCrypto}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM market_candle_backfill_state WHERE provider_id = $1 AND provider_asset_id = $2`, providerID, providerAssetID); err != nil {
			t.Errorf("delete market candle backfill state: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM market_candles WHERE provider_id = $1 AND provider_asset_id = $2`, providerID, providerAssetID); err != nil {
			t.Errorf("delete market candles: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM provider_asset_mappings WHERE provider_id = $1 AND provider_asset_id = $2`, providerID, providerAssetID); err != nil {
			t.Errorf("delete market candle provider mapping: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM assets WHERE id = $1`, assetID); err != nil {
			t.Errorf("delete market candle test asset: %v", err)
		}
	})
	if err := repository.CreateAsset(ctx, asset, now); err != nil {
		t.Fatalf("create market asset: %v", err)
	}
	reviewedAt := now.Add(-time.Minute)
	mapping := market.ProviderAssetMapping{
		ProviderID: providerID, ProviderAssetID: providerAssetID, AssetID: &assetID,
		Status: market.MappingApproved, SourceSymbol: "CDL", SourceName: "Candle Integration Test", ReviewedAt: &reviewedAt,
	}
	if err := repository.CreateProviderMapping(ctx, mapping, reviewedAt); err != nil {
		t.Fatalf("create approved provider mapping: %v", err)
	}
	openTime := coveredThrough.Add(-72 * time.Hour)
	candle := market.Candle{
		AssetID: assetID, QuoteCurrency: "USD", Interval: "1d",
		Open: "10.00", High: "12.00", Low: "9.00", Close: "11.00", Volume: "123.456",
		OpenTime: openTime, CloseTime: coveredThrough, ProviderID: providerID, ProviderAssetID: providerAssetID,
		ReceivedAt: now.Add(-2 * time.Second), ProcessedAt: now.Add(-time.Second), Freshness: market.FreshnessStale,
	}
	latestCandle := candle
	latestCandle.OpenTime = coveredThrough.Add(-24 * time.Hour)
	latestCandle.CloseTime = coveredThrough
	if err := repository.PersistCandlesAndAdvanceBackfill(ctx, mapping, "USD", "1d", []market.Candle{candle, latestCandle}, coveredThrough, now, nextAttemptAt); err != nil {
		t.Fatalf("persist market candle and coverage: %v", err)
	}
	if err := repository.PersistCandlesAndAdvanceBackfill(ctx, mapping, "USD", "1d", []market.Candle{candle, latestCandle}, coveredThrough, now, nextAttemptAt); err != nil {
		t.Fatalf("replay market candle idempotently: %v", err)
	}
	var count int
	var storedOpen, storedClose string
	var storedProviderAssetID string
	if err := pool.QueryRow(ctx, `SELECT count(*), min(open)::text, min(close)::text, min(provider_asset_id) FROM market_candles WHERE provider_id = $1 AND provider_asset_id = $2`, providerID, providerAssetID).Scan(&count, &storedOpen, &storedClose, &storedProviderAssetID); err != nil {
		t.Fatalf("read persisted market candle: %v", err)
	}
	if count != 2 || storedOpen != "10.00" || storedClose != "11.00" || storedProviderAssetID != providerAssetID {
		t.Fatalf("persisted candle count/open/close/provider identity = %d/%s/%s/%s", count, storedOpen, storedClose, storedProviderAssetID)
	}
	var storedCoverage time.Time
	if err := pool.QueryRow(ctx, `SELECT covered_through FROM market_candle_backfill_state WHERE provider_id = $1 AND provider_asset_id = $2 AND quote_currency = 'USD' AND interval = '1d'`, providerID, providerAssetID).Scan(&storedCoverage); err != nil {
		t.Fatalf("read candle backfill cursor: %v", err)
	}
	if !storedCoverage.UTC().Equal(coveredThrough) {
		t.Fatalf("stored candle coverage = %s, want %s", storedCoverage.UTC(), coveredThrough)
	}
	candidates, err := repository.ListDueCandleBackfills(ctx, providerID, "USD", "1d", nextAttemptAt, 10)
	if err != nil {
		t.Fatalf("list due candle mappings with a missing daily open: %v", err)
	}
	if len(candidates) != 1 || candidates[0].EarliestGap == nil || !candidates[0].EarliestGap.Equal(coveredThrough.Add(-48*time.Hour)) {
		t.Fatalf("detected candle gap = %+v, want the missing UTC open two days before coverage", candidates)
	}
	failedAttemptAt := now.Add(time.Second)
	retryAt := now.Add(candleBackfillRetryDelayForIntegration)
	if err := repository.RecordCandleBackfillAttempt(ctx, providerID, providerAssetID, "USD", "1d", nil, failedAttemptAt, retryAt); err != nil {
		t.Fatalf("record retriable backfill failure: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT covered_through FROM market_candle_backfill_state WHERE provider_id = $1 AND provider_asset_id = $2 AND quote_currency = 'USD' AND interval = '1d'`, providerID, providerAssetID).Scan(&storedCoverage); err != nil {
		t.Fatalf("read candle cursor after retry record: %v", err)
	}
	if !storedCoverage.UTC().Equal(coveredThrough) {
		t.Fatalf("failed backfill erased coverage cursor: got %s, want %s", storedCoverage.UTC(), coveredThrough)
	}
	var dueCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM provider_asset_mappings AS m LEFT JOIN market_candle_backfill_state AS state ON state.provider_id = m.provider_id AND state.provider_asset_id = m.provider_asset_id AND state.quote_currency = 'USD' AND state.interval = '1d' WHERE m.provider_id = $1 AND m.provider_asset_id = $2 AND m.review_status = 'approved' AND COALESCE(state.next_attempt_at, '-infinity'::timestamptz) <= $3`, providerID, providerAssetID, now).Scan(&dueCount); err != nil {
		t.Fatalf("check backfill is deferred: %v", err)
	}
	if dueCount != 0 {
		t.Fatalf("backfill remained due immediately after failure retry scheduling: %d", dueCount)
	}
}

const candleBackfillRetryDelayForIntegration = 5 * time.Minute
