package marketrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/ingest"
)

func TestMarketCatalogPersistsDistinctAssetsAndMappingReview(t *testing.T) {
	connectionURL := os.Getenv("CHIRYPTO_TEST_MARKET_DATABASE_URL")
	if connectionURL == "" {
		t.Skip("set CHIRYPTO_TEST_MARKET_DATABASE_URL to a disposable migrated market_db to run PostgreSQL integration tests")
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
	var schemaReady bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('assets') IS NOT NULL AND to_regclass('provider_asset_mappings') IS NOT NULL`).Scan(&schemaReady); err != nil {
		t.Fatalf("check market schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("market schema is missing; apply market_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create market repository: %v", err)
	}
	firstID := uuid.New()
	secondID := uuid.New()
	providerAssetID := fmt.Sprintf("market-test-%s", uuid.NewString())
	discoveryPrefix := fmt.Sprintf("market-discovery-%s-", uuid.NewString())
	discoveryProviderAssetIDs := make([]string, 1001)
	for index := range discoveryProviderAssetIDs {
		discoveryProviderAssetIDs[index] = fmt.Sprintf("%s%04d", discoveryPrefix, index)
	}
	cleanupProviderAssetIDs := append([]string{providerAssetID}, discoveryProviderAssetIDs...)
	firstSeenAt := time.Now().UTC().Truncate(time.Microsecond)
	reviewedAt := firstSeenAt.Add(time.Second)
	firstAsset := market.Asset{ID: firstID, Symbol: "TST", Name: "First Test Asset", AssetType: market.AssetTypeCrypto}
	secondAsset := market.Asset{ID: secondID, Symbol: "TST", Name: "Second Test Asset", AssetType: market.AssetTypeCrypto}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM provider_asset_mappings WHERE provider_id = 'integration.test' AND provider_asset_id = ANY($1::text[])`, cleanupProviderAssetIDs); err != nil {
			t.Errorf("delete integration provider mapping: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM assets WHERE id = ANY($1::uuid[])`, []uuid.UUID{firstID, secondID}); err != nil {
			t.Errorf("delete integration market assets: %v", err)
		}
	})
	if err := repository.CreateAsset(ctx, firstAsset, firstSeenAt); err != nil {
		t.Fatalf("create first canonical asset: %v", err)
	}
	if err := repository.CreateAsset(ctx, secondAsset, firstSeenAt); err != nil {
		t.Fatalf("create same-symbol canonical asset: %v", err)
	}
	assets, err := repository.FindAssetsBySymbol(ctx, "TST")
	if err != nil || len(assets) != 2 || assets[0].ID == assets[1].ID {
		t.Fatalf("same-symbol canonical assets = %+v, error = %v", assets, err)
	}
	pending := market.ProviderAssetMapping{
		ProviderID: "integration.test", ProviderAssetID: providerAssetID,
		Status: market.MappingPendingReview, SourceSymbol: "tst", SourceName: "Raw Provider Test Symbol",
	}
	if err := repository.CreateProviderMapping(ctx, pending, firstSeenAt); err != nil {
		t.Fatalf("create unresolved mapping: %v", err)
	}
	if err := repository.ReviewProviderMapping(ctx, pending.ProviderID, providerAssetID, market.MappingApproved, &firstID, reviewedAt); err != nil {
		t.Fatalf("approve provider mapping: %v", err)
	}
	stored, err := repository.FindProviderMapping(ctx, pending.ProviderID, providerAssetID)
	if err != nil || stored.Status != market.MappingApproved || stored.AssetID == nil || *stored.AssetID != firstID || stored.SourceSymbol != "tst" {
		t.Fatalf("reviewed mapping = %+v, error = %v", stored, err)
	}

	discoveredAssets := make([]market.ProviderAsset, 0, len(discoveryProviderAssetIDs)+1)
	discoveredAssets = append(discoveredAssets, market.ProviderAsset{
		ProviderAssetID: providerAssetID, Symbol: "UPDATED", Name: "Changed Source Label",
	})
	for index, discoveredProviderAssetID := range discoveryProviderAssetIDs {
		discoveredAssets = append(discoveredAssets, market.ProviderAsset{
			ProviderAssetID: discoveredProviderAssetID,
			Symbol:          "DSC",
			Name:            fmt.Sprintf("Discovered Asset %04d", index),
		})
	}
	discoveredMappings, err := repository.DiscoverProviderAssets(ctx, pending.ProviderID, discoveredAssets, reviewedAt.Add(time.Second))
	if err != nil || len(discoveredMappings) != len(discoveredAssets) {
		t.Fatalf("bulk provider mapping discovery returned %d mappings, error %v; want %d", len(discoveredMappings), err, len(discoveredAssets))
	}
	byProviderAssetID := make(map[string]market.ProviderAssetMapping, len(discoveredMappings))
	for _, mapping := range discoveredMappings {
		byProviderAssetID[mapping.ProviderAssetID] = mapping
	}
	approvedAfterDiscovery := byProviderAssetID[providerAssetID]
	if approvedAfterDiscovery.Status != market.MappingApproved || approvedAfterDiscovery.AssetID == nil || *approvedAfterDiscovery.AssetID != firstID || approvedAfterDiscovery.SourceSymbol != "tst" {
		t.Fatalf("bulk discovery changed reviewed mapping: %+v", approvedAfterDiscovery)
	}
	firstPollSeenAt := reviewedAt.Add(time.Second)
	var storedFirstSeenAt, storedLastSeenAt time.Time
	readMappingSeenTimes := func() {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT first_seen_at, last_seen_at FROM provider_asset_mappings WHERE provider_id = $1 AND provider_asset_id = $2`, pending.ProviderID, providerAssetID).Scan(&storedFirstSeenAt, &storedLastSeenAt); err != nil {
			t.Fatalf("read provider mapping seen times: %v", err)
		}
	}
	readMappingSeenTimes()
	if !storedFirstSeenAt.Equal(firstSeenAt) || !storedLastSeenAt.Equal(firstPollSeenAt) {
		t.Fatalf("first/last seen after discovery = %s/%s, want %s/%s", storedFirstSeenAt, storedLastSeenAt, firstSeenAt, firstPollSeenAt)
	}
	newlyDiscovered := byProviderAssetID[discoveryProviderAssetIDs[0]]
	if newlyDiscovered.Status != market.MappingPendingReview || newlyDiscovered.AssetID != nil || newlyDiscovered.ReviewedAt != nil {
		t.Fatalf("newly discovered provider mapping was not pending review: %+v", newlyDiscovered)
	}
	secondPollSeenAt := reviewedAt.Add(2 * time.Second)
	repeatedMappings, err := repository.DiscoverProviderAssets(ctx, pending.ProviderID, discoveredAssets, secondPollSeenAt)
	if err != nil || len(repeatedMappings) != len(discoveredAssets) {
		t.Fatalf("repeated bulk discovery returned %d mappings, error %v; want %d", len(repeatedMappings), err, len(discoveredAssets))
	}
	readMappingSeenTimes()
	if !storedFirstSeenAt.Equal(firstSeenAt) || !storedLastSeenAt.Equal(secondPollSeenAt) {
		t.Fatalf("first/last seen after repeated discovery = %s/%s, want %s/%s", storedFirstSeenAt, storedLastSeenAt, firstSeenAt, secondPollSeenAt)
	}
	if _, err := repository.DiscoverProviderAssets(ctx, pending.ProviderID, discoveredAssets[:1], firstPollSeenAt); err != nil {
		t.Fatalf("discover provider asset with an older poll timestamp: %v", err)
	}
	readMappingSeenTimes()
	if !storedLastSeenAt.Equal(secondPollSeenAt) {
		t.Fatalf("older poll regressed last_seen_at to %s, want it to remain %s", storedLastSeenAt, secondPollSeenAt)
	}
	if _, err := repository.FindAsset(ctx, uuid.New()); !errors.Is(err, market.ErrAssetNotFound) {
		t.Fatalf("missing asset error = %v, want ErrAssetNotFound", err)
	}
	if err := repository.ReviewProviderMapping(ctx, pending.ProviderID, "missing-provider-asset", market.MappingRejected, nil, reviewedAt); !errors.Is(err, market.ErrProviderMappingNotFound) {
		t.Fatalf("missing mapping review error = %v, want ErrProviderMappingNotFound", err)
	}
}

func TestMarketQuotePersistenceOrdersSnapshotsAndWritesOutboxAtomically(t *testing.T) {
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
	if err := pool.QueryRow(ctx, `SELECT to_regclass('assets') IS NOT NULL AND to_regclass('latest_quotes') IS NOT NULL AND to_regclass('market_outbox_events') IS NOT NULL`).Scan(&schemaReady); err != nil {
		t.Fatalf("check market quote schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("market quote schema is missing; apply market_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create market repository: %v", err)
	}
	ingestor, err := ingest.NewQuoteIngestor(repository)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	assetID := uuid.New()
	baseTime := time.Now().UTC().Truncate(time.Microsecond)
	asset := market.Asset{ID: assetID, Symbol: "TST", Name: "Quote Persistence Test", AssetType: market.AssetTypeCrypto}
	if err := repository.CreateAsset(ctx, asset, baseTime); err != nil {
		t.Fatalf("create market asset: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM market_outbox_events WHERE event_body -> 'payload' ->> 'asset_id' = $1`, assetID.String()); err != nil {
			t.Errorf("delete market quote outbox events: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM latest_quotes WHERE asset_id = $1`, assetID); err != nil {
			t.Errorf("delete latest market quote: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM assets WHERE id = $1`, assetID); err != nil {
			t.Errorf("delete market test asset: %v", err)
		}
	})

	quote := market.Quote{
		AssetID: assetID, QuoteCurrency: "USD", Price: "12.3400", ProviderID: "integration.test",
		EventTime: baseTime, ReceivedAt: baseTime.Add(time.Second), ProcessedAt: baseTime.Add(2 * time.Second), Freshness: market.FreshnessFresh,
	}
	accepted, err := ingestor.PersistNormalizedQuote(ctx, quote, "integration-poll")
	if err != nil || !accepted {
		t.Fatalf("persist first quote: accepted = %v, error = %v", accepted, err)
	}
	var firstEventID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM market_outbox_events WHERE event_body -> 'payload' ->> 'asset_id' = $1`, assetID.String()).Scan(&firstEventID); err != nil {
		t.Fatalf("find first outbox event: %v", err)
	}
	readLatest := func() (string, time.Time) {
		t.Helper()
		var price string
		var eventTime time.Time
		if err := pool.QueryRow(ctx, `SELECT price::text, event_time FROM latest_quotes WHERE asset_id = $1 AND quote_currency = 'USD' AND provider_id = 'integration.test'`, assetID).Scan(&price, &eventTime); err != nil {
			t.Fatalf("read latest quote: %v", err)
		}
		return price, eventTime.UTC()
	}
	countEvents := func() int {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM market_outbox_events WHERE event_body -> 'payload' ->> 'asset_id' = $1`, assetID.String()).Scan(&count); err != nil {
			t.Fatalf("count quote outbox events: %v", err)
		}
		return count
	}

	equalTime := quote
	equalTime.Price = "99.00"
	equalTime.ProcessedAt = baseTime.Add(3 * time.Second)
	if accepted, err := ingestor.PersistNormalizedQuote(ctx, equalTime, "integration-poll"); err != nil || accepted {
		t.Fatalf("persist equal-time duplicate: accepted = %v, error = %v", accepted, err)
	}
	older := quote
	older.EventTime = baseTime.Add(-time.Second)
	older.Price = "88.00"
	if accepted, err := ingestor.PersistNormalizedQuote(ctx, older, "integration-poll"); err != nil || accepted {
		t.Fatalf("persist older quote: accepted = %v, error = %v", accepted, err)
	}
	if price, eventTime := readLatest(); price != "12.3400" || !eventTime.Equal(baseTime) || countEvents() != 1 {
		t.Fatalf("equal/older quote changed latest snapshot: price = %s, event time = %s, events = %d", price, eventTime, countEvents())
	}

	newer := quote
	newer.EventTime = baseTime.Add(3 * time.Second)
	newer.ReceivedAt = baseTime.Add(4 * time.Second)
	newer.ProcessedAt = baseTime.Add(5 * time.Second)
	newer.Price = "13.0001"
	if accepted, err := ingestor.PersistNormalizedQuote(ctx, newer, "integration-poll"); err != nil || !accepted {
		t.Fatalf("persist newer quote: accepted = %v, error = %v", accepted, err)
	}
	if price, eventTime := readLatest(); price != "13.0001" || !eventTime.Equal(newer.EventTime) || countEvents() != 2 {
		t.Fatalf("newer quote not persisted with outbox event: price = %s, event time = %s, events = %d", price, eventTime, countEvents())
	}

	failedNewer := newer
	failedNewer.EventTime = baseTime.Add(6 * time.Second)
	failedNewer.ReceivedAt = baseTime.Add(7 * time.Second)
	failedNewer.ProcessedAt = baseTime.Add(8 * time.Second)
	failedNewer.Price = "14.00"
	duplicateEvent, err := ingest.NewQuoteUpdatedEvent(firstEventID, failedNewer, "integration-poll")
	if err != nil {
		t.Fatalf("build duplicate outbox event: %v", err)
	}
	if accepted, err := repository.PersistLatestQuote(ctx, failedNewer, duplicateEvent); err == nil || accepted {
		t.Fatalf("persist with duplicate outbox identity: accepted = %v, error = %v", accepted, err)
	}
	if price, eventTime := readLatest(); price != string(newer.Price) || !eventTime.Equal(newer.EventTime) || countEvents() != 2 {
		t.Fatalf("failed outbox insert was not rolled back: price = %s, event time = %s, events = %d", price, eventTime, countEvents())
	}
}

