package marketread

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

func TestListAssetsAppliesDefaultPageAndRejectsOutOfBounds(t *testing.T) {
	repository := &repositoryStub{}
	service := newTestService(t, repository, time.Now())
	if _, err := service.ListAssets(context.Background(), "btc", 0, 0); err != nil {
		t.Fatalf("list with default page size: %v", err)
	}
	if repository.pageSize != DefaultPageSize || repository.offset != 0 || repository.search != "btc" {
		t.Fatalf("repository page request = %q/%d/%d", repository.search, repository.pageSize, repository.offset)
	}
	for _, test := range []struct {
		name     string
		search   string
		pageSize int
		offset   int
	}{
		{name: "oversized page", pageSize: MaximumPageSize + 1},
		{name: "negative page", pageSize: -1},
		{name: "negative offset", pageSize: 1, offset: -1},
		{name: "oversized offset", pageSize: 1, offset: MaximumPageOffset + 1},
		{name: "oversized search", search: strings.Repeat("a", MaximumSearchSize+1), pageSize: 1},
		{name: "padded search", search: " btc ", pageSize: 1},
		{name: "null search", search: "btc\x00", pageSize: 1},
		{name: "control search", search: "btc\n", pageSize: 1},
		{name: "invalid utf8", search: string([]byte{0xff}), pageSize: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := service.ListAssets(context.Background(), test.search, test.pageSize, test.offset); !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("error = %v, want invalid request", err)
			}
		})
	}
}

func TestGetOverviewUsesUTCAndRejectsUnsupportedCurrency(t *testing.T) {
	now := time.Date(2026, time.December, 17, 15, 30, 0, 0, time.FixedZone("test", 2*60*60))
	repository := &repositoryStub{}
	service := newTestService(t, repository, now)
	if _, err := service.GetOverview(context.Background(), market.QuoteCurrencyUSD); err != nil {
		t.Fatalf("get overview: %v", err)
	}
	if !repository.overviewAt.Equal(now.UTC()) || repository.overviewAt.Location() != time.UTC {
		t.Fatalf("overview as-of = %s (%s), want UTC %s", repository.overviewAt, repository.overviewAt.Location(), now.UTC())
	}
	if repository.policy.FreshFor != 2*time.Minute || repository.policy.DelayedFor != 10*time.Minute {
		t.Fatalf("freshness policy = %+v, want 2m/10m", repository.policy)
	}
	if _, err := service.GetOverview(context.Background(), "EUR"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("unsupported currency error = %v, want invalid request", err)
	}
}

func TestGetQuoteRecomputesFreshnessAndRejectsFarFutureEvents(t *testing.T) {
	now := time.Date(2026, time.December, 17, 15, 30, 0, 0, time.UTC)
	for _, test := range []struct {
		name      string
		eventTime time.Time
		freshness market.Freshness
	}{
		{name: "fresh", eventTime: now.Add(-time.Minute), freshness: market.FreshnessFresh},
		{name: "fresh threshold", eventTime: now.Add(-2 * time.Minute), freshness: market.FreshnessFresh},
		{name: "delayed", eventTime: now.Add(-5 * time.Minute), freshness: market.FreshnessDelayed},
		{name: "delayed threshold", eventTime: now.Add(-10 * time.Minute), freshness: market.FreshnessDelayed},
		{name: "stale", eventTime: now.Add(-11 * time.Minute), freshness: market.FreshnessStale},
		{name: "stale after threshold", eventTime: now.Add(-10*time.Minute - time.Nanosecond), freshness: market.FreshnessStale},
		{name: "allowed future skew", eventTime: now.Add(20 * time.Second), freshness: market.FreshnessFresh},
	} {
		t.Run(test.name, func(t *testing.T) {
			quote := validQuote(test.eventTime)
			repository := &repositoryStub{quote: quote}
			observer := &queryObserverStub{}
			service, err := New(repository, func() time.Time { return now }, nil, observer)
			if err != nil {
				t.Fatalf("create market read service: %v", err)
			}
			got, err := service.GetQuote(context.Background(), quote.AssetID, market.QuoteCurrencyUSD)
			if err != nil {
				t.Fatalf("get quote: %v", err)
			}
			quoteResult := got.Value
			if quoteResult.Freshness != test.freshness || quoteResult.Price != quote.Price || quoteResult.ProviderID != quote.ProviderID ||
				!quoteResult.ReceivedAt.Equal(quote.ReceivedAt) || !quoteResult.ProcessedAt.Equal(quote.ProcessedAt) {
				t.Fatalf("quote = %+v, expected freshness %s and preserved source metadata", quoteResult, test.freshness)
			}
			wantAge := now.Sub(test.eventTime)
			if wantAge < 0 {
				wantAge = 0
			}
			if len(observer.freshness) != 1 || observer.freshness[0] != (freshnessObservation{
				Provider: quote.ProviderID, Freshness: test.freshness, Age: wantAge,
			}) {
				t.Fatalf("freshness observation = %+v, want provider=%s freshness=%s age=%s", observer.freshness, quote.ProviderID, test.freshness, wantAge)
			}
		})
	}

	quote := validQuote(now.Add(time.Minute))
	service := newTestService(t, &repositoryStub{quote: quote}, now)
	if _, err := service.GetQuote(context.Background(), quote.AssetID, market.QuoteCurrencyUSD); !errors.Is(err, ErrInvalidStoredData) {
		t.Fatalf("far-future quote error = %v, want invalid stored data", err)
	}
}

