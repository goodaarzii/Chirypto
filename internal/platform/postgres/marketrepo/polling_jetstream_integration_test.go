package marketrepo

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"

	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/coinlore"
	"github.com/goodaarzii/Chirypto/internal/market/ingest"
	"github.com/goodaarzii/Chirypto/internal/platform/messaging"
)

func TestMarketCollectionPersistsAndRelaysToJetStream(t *testing.T) {
	databaseURL := os.Getenv("CHIRYPTO_TEST_MARKET_DATABASE_URL")
	natsURL := os.Getenv("CHIRYPTO_TEST_NATS_URL")
	if databaseURL == "" || natsURL == "" {
		t.Skip("set CHIRYPTO_TEST_MARKET_DATABASE_URL and CHIRYPTO_TEST_NATS_URL for the full PostgreSQL/JetStream collection integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect to integration database: %v", err)
	}
	t.Cleanup(func() { pool.Close() })
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping integration database: %v", err)
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create market repository: %v", err)
	}

	providerID := market.ProviderID("integration." + strings.ReplaceAll(uuid.NewString(), "-", ""))
	providerAssetID := "poll-test-" + uuid.NewString()
	assetID := uuid.New()
	now := time.Now().UTC().Truncate(time.Microsecond)
	asset := market.Asset{ID: assetID, Symbol: "E2E", Name: "Market Poll Integration Asset", AssetType: market.AssetTypeCrypto}
	if err := repository.CreateAsset(ctx, asset, now); err != nil {
		t.Fatalf("create canonical asset: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		for _, query := range []struct {
			name string
			sql  string
			args []any
		}{
			{name: "outbox events", sql: `DELETE FROM market_outbox_events WHERE event_body -> 'payload' ->> 'asset_id' = $1`, args: []any{assetID.String()}},
			{name: "latest quote", sql: `DELETE FROM latest_quotes WHERE asset_id = $1`, args: []any{assetID}},
			{name: "candles", sql: `DELETE FROM market_candles WHERE provider_id = $1 AND provider_asset_id = $2`, args: []any{providerID, providerAssetID}},
			{name: "candle backfill state", sql: `DELETE FROM market_candle_backfill_state WHERE provider_id = $1 AND provider_asset_id = $2`, args: []any{providerID, providerAssetID}},
			{name: "provider mapping", sql: `DELETE FROM provider_asset_mappings WHERE provider_id = $1 AND provider_asset_id = $2`, args: []any{providerID, providerAssetID}},
			{name: "canonical asset", sql: `DELETE FROM assets WHERE id = $1`, args: []any{assetID}},
		} {
			if _, err := pool.Exec(cleanupCtx, query.sql, query.args...); err != nil {
				t.Errorf("delete integration %s: %v", query.name, err)
			}
		}
	})
	reviewedAt := now.Add(-time.Minute)
	mapping := market.ProviderAssetMapping{
		ProviderID: providerID, ProviderAssetID: providerAssetID, AssetID: &assetID,
		Status: market.MappingApproved, SourceSymbol: asset.Symbol, SourceName: asset.Name, ReviewedAt: &reviewedAt,
	}
	if err := repository.CreateProviderMapping(ctx, mapping, reviewedAt); err != nil {
		t.Fatalf("create approved provider mapping: %v", err)
	}
	provider := &pollingIntegrationProvider{
		id: providerID, providerAssetID: providerAssetID,
		eventTime: now.Format(time.RFC3339Nano),
	}
	ingestor, err := ingest.NewQuoteIngestor(repository)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := ingest.NewCollector(provider, repository, ingestor, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create quote collector: %v", err)
	}
	if err := collector.Poll(ctx); err != nil {
		t.Fatalf("poll deterministic integration provider: %v", err)
	}
	candleCollector, err := ingest.NewCandleCollector(provider, repository, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create candle collector: %v", err)
	}
	if err := candleCollector.Poll(ctx); err != nil {
		t.Fatalf("backfill integration provider candles: %v", err)
	}
	var persistedPrice string
	if err := pool.QueryRow(ctx, `SELECT price::text FROM latest_quotes WHERE asset_id = $1 AND quote_currency = 'USD' AND provider_id = $2`, assetID, providerID).Scan(&persistedPrice); err != nil {
		t.Fatalf("read persisted quote: %v", err)
	}
	if persistedPrice != "12.3400" {
		t.Fatalf("persisted quote price = %q, want 12.3400", persistedPrice)
	}
	var candleCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM market_candles WHERE provider_id = $1 AND provider_asset_id = $2`, providerID, providerAssetID).Scan(&candleCount); err != nil {
		t.Fatalf("count persisted candles: %v", err)
	}
	if candleCount != 1 {
		t.Fatalf("persisted candle count = %d, want 1", candleCount)
	}
	var eventID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM market_outbox_events WHERE event_body -> 'payload' ->> 'asset_id' = $1`, assetID.String()).Scan(&eventID); err != nil {
		t.Fatalf("read persisted quote outbox event: %v", err)
	}

	connection, err := nats.Connect(natsURL, nats.Name("chirypto-marketdata-integration"), nats.Timeout(3*time.Second))
	if err != nil {
		t.Fatalf("connect to integration JetStream: %v", err)
	}
	defer connection.Close()
	jetStream, err := connection.JetStream()
	if err != nil {
		t.Fatalf("initialize integration JetStream: %v", err)
	}
	subscription, err := connection.SubscribeSync("market.quote.updated.v1")
	if err != nil {
		t.Fatalf("subscribe to integration event: %v", err)
	}
	defer subscription.Unsubscribe()
	if err := connection.FlushWithContext(ctx); err != nil {
		t.Fatalf("flush integration event subscription: %v", err)
	}
	publisher, err := messaging.NewNATSClient(ctx, "chirypto-marketdata-integration", natsURL, messaging.DefaultSettings())
	if err != nil {
		t.Fatalf("create JetStream publisher: %v", err)
	}
	defer publisher.Close()
	pool.Close()
	claimRepository, err := New(pool)
	if err != nil {
		t.Fatalf("create repository over the disconnected database pool: %v", err)
	}
	disconnectedRelay, err := ingest.NewOutboxRelay(claimRepository, publisher, ingest.DefaultOutboxRelayConfig(), func(error) {})
	if err != nil {
		t.Fatalf("create relay for database outage test: %v", err)
	}
	if published, err := disconnectedRelay.RunOnce(ctx); err == nil || published != 0 {
		t.Fatalf("relay while the database pool is closed published %d events, error = %v; want a database error", published, err)
	}
	pool, err = pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("reconnect to integration database: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping reconnected integration database: %v", err)
	}
	repository, err = New(pool)
	if err != nil {
		t.Fatalf("recreate market repository after database recovery: %v", err)
	}
	relayConfig := ingest.DefaultOutboxRelayConfig()
	relayConfig.RetryBase = 50 * time.Millisecond
	relayConfig.RetryMax = 100 * time.Millisecond
	relay, err := ingest.NewOutboxRelay(repository, publisher, relayConfig, func(error) {})
	if err != nil {
		t.Fatalf("create outbox relay: %v", err)
	}
	if published, err := relay.RunOnce(ctx); err == nil || published != 0 {
		t.Fatalf("relay without a configured JetStream stream published %d events, error = %v; want a broker error", published, err)
	}
	var stillPending bool
	if err := pool.QueryRow(ctx, `SELECT published_at IS NULL FROM market_outbox_events WHERE id = $1`, eventID).Scan(&stillPending); err != nil {
		t.Fatalf("check event state after broker failure: %v", err)
	}
	if !stillPending {
		t.Fatal("event was marked published without a JetStream acknowledgement")
	}

	streamName := "MARKET_POLL_TEST_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := jetStream.AddStream(&nats.StreamConfig{
		Name: streamName, Subjects: []string{"market.quote.updated.v1"},
		Storage: nats.MemoryStorage, Retention: nats.LimitsPolicy, MaxAge: time.Minute,
	}); err != nil {
		t.Fatalf("create temporary integration stream: %v", err)
	}
	defer func() {
		if err := jetStream.DeleteStream(streamName); err != nil {
			t.Errorf("delete temporary integration stream: %v", err)
		}
	}()
	if err := connection.FlushWithContext(ctx); err != nil {
		t.Fatalf("flush newly provisioned integration stream: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	published, err := relay.RunOnce(ctx)
	if err != nil || published != 1 {
		t.Fatalf("relay pass after database and broker recovery published %d events, error = %v; want one acknowledged event", published, err)
	}
	message, err := subscription.NextMsgWithContext(ctx)
	if err != nil {
		t.Fatalf("receive relayed JetStream event: %v", err)
	}
	var envelope struct {
		EventID   string `json:"event_id"`
		EventType string `json:"event_type"`
	}
	if err := json.Unmarshal(message.Data, &envelope); err != nil {
		t.Fatalf("decode relayed event envelope: %v", err)
	}
	if envelope.EventID != eventID.String() || envelope.EventType != "market.quote.updated.v1" {
		t.Fatalf("relayed event identity/type = %s/%s, want %s/market.quote.updated.v1", envelope.EventID, envelope.EventType, eventID)
	}
	var publishedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT published_at FROM market_outbox_events WHERE id = $1`, eventID).Scan(&publishedAt); err != nil {
		t.Fatalf("read outbox acknowledgement: %v", err)
	}
	if publishedAt.IsZero() {
		t.Fatal("JetStream-acknowledged event has no published_at timestamp")
	}
}

type pollingIntegrationProvider struct {
	id              market.ProviderID
	providerAssetID string
	eventTime       string
}

func (p *pollingIntegrationProvider) Metadata() market.ProviderMetadata {
	return market.ProviderMetadata{ID: p.id, Name: "Integration Provider", Attribution: "Integration test"}
}

func (p *pollingIntegrationProvider) Capabilities() market.ProviderCapabilities {
	return market.ProviderCapabilities{Assets: true, Quotes: true, Candles: true}
}

func (p *pollingIntegrationProvider) FetchAssets(ctx context.Context) ([]market.ProviderAsset, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []market.ProviderAsset{{ProviderAssetID: p.providerAssetID, Symbol: "E2E", Name: "Market Poll Integration Asset"}}, nil
}

func (p *pollingIntegrationProvider) FetchQuotes(ctx context.Context, providerAssetIDs []string, currency string) ([]market.ProviderQuote, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(providerAssetIDs) != 1 || providerAssetIDs[0] != p.providerAssetID || currency != "USD" {
		return nil, fmt.Errorf("unexpected quote request: IDs=%v currency=%q", providerAssetIDs, currency)
	}
	return []market.ProviderQuote{{ProviderAssetID: p.providerAssetID, QuoteCurrency: currency, Price: "12.3400", EventTime: p.eventTime}}, nil
}

func (p *pollingIntegrationProvider) FetchCandles(ctx context.Context, providerAssetIDs []string, currency, interval string, start, end time.Time) ([]market.ProviderCandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(providerAssetIDs) != 1 || providerAssetIDs[0] != p.providerAssetID || currency != "USD" || interval != "1d" || !start.Before(end) {
		return nil, fmt.Errorf("unexpected candle request: IDs=%v currency=%q interval=%q window=%s..%s", providerAssetIDs, currency, interval, start, end)
	}
	openTime := start.UTC()
	closeTime := openTime.Add(24 * time.Hour)
	return []market.ProviderCandle{{
		ProviderAssetID: p.providerAssetID, QuoteCurrency: currency, Interval: interval,
		Open: "12.00", High: "13.00", Low: "11.00", Close: "12.34", Volume: "100.5",
		OpenTime: openTime.Format(time.RFC3339Nano), CloseTime: closeTime.Format(time.RFC3339Nano),
	}}, nil
}

func TestCoinLoreLiveCatalogDiscovery(t *testing.T) {
	if os.Getenv("CHIRYPTO_TEST_MARKET_LIVE_PROVIDER") != "1" {
		t.Skip("set CHIRYPTO_TEST_MARKET_LIVE_PROVIDER=1 to run the CoinLore catalog integration test")
	}
	databaseURL := os.Getenv("CHIRYPTO_TEST_MARKET_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set CHIRYPTO_TEST_MARKET_DATABASE_URL to a disposable Market Data test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect to integration database: %v", err)
	}
	t.Cleanup(func() { pool.Close() })
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping integration database: %v", err)
	}
	var databaseName string
	if err := pool.QueryRow(ctx, `SELECT current_database()`).Scan(&databaseName); err != nil {
		t.Fatalf("read integration database name: %v", err)
	}
	if !strings.Contains(strings.ToLower(databaseName), "test") {
		t.Fatalf("live provider ingestion requires a disposable test database, got %q", databaseName)
	}
	var existingMappings int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM provider_asset_mappings WHERE provider_id = $1`, string(coinlore.ProviderID)).Scan(&existingMappings); err != nil {
		t.Fatalf("check existing CoinLore mappings: %v", err)
	}
	if existingMappings != 0 {
		t.Fatalf("live provider ingestion requires no pre-existing CoinLore mappings, found %d", existingMappings)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM provider_asset_mappings WHERE provider_id = $1`, string(coinlore.ProviderID)); err != nil {
			t.Errorf("delete live CoinLore test mappings: %v", err)
		}
	})
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create market repository: %v", err)
	}
	qualityCounters := market.NewQualityCounters()
	provider := coinlore.NewWithQualityObserver(qualityCounters)
	ingestor, err := ingest.NewQuoteIngestor(repository)
	if err != nil {
		t.Fatalf("create quote ingestor: %v", err)
	}
	collector, err := ingest.NewCollector(provider, repository, ingestor, qualityCounters, time.Now)
	if err != nil {
		t.Fatalf("create live CoinLore collector: %v", err)
	}
	if err := collector.Poll(ctx); err != nil {
		t.Fatalf("poll live CoinLore catalog: %v", err)
	}
	var discoveredMappings, reviewedMappings int64
	if err := pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE review_status <> 'pending_review' OR canonical_asset_id IS NOT NULL OR reviewed_at IS NOT NULL)
		FROM provider_asset_mappings WHERE provider_id = $1
	`, string(coinlore.ProviderID)).Scan(&discoveredMappings, &reviewedMappings); err != nil {
		t.Fatalf("read persisted CoinLore mappings: %v", err)
	}
	if discoveredMappings == 0 || discoveredMappings > market.MaxProviderAssetsPerPoll {
		t.Fatalf("discovered CoinLore mappings = %d, want a positive count no greater than %d", discoveredMappings, market.MaxProviderAssetsPerPoll)
	}
	if reviewedMappings != 0 {
		t.Fatalf("live discovery changed %d provider mappings from pending review", reviewedMappings)
	}
	var quoteCount int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM latest_quotes WHERE provider_id = $1`, string(coinlore.ProviderID)).Scan(&quoteCount); err != nil {
		t.Fatalf("check quote writes without approved mappings: %v", err)
	}
	if quoteCount != 0 {
		t.Fatalf("live catalog poll persisted %d quotes without approved mappings", quoteCount)
	}
	t.Logf("discovered %d CoinLore identities as pending review; no quote requests were made", discoveredMappings)
}
