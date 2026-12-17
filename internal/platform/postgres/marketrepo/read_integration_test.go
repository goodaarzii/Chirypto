package marketrepo

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/goodaarzii/Chirypto/internal/app/marketread"
	"github.com/goodaarzii/Chirypto/internal/market"
)

func TestCanonicalMarketReadQueries(t *testing.T) {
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
	if err := pool.QueryRow(ctx, `SELECT to_regclass('assets') IS NOT NULL AND to_regclass('provider_asset_mappings') IS NOT NULL AND to_regclass('latest_quotes') IS NOT NULL AND to_regclass('market_candles') IS NOT NULL`).Scan(&schemaReady); err != nil {
		t.Fatalf("check market read schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("market read schema is missing; apply market_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create market repository: %v", err)
	}
	providerID := market.ProviderID("integration.read." + uuid.NewString())
	otherProviderID := market.ProviderID("integration.other." + uuid.NewString())
	assetIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	providerAssetIDs := []string{"read-asset-1", "read-asset-2", "read-unapproved", "read-no-quote", "other-asset-1", "other-asset-2"}
	assets := []market.Asset{
		{ID: assetIDs[0], Symbol: "TST", Name: "Bitcoin Alpha", AssetType: market.AssetTypeCrypto},
		{ID: assetIDs[1], Symbol: "TST", Name: "Bitcoin Beta", AssetType: market.AssetTypeCrypto},
		{ID: assetIDs[2], Symbol: "UNP", Name: "Unapproved Only", AssetType: market.AssetTypeCrypto},
		{ID: assetIDs[3], Symbol: "NOQ", Name: "No Quote", AssetType: market.AssetTypeCrypto},
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM market_candles WHERE asset_id = ANY($1::uuid[])`, assetIDs); err != nil {
			t.Errorf("delete integration market candles: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM latest_quotes WHERE asset_id = ANY($1::uuid[])`, assetIDs); err != nil {
			t.Errorf("delete integration market quotes: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM provider_asset_mappings WHERE provider_id = ANY($1::text[]) AND provider_asset_id = ANY($2::text[])`, []string{string(providerID), string(otherProviderID)}, providerAssetIDs); err != nil {
			t.Errorf("delete integration provider mappings: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM assets WHERE id = ANY($1::uuid[])`, assetIDs); err != nil {
			t.Errorf("delete integration market assets: %v", err)
		}
	})
	for _, asset := range assets {
		if err := repository.CreateAsset(ctx, asset, now); err != nil {
			t.Fatalf("create canonical asset: %v", err)
		}
	}
	for index := range assets {
		mapping := market.ProviderAssetMapping{
			ProviderID: providerID, ProviderAssetID: providerAssetIDs[index],
			Status: market.MappingPendingReview, SourceSymbol: assets[index].Symbol, SourceName: assets[index].Name,
		}
		if err := repository.CreateProviderMapping(ctx, mapping, now); err != nil {
			t.Fatalf("create provider mapping: %v", err)
		}
		if index == 2 {
			continue
		}
		if err := repository.ReviewProviderMapping(ctx, providerID, providerAssetIDs[index], market.MappingApproved, &assetIDs[index], now.Add(time.Second)); err != nil {
			t.Fatalf("approve provider mapping: %v", err)
		}
	}
	otherMapping := market.ProviderAssetMapping{
		ProviderID: otherProviderID, ProviderAssetID: providerAssetIDs[4], Status: market.MappingPendingReview,
		SourceSymbol: assets[0].Symbol, SourceName: assets[0].Name,
	}
	if err := repository.CreateProviderMapping(ctx, otherMapping, now); err != nil {
		t.Fatalf("create second-provider mapping: %v", err)
	}
	if err := repository.ReviewProviderMapping(ctx, otherProviderID, providerAssetIDs[4], market.MappingApproved, &assetIDs[0], now.Add(time.Second)); err != nil {
		t.Fatalf("approve second-provider mapping: %v", err)
	}
	otherMoverMapping := market.ProviderAssetMapping{
		ProviderID: otherProviderID, ProviderAssetID: providerAssetIDs[5], Status: market.MappingPendingReview,
		SourceSymbol: assets[1].Symbol, SourceName: assets[1].Name,
	}
	if err := repository.CreateProviderMapping(ctx, otherMoverMapping, now); err != nil {
		t.Fatalf("create second-provider mover mapping: %v", err)
	}
	if err := repository.ReviewProviderMapping(ctx, otherProviderID, providerAssetIDs[5], market.MappingApproved, &assetIDs[1], now.Add(time.Second)); err != nil {
		t.Fatalf("approve second-provider mover mapping: %v", err)
	}
	asOf := now.Add(time.Second)
	insertQuote := func(assetID uuid.UUID, quoteProvider string, price string, eventTime time.Time) {
		t.Helper()
		receivedAt := eventTime.Add(time.Second)
		processedAt := receivedAt.Add(time.Second)
		if _, err := pool.Exec(ctx, `
INSERT INTO latest_quotes (asset_id, quote_currency, provider_id, price, event_time, received_at, processed_at, freshness)
VALUES ($1, 'USD', $2, $3::numeric, $4, $5, $6, 'stale')`, assetID, quoteProvider, price, eventTime, receivedAt, processedAt); err != nil {
			t.Fatalf("insert integration market quote: %v", err)
		}
	}
	insertQuote(assetIDs[0], string(providerID), "123.4500", asOf.Add(-2*time.Minute))
	insertQuote(assetIDs[1], string(providerID), "45.6700", asOf.Add(-10*time.Minute))
	insertQuote(assetIDs[1], "integration.unapproved", "999.00", asOf)
	insertCandle := func(assetID uuid.UUID, candleProvider market.ProviderID, providerAssetID, currency, interval string, openTime time.Time, open string) {
		t.Helper()
		closeTime := openTime.Add(24 * time.Hour)
		if _, err := pool.Exec(ctx, `
INSERT INTO market_candles (asset_id, provider_id, provider_asset_id, quote_currency, interval, open_time, close_time,
                            open, high, low, close, volume, received_at, processed_at, freshness)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $8::numeric + 2, $8::numeric - 2, $8::numeric + 1, '100.000', $7, $7 + interval '1 second', 'fresh')`,
			assetID, string(candleProvider), providerAssetID, currency, interval, openTime, closeTime, open); err != nil {
			t.Fatalf("insert integration market candle: %v", err)
		}
	}
	candleStart := now.Truncate(24 * time.Hour)
	insertCandle(assetIDs[0], providerID, providerAssetIDs[0], "USD", "1d", candleStart, "10.000000000000000001")
	insertCandle(assetIDs[0], providerID, providerAssetIDs[0], "USD", "1d", candleStart.Add(48*time.Hour), "11.00")
	insertCandle(assetIDs[0], otherProviderID, providerAssetIDs[4], "USD", "1d", candleStart, "20.00")
	insertCandle(assetIDs[0], providerID, providerAssetIDs[2], "USD", "1d", candleStart.Add(24*time.Hour), "30.00")
	insertCandle(assetIDs[0], providerID, providerAssetIDs[0], "EUR", "1d", candleStart.Add(24*time.Hour), "40.00")
	insertCandle(assetIDs[0], providerID, providerAssetIDs[0], "USD", "1h", candleStart.Add(24*time.Hour), "50.00")
	moverStart := candleStart.Add(-31 * 24 * time.Hour)
	for day := 0; day <= 30; day++ {
		insertCandle(assetIDs[1], providerID, providerAssetIDs[1], "USD", "1d", moverStart.Add(time.Duration(day)*24*time.Hour), strconv.Itoa(100+day)+".00")
	}
	insertCandle(assetIDs[1], otherProviderID, providerAssetIDs[5], "USD", "1d", moverStart.Add(23*24*time.Hour), "200.00")
	insertCandle(assetIDs[1], otherProviderID, providerAssetIDs[5], "USD", "1d", moverStart.Add(30*24*time.Hour), "210.00")

	page, err := repository.ListCanonicalAssets(ctx, "bitcoin", 1, 1)
	if err != nil {
		t.Fatalf("search canonical assets: %v", err)
	}
	if page.TotalCount != 2 || len(page.Assets) != 1 || page.Assets[0].ID != assetIDs[1] {
		t.Fatalf("canonical search page = %+v, want the second Bitcoin asset of two", page)
	}
	page, err = repository.ListCanonicalAssets(ctx, "TST", 20, 0)
	if err != nil || page.TotalCount != 2 || len(page.Assets) != 2 || page.Assets[0].Symbol != page.Assets[1].Symbol {
		t.Fatalf("duplicate symbol list = %+v, error = %v", page, err)
	}
	allAssets, err := repository.ListCanonicalAssets(ctx, "", marketread.MaximumPageSize, 0)
	if err != nil || allAssets.TotalCount != 3 || len(allAssets.Assets) != 3 {
		t.Fatalf("canonical asset list = %+v, error = %v; want pending-only asset excluded", allAssets, err)
	}
	if _, err := repository.FindCanonicalAsset(ctx, assetIDs[2]); !errors.Is(err, market.ErrAssetNotFound) {
		t.Fatalf("pending-only asset error = %v, want not found", err)
	}
	if asset, err := repository.FindCanonicalAsset(ctx, assetIDs[3]); err != nil || asset.ID != assetIDs[3] {
		t.Fatalf("canonical asset without a quote = %+v, error = %v", asset, err)
	}
	quote, err := repository.FindLatestCanonicalQuote(ctx, assetIDs[1], market.QuoteCurrencyUSD)
	if err != nil {
		t.Fatalf("find latest approved quote: %v", err)
	}
	if quote.ProviderID != providerID || quote.Price != "45.6700" {
		t.Fatalf("selected quote = %+v, want approved provider and exact decimal", quote)
	}
	if _, err := repository.FindLatestCanonicalQuote(ctx, assetIDs[2], market.QuoteCurrencyUSD); !errors.Is(err, market.ErrQuoteNotFound) {
		t.Fatalf("pending-only quote error = %v, want not found", err)
	}
	policy := market.DefaultFreshnessPolicy()
	overview, err := repository.GetMarketOverview(ctx, market.QuoteCurrencyUSD, asOf, policy)
	if err != nil {
		t.Fatalf("get overview: %v", err)
	}
	if overview.CanonicalAssetCount != 3 || overview.QuotedAssetCount != 2 || overview.FreshQuoteCount != 1 ||
		overview.DelayedQuoteCount != 1 || overview.StaleQuoteCount != 0 || overview.UnquotedAssetCount != 1 {
		t.Fatalf("overview = %+v", overview)
	}
	insertQuote(assetIDs[3], string(providerID), "7.25", asOf.Add(time.Minute))
	overview, err = repository.GetMarketOverview(ctx, market.QuoteCurrencyUSD, asOf, policy)
	if err != nil {
		t.Fatalf("get overview with future event: %v", err)
	}
	if overview.StaleQuoteCount != 1 || overview.UnquotedAssetCount != 0 {
		t.Fatalf("future-dated quote overview = %+v, want it classified stale", overview)
	}

	candlePage, err := repository.ListCanonicalCandles(ctx, assetIDs[0], market.QuoteCurrencyUSD, market.CandleIntervalDaily,
		candleStart, candleStart.Add(72*time.Hour), 100, 0)
	if err != nil {
		t.Fatalf("list canonical daily candles: %v", err)
	}
	if candlePage.TotalCount != 3 || len(candlePage.Candles) != 3 ||
		candlePage.Candles[0].ProviderID != otherProviderID || candlePage.Candles[1].ProviderID != providerID ||
		candlePage.Candles[0].OpenTime != candlePage.Candles[1].OpenTime || candlePage.Candles[2].OpenTime.Sub(candlePage.Candles[1].OpenTime) != 48*time.Hour ||
		candlePage.Candles[1].Open != "10.000000000000000001" {
		t.Fatalf("canonical candle page = %+v, want separate approved providers, exact decimals, and an unfilled daily gap", candlePage)
	}
	candlePage, err = repository.ListCanonicalCandles(ctx, assetIDs[0], market.QuoteCurrencyUSD, market.CandleIntervalDaily,
		candleStart, candleStart.Add(72*time.Hour), 2, 1)
	if err != nil || candlePage.TotalCount != 3 || len(candlePage.Candles) != 2 || candlePage.Candles[0].ProviderID != providerID {
		t.Fatalf("paginated candle page = %+v, error = %v", candlePage, err)
	}
	for _, windowDays := range []int{1, 7, 30} {
		candidates, err := repository.ListMoverCandidates(ctx, windowDays, asOf)
		if err != nil {
			t.Fatalf("list %d-day mover candidates: %v", windowDays, err)
		}
		if len(candidates) != 1 || candidates[0].Asset.ID != assetIDs[1] || candidates[0].ProviderID != providerID ||
			candidates[0].LatestClose != "131.00" || candidates[0].ComparisonCandleOpenTime.Sub(candidates[0].LatestCandleOpenTime) != -time.Duration(windowDays)*24*time.Hour {
			t.Fatalf("%d-day mover candidates = %+v, want only the contiguous matching-provider series", windowDays, candidates)
		}
	}
}