func TestGetCandlesPreservesGapsAndProviderAttribution(t *testing.T) {
	assetID := uuid.MustParse("e7ae6a94-1b9f-45a3-b2a2-4513aa092c56")
	startTime := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	endTime := startTime.Add(3 * 24 * time.Hour)
	first := validCandle(assetID, startTime)
	third := validCandle(assetID, startTime.Add(2*24*time.Hour))
	repository := &repositoryStub{candles: CandlePage{Candles: []market.Candle{first, third}, TotalCount: 2}}
	service := newTestService(t, repository, endTime)
	page, err := service.GetCandles(context.Background(), assetID, "USD", "1d", startTime, endTime, 0, 0)
	if err != nil {
		t.Fatalf("get candle history: %v", err)
	}
	if len(page.Value.Candles) != 2 || page.Value.TotalCount != 2 || page.Value.Candles[1].OpenTime.Sub(page.Value.Candles[0].OpenTime) != 48*time.Hour {
		t.Fatalf("candle page = %+v, want two bars with a missing daily gap", page)
	}
	if page.Value.Candles[0].ProviderID != "coinlore.v2" || page.Value.Candles[0].ProviderAssetID != "provider-btc" ||
		page.Value.Candles[0].Open != "100.000000000000000001" || repository.candlePageSize != DefaultCandlePageSize ||
		repository.candleOffset != 0 {
		t.Fatalf("candle source/decimal/page metadata = %+v, size=%d offset=%d", page.Value.Candles[0], repository.candlePageSize, repository.candleOffset)
	}
}

func TestGetCandlesRejectsUnsupportedAndOversizedRanges(t *testing.T) {
	assetID := uuid.MustParse("e7ae6a94-1b9f-45a3-b2a2-4513aa092c56")
	startTime := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	endTime := startTime.Add(24 * time.Hour)
	service := newTestService(t, &repositoryStub{}, endTime)
	for _, test := range []struct {
		name          string
		quoteCurrency string
		interval      string
		startTime     time.Time
		endTime       time.Time
		pageSize      int
		offset        int
	}{
		{name: "unsupported currency", quoteCurrency: "EUR", interval: "1d", startTime: startTime, endTime: endTime},
		{name: "unsupported interval", quoteCurrency: "USD", interval: "1h", startTime: startTime, endTime: endTime},
		{name: "reversed range", quoteCurrency: "USD", interval: "1d", startTime: endTime, endTime: startTime},
		{name: "oversized range", quoteCurrency: "USD", interval: "1d", startTime: startTime, endTime: startTime.Add(MaximumCandleHistory + time.Second)},
		{name: "non-UTC range", quoteCurrency: "USD", interval: "1d", startTime: startTime.In(time.FixedZone("offset", 3600)), endTime: endTime.In(time.FixedZone("offset", 3600))},
		{name: "oversized page", quoteCurrency: "USD", interval: "1d", startTime: startTime, endTime: endTime, pageSize: MaximumPageSize + 1},
		{name: "oversized offset", quoteCurrency: "USD", interval: "1d", startTime: startTime, endTime: endTime, pageSize: 1, offset: MaximumPageOffset + 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := service.GetCandles(context.Background(), assetID, test.quoteCurrency, test.interval,
				test.startTime, test.endTime, test.pageSize, test.offset)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("GetCandles error = %v, want invalid request", err)
			}
		})
	}
	if _, err := service.GetCandles(context.Background(), assetID, "USD", "1d", startTime,
		startTime.Add(MaximumCandleHistory), 1, 0); err != nil {
		t.Fatalf("maximum allowed 365-day range rejected: %v", err)
	}
}