func TestMarketOutboxLeaseRetryAndAcknowledgement(t *testing.T) {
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
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name = 'market_outbox_events' AND column_name = 'lease_token')`).Scan(&schemaReady); err != nil {
		t.Fatalf("check market outbox lease schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("market outbox lease schema is missing; apply all market_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create market repository: %v", err)
	}
	assetID := uuid.New()
	baseTime := time.Now().UTC().Truncate(time.Microsecond)
	if err := repository.CreateAsset(ctx, market.Asset{
		ID: assetID, Symbol: "LSE", Name: "Outbox Lease Test", AssetType: market.AssetTypeCrypto,
	}, baseTime); err != nil {
		t.Fatalf("create market asset: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM market_outbox_events WHERE event_body -> 'payload' ->> 'asset_id' = $1`, assetID.String()); err != nil {
			t.Errorf("delete market quote outbox events: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM latest_quotes WHERE asset_id = $1`, assetID); err != nil {
			t.Errorf("delete latest market quote: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM assets WHERE id = $1`, assetID); err != nil {
			t.Errorf("delete market test asset: %v", err)
		}
	})
	quote := market.Quote{
		AssetID: assetID, QuoteCurrency: "USD", Price: "23.4500", ProviderID: "integration.lease",
		EventTime: baseTime, ReceivedAt: baseTime.Add(time.Second), ProcessedAt: baseTime.Add(2 * time.Second), Freshness: market.FreshnessFresh,
	}
	event, err := ingest.NewQuoteUpdatedEvent(uuid.New(), quote, "lease-integration")
	if err != nil {
		t.Fatalf("create quote event: %v", err)
	}
	if accepted, err := repository.PersistLatestQuote(ctx, quote, event); err != nil || !accepted {
		t.Fatalf("persist quote event: accepted = %v, error = %v", accepted, err)
	}

	claimTime := baseTime.Add(3 * time.Second)
	firstClaimID := uuid.New()
	firstClaim, err := repository.ClaimPendingQuoteEvents(ctx, firstClaimID, claimTime, claimTime.Add(time.Minute), 1)
	if err != nil || len(firstClaim) != 1 || firstClaim[0].Attempts != 1 || firstClaim[0].Event.ID != event.ID {
		t.Fatalf("first outbox claim: events = %+v, error = %v", firstClaim, err)
	}
	secondClaim, err := repository.ClaimPendingQuoteEvents(ctx, uuid.New(), claimTime.Add(time.Second), claimTime.Add(time.Minute), 1)
	if err != nil || len(secondClaim) != 0 {
		t.Fatalf("active outbox lease was claimed twice: events = %+v, error = %v", secondClaim, err)
	}

	retryAt := claimTime.Add(30 * time.Second)
	if err := repository.ScheduleQuoteEventRetry(ctx, event.ID, firstClaimID, retryAt); err != nil {
		t.Fatalf("schedule outbox retry: %v", err)
	}
	tooEarly, err := repository.ClaimPendingQuoteEvents(ctx, uuid.New(), retryAt.Add(-time.Second), retryAt.Add(time.Minute), 1)
	if err != nil || len(tooEarly) != 0 {
		t.Fatalf("outbox event was claimed before retry time: events = %+v, error = %v", tooEarly, err)
	}

	secondClaimID := uuid.New()
	reclaimed, err := repository.ClaimPendingQuoteEvents(ctx, secondClaimID, retryAt, retryAt.Add(time.Minute), 1)
	if err != nil || len(reclaimed) != 1 || reclaimed[0].Attempts != 2 {
		t.Fatalf("retry outbox claim: events = %+v, error = %v", reclaimed, err)
	}
	if err := repository.MarkQuoteEventPublished(ctx, event.ID, firstClaimID, retryAt); err == nil {
		t.Fatal("stale outbox claim unexpectedly acknowledged the event")
	}
	if err := repository.MarkQuoteEventPublished(ctx, event.ID, secondClaimID, retryAt); err != nil {
		t.Fatalf("acknowledge reclaimed outbox event: %v", err)
	}
	claimedAfterPublish, err := repository.ClaimPendingQuoteEvents(ctx, uuid.New(), retryAt.Add(time.Second), retryAt.Add(time.Minute), 1)
	if err != nil || len(claimedAfterPublish) != 0 {
		t.Fatalf("published outbox event was claimed again: events = %+v, error = %v", claimedAfterPublish, err)
	}
}