func TestGetMoversUsesExactChangeSixPlaceRoundingAndStableTies(t *testing.T) {
	asOf := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	candidates := []MoverCandidate{
		validMoverCandidate(uuid.MustParse("e7ae6a94-1b9f-45a3-b2a2-4513aa092c56"), "120.00", "100.00", 1, asOf, "provider-e"),
		validMoverCandidate(uuid.MustParse("a7ae6a94-1b9f-45a3-b2a2-4513aa092c57"), "120.00", "100.00", 1, asOf, "provider-a"),
		validMoverCandidate(uuid.MustParse("b7ae6a94-1b9f-45a3-b2a2-4513aa092c58"), "110.00", "100.00", 1, asOf, "provider-b"),
		validMoverCandidate(uuid.MustParse("c7ae6a94-1b9f-45a3-b2a2-4513aa092c59"), "100.00", "100.00", 1, asOf, "provider-c"),
		validMoverCandidate(uuid.MustParse("d7ae6a94-1b9f-45a3-b2a2-4513aa092c50"), "99.00", "100.00", 1, asOf, "provider-d"),
	}
	repository := &repositoryStub{moverCandidates: candidates}
	service := newTestService(t, repository, asOf)
	page, err := service.GetMovers(context.Background(), MoverGainers, MoverWindow1D, market.QuoteCurrencyUSD, 1, 0)
	if err != nil {
		t.Fatalf("get gainers: %v", err)
	}
	if page.Value.TotalCount != 3 || len(page.Value.Movers) != 1 || page.Value.Movers[0].Asset.ID != uuid.MustParse("a7ae6a94-1b9f-45a3-b2a2-4513aa092c57") ||
		page.Value.Movers[0].PercentChange != "20.000000" || page.Value.Movers[0].ProviderAssetID != "provider-a" {
		t.Fatalf("gainers page = %+v, want stable UUID tie ordering and six decimal places", page)
	}
	page, err = service.GetMovers(context.Background(), MoverGainers, MoverWindow1D, market.QuoteCurrencyUSD, 1, 1)
	if err != nil || page.Value.TotalCount != 3 || len(page.Value.Movers) != 1 || page.Value.Movers[0].Asset.ID != candidates[0].Asset.ID {
		t.Fatalf("gainers second page = %+v, error = %v", page, err)
	}
	page, err = service.GetMovers(context.Background(), MoverLosers, MoverWindow1D, market.QuoteCurrencyUSD, 20, 0)
	if err != nil || page.Value.TotalCount != 1 || len(page.Value.Movers) != 1 || page.Value.Movers[0].PercentChange != "-1.000000" {
		t.Fatalf("losers page = %+v, error = %v", page, err)
	}
	if repository.moverWindowDays != 1 || !repository.moverAsOf.Equal(asOf) {
		t.Fatalf("repository mover query = %dd at %s", repository.moverWindowDays, repository.moverAsOf)
	}
}

func TestMoverPercentageRoundsMidpointsAwayFromZero(t *testing.T) {
	for _, test := range []struct {
		value string
		want  market.Decimal
	}{
		{value: "0.0000005", want: "0.000001"},
		{value: "-0.0000005", want: "-0.000001"},
		{value: "0.00000049", want: "0.000000"},
		{value: "-0.00000049", want: "0.000000"},
	} {
		value, ok := new(big.Rat).SetString(test.value)
		if !ok {
			t.Fatalf("parse test rational %q", test.value)
		}
		got, err := roundPercentChange(value, MoverPercentagePlaces)
		if err != nil || got != test.want {
			t.Errorf("round %s = %s, error %v; want %s", test.value, got, err, test.want)
		}
	}
}

func TestGetMoversKeepsProviderSeriesSeparateAndOrdersProviderTies(t *testing.T) {
	asOf := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	assetID := uuid.MustParse("e7ae6a94-1b9f-45a3-b2a2-4513aa092c56")
	first := validMoverCandidate(assetID, "110.00", "100.00", 7, asOf, "provider-z")
	first.ProviderID = "provider.z"
	second := validMoverCandidate(assetID, "110.00", "100.00", 7, asOf, "provider-a")
	second.ProviderID = "provider.a"
	service := newTestService(t, &repositoryStub{moverCandidates: []MoverCandidate{first, second}}, asOf)
	page, err := service.GetMovers(context.Background(), MoverGainers, MoverWindow7D, market.QuoteCurrencyUSD, 10, 0)
	if err != nil {
		t.Fatalf("get provider-specific movers: %v", err)
	}
	if page.Value.TotalCount != 2 || len(page.Value.Movers) != 2 || page.Value.Movers[0].ProviderID != "provider.a" || page.Value.Movers[1].ProviderID != "provider.z" {
		t.Fatalf("provider-specific ranking = %+v, want two rows ordered by provider ID", page)
	}
}

func TestGetMoversRejectsInvalidDirectionWindowAndPage(t *testing.T) {
	asOf := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	service := newTestService(t, &repositoryStub{}, asOf)
	for _, test := range []struct {
		name      string
		direction MoverDirection
		window    MoverWindow
		currency  string
		pageSize  int
		offset    int
	}{
		{name: "direction", direction: "unknown", window: MoverWindow1D, currency: "USD"},
		{name: "window", direction: MoverGainers, window: "90d", currency: "USD"},
		{name: "currency", direction: MoverGainers, window: MoverWindow1D, currency: "EUR"},
		{name: "page size", direction: MoverGainers, window: MoverWindow1D, currency: "USD", pageSize: MaximumPageSize + 1},
		{name: "offset", direction: MoverLosers, window: MoverWindow7D, currency: "USD", pageSize: 1, offset: MaximumPageOffset + 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := service.GetMovers(context.Background(), test.direction, test.window, test.currency, test.pageSize, test.offset)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("GetMovers error = %v, want invalid request", err)
			}
		})
	}
}

func TestGetMoversMapsAllSupportedWindows(t *testing.T) {
	asOf := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	repository := &repositoryStub{}
	service := newTestService(t, repository, asOf)
	for _, test := range []struct {
		window MoverWindow
		days   int
	}{
		{window: MoverWindow1D, days: 1},
		{window: MoverWindow7D, days: 7},
		{window: MoverWindow30D, days: 30},
	} {
		if _, err := service.GetMovers(context.Background(), MoverGainers, test.window, market.QuoteCurrencyUSD, 20, 0); err != nil {
			t.Fatalf("GetMovers(%s): %v", test.window, err)
		}
		if repository.moverWindowDays != test.days || !repository.moverAsOf.Equal(asOf) {
			t.Fatalf("window %s mapped to %d days at %s", test.window, repository.moverWindowDays, repository.moverAsOf)
		}
	}
}

func TestReadCacheHitAndParameterIsolation(t *testing.T) {
	now := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	repository := &repositoryStub{}
	cache := &cacheStub{}
	observer := &queryObserverStub{}
	service, err := New(repository, func() time.Time { return now }, cache, observer)
	if err != nil {
		t.Fatalf("create market read service: %v", err)
	}
	first, err := service.ListAssets(context.Background(), "bitcoin", 10, 0)
	if err != nil || first.IsStaleCache {
		t.Fatalf("first list result = %+v, error = %v", first, err)
	}
	second, err := service.ListAssets(context.Background(), "bitcoin", 10, 0)
	if err != nil || second.IsStaleCache {
		t.Fatalf("cached list result = %+v, error = %v", second, err)
	}
	if _, err := service.ListAssets(context.Background(), "bitcoin", 10, 10); err != nil {
		t.Fatalf("list with different offset: %v", err)
	}
	if repository.assetListCalls != 2 || cache.setCalls != 2 || len(cache.items) != 2 {
		t.Fatalf("database calls=%d cache writes=%d cache keys=%d; want 2/2/2", repository.assetListCalls, cache.setCalls, len(cache.items))
	}
	for key := range cache.items {
		if strings.Contains(key, "bitcoin") || !strings.HasPrefix(key, "market:read:v1:asset_list:") {
			t.Fatalf("cache key exposes a search term or lacks version: %q", key)
		}
	}
	if versionedCacheKey(QueryCandles, "asset", "USD", "1d", "start-a", "end", "100", "0") ==
		versionedCacheKey(QueryCandles, "asset", "USD", "1d", "start-b", "end", "100", "0") {
		t.Fatal("candle cache keys did not separate the start-time parameter")
	}
	if len(observer.entries) != 3 || observer.entries[1].Cache != CacheHit || observer.entries[0].Outcome != QuerySuccess {
		t.Fatalf("query observations = %+v", observer.entries)
	}
}

func TestReadCacheFallsBackAndServesOnlyEligibleStaleData(t *testing.T) {
	now := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	assetID := uuid.MustParse("e7ae6a94-1b9f-45a3-b2a2-4513aa092c56")
	asset := market.Asset{ID: assetID, Symbol: "BTC", Name: "Bitcoin", AssetType: market.AssetTypeCrypto}
	key := versionedCacheKey(QueryAsset, assetID.String())
	staleBytes, err := json.Marshal(cacheEnvelope[market.Asset]{
		Value: asset, FreshUntil: now.Add(-time.Second), ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("encode stale cache fixture: %v", err)
	}
	cache := &cacheStub{items: map[string][]byte{key: staleBytes}}
	repository := &repositoryStub{assetErr: ErrDependencyUnavailable}
	service, err := New(repository, func() time.Time { return now }, cache, nil)
	if err != nil {
		t.Fatalf("create market read service: %v", err)
	}
	result, err := service.GetAsset(context.Background(), assetID)
	if err != nil || !result.IsStaleCache || result.Value.ID != assetID {
		t.Fatalf("stale cached asset = %+v, error = %v", result, err)
	}

	repository.assetErr = market.ErrAssetNotFound
	result, err = service.GetAsset(context.Background(), assetID)
	if !errors.Is(err, market.ErrAssetNotFound) || result.IsStaleCache {
		t.Fatalf("not-found result = %+v, error = %v; stale cache must not mask not-found", result, err)
	}

	repository.assetErr = ErrDependencyUnavailable
	cache.items = map[string][]byte{}
	result, err = service.GetAsset(context.Background(), assetID)
	if !errors.Is(err, ErrDependencyUnavailable) || result.IsStaleCache {
		t.Fatalf("unavailable result without cached value = %+v, error = %v", result, err)
	}
}

func TestReadCacheRedisFailureUsesDatabaseAndRecomputesQuoteFreshness(t *testing.T) {
	now := time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC)
	quote := validQuote(now.Add(-time.Minute))
	repository := &repositoryStub{quote: quote}
	cache := &cacheStub{getErr: errors.New("redis connection failed"), setErr: errors.New("redis write failed")}
	service, err := New(repository, func() time.Time { return now }, cache, nil)
	if err != nil {
		t.Fatalf("create market read service: %v", err)
	}
	result, err := service.GetQuote(context.Background(), quote.AssetID, market.QuoteCurrencyUSD)
	if err != nil || result.IsStaleCache || result.Value.Freshness != market.FreshnessFresh {
		t.Fatalf("quote result = %+v, error = %v", result, err)
	}
	if repository.quoteCalls != 1 {
		t.Fatalf("database quote reads = %d, want 1 after Redis failure", repository.quoteCalls)
	}
}

func newTestService(t *testing.T, repository *repositoryStub, now time.Time) *Service {
	t.Helper()
	service, err := New(repository, func() time.Time { return now }, nil, nil)
	if err != nil {
		t.Fatalf("create market read service: %v", err)
	}
	return service
}

func validQuote(eventTime time.Time) market.Quote {
	return market.Quote{
		AssetID: uuid.MustParse("e7ae6a94-1b9f-45a3-b2a2-4513aa092c56"), QuoteCurrency: market.QuoteCurrencyUSD,
		Price: "12.3400", ProviderID: "coinlore.v2", EventTime: eventTime,
		ReceivedAt: eventTime.Add(time.Second), ProcessedAt: eventTime.Add(2 * time.Second), Freshness: market.FreshnessStale,
	}
}

func validCandle(assetID uuid.UUID, openTime time.Time) market.Candle {
	return market.Candle{
		AssetID: assetID, QuoteCurrency: "USD", Interval: "1d", Open: "100.000000000000000001",
		High: "110.00", Low: "90.00", Close: "105.00", Volume: "123.456", OpenTime: openTime,
		CloseTime: openTime.Add(24 * time.Hour), ProviderID: "coinlore.v2", ProviderAssetID: "provider-btc",
		ReceivedAt: openTime.Add(24 * time.Hour), ProcessedAt: openTime.Add(24*time.Hour + time.Second), Freshness: market.FreshnessStale,
	}
}

func validMoverCandidate(assetID uuid.UUID, latestClose, comparisonClose string, windowDays int, asOf time.Time, providerAssetID string) MoverCandidate {
	latestOpen := asOf.Truncate(24 * time.Hour).Add(-24 * time.Hour)
	comparisonOpen := latestOpen.Add(-time.Duration(windowDays) * 24 * time.Hour)
	return MoverCandidate{
		Asset:         market.Asset{ID: assetID, Symbol: "TST", Name: "Test Asset", AssetType: market.AssetTypeCrypto},
		QuoteCurrency: market.QuoteCurrencyUSD, LatestClose: market.Decimal(latestClose), ComparisonClose: market.Decimal(comparisonClose),
		ProviderID: "coinlore.v2", ProviderAssetID: providerAssetID,
		LatestCandleOpenTime: latestOpen, LatestCandleCloseTime: latestOpen.Add(24 * time.Hour),
		ComparisonCandleOpenTime: comparisonOpen, ComparisonCandleCloseTime: comparisonOpen.Add(24 * time.Hour),
		ReceivedAt: latestOpen.Add(24*time.Hour + time.Second), ProcessedAt: latestOpen.Add(24*time.Hour + 2*time.Second),
		Freshness: market.FreshnessStale,
	}
}

type repositoryStub struct {
	overviewAt      time.Time
	policy          market.FreshnessPolicy
	search          string
	pageSize        int
	offset          int
	assetListCalls  int
	quote           market.Quote
	quoteCalls      int
	asset           market.Asset
	assetErr        error
	candles         CandlePage
	candlePageSize  int
	candleOffset    int
	moverCandidates []MoverCandidate
	moverWindowDays int
	moverAsOf       time.Time
}

func (r *repositoryStub) GetMarketOverview(_ context.Context, currency string, now time.Time, policy market.FreshnessPolicy) (Overview, error) {
	r.overviewAt, r.policy = now, policy
	return Overview{QuoteCurrency: currency}, nil
}

func (r *repositoryStub) ListCanonicalAssets(_ context.Context, search string, pageSize, offset int) (AssetPage, error) {
	r.search, r.pageSize, r.offset = search, pageSize, offset
	r.assetListCalls++
	return AssetPage{}, nil
}

func (r *repositoryStub) FindCanonicalAsset(_ context.Context, id uuid.UUID) (market.Asset, error) {
	if r.assetErr != nil {
		return market.Asset{}, r.assetErr
	}
	if r.asset.ID == uuid.Nil {
		return market.Asset{ID: id, Symbol: "BTC", Name: "Bitcoin", AssetType: market.AssetTypeCrypto}, nil
	}
	return r.asset, nil
}

func (r *repositoryStub) FindLatestCanonicalQuote(context.Context, uuid.UUID, string) (market.Quote, error) {
	r.quoteCalls++
	return r.quote, nil
}

func (r *repositoryStub) ListCanonicalCandles(_ context.Context, _ uuid.UUID, _, _ string, _, _ time.Time, pageSize, offset int) (CandlePage, error) {
	r.candlePageSize, r.candleOffset = pageSize, offset
	return r.candles, nil
}

func (r *repositoryStub) ListMoverCandidates(_ context.Context, windowDays int, asOf time.Time) ([]MoverCandidate, error) {
	r.moverWindowDays, r.moverAsOf = windowDays, asOf
	return r.moverCandidates, nil
}

type cacheStub struct {
	items    map[string][]byte
	getErr   error
	setErr   error
	setCalls int
}

func (c *cacheStub) Get(_ context.Context, key string) ([]byte, bool, error) {
	if c.getErr != nil {
		return nil, false, c.getErr
	}
	value, found := c.items[key]
	return append([]byte(nil), value...), found, nil
}

func (c *cacheStub) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	c.setCalls++
	if c.setErr != nil {
		return c.setErr
	}
	if c.items == nil {
		c.items = make(map[string][]byte)
	}
	c.items[key] = append([]byte(nil), value...)
	return nil
}

type queryObserverStub struct {
	entries   []queryObservation
	freshness []freshnessObservation
}

type queryObservation struct {
	Operation string
	Outcome   string
	Cache     string
}

func (o *queryObserverStub) ObserveMarketQuery(operation, outcome, cache string, _ time.Duration) {
	o.entries = append(o.entries, queryObservation{Operation: operation, Outcome: outcome, Cache: cache})
}

type freshnessObservation struct {
	Provider  market.ProviderID
	Freshness market.Freshness
	Age       time.Duration
}

func (o *queryObserverStub) ObserveQuoteFreshness(provider market.ProviderID, freshness market.Freshness, age time.Duration) {
	o.freshness = append(o.freshness, freshnessObservation{Provider: provider, Freshness: freshness, Age: age})
}
