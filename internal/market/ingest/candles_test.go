package ingest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

func TestCandleCollectorBackfillsDailyCandlesAndAdvancesCoverage(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	mapping := approvedMapping("coinlore.v2", "90", uuid.New(), now)
	store := &candleStoreStub{candidates: []CandleBackfillCandidate{{Mapping: mapping}}}
	provider := &candleProviderStub{fetch: func(ids []string, currency, interval string, start, end time.Time) ([]market.ProviderCandle, error) {
		wantEnd := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
		wantStart := wantEnd.AddDate(0, 0, -maxDailyCandleHistoryDays)
		if len(ids) != 1 || ids[0] != "90" || currency != "USD" || interval != "1d" || !start.Equal(wantStart) || !end.Equal(wantEnd) {
			t.Fatalf("candle request = (%v, %s, %s, %s, %s), want ID 90 and initial UTC lookback", ids, currency, interval, start, end)
		}
		return []market.ProviderCandle{dailyProviderCandle("90", wantEnd.Add(-24*time.Hour))}, nil
	}}
	collector, err := NewCandleCollector(provider, store, market.NewQualityCounters(), func() time.Time { return now })
	if err != nil {
		t.Fatalf("create candle collector: %v", err)
	}
	if err := collector.Poll(context.Background()); err != nil {
		t.Fatalf("poll daily candles: %v", err)
	}
	if len(provider.requests) != 1 || len(store.persisted) != 1 || len(store.failures) != 0 {
		t.Fatalf("requests/persisted/failures = %d/%d/%d", len(provider.requests), len(store.persisted), len(store.failures))
	}
	if candle := store.persisted[0].candles[0]; candle.AssetID != *mapping.AssetID || candle.ProviderID != mapping.ProviderID ||
		candle.ProviderAssetID != "90" || candle.Open != "10.00" || candle.Volume != "123.456" || candle.Freshness != market.FreshnessStale {
		t.Fatalf("persisted candle did not preserve normalized values and provider identity: %+v", candle)
	}
	if !store.persisted[0].coveredThrough.Equal(time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)) ||
		!store.persisted[0].nextAttemptAt.Equal(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("backfill cursor/next attempt = %s/%s", store.persisted[0].coveredThrough, store.persisted[0].nextAttemptAt)
	}
}

func TestCandleCollectorStartsFromCoverageCursor(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	mapping := approvedMapping("coinlore.v2", "90", uuid.New(), now)
	coveredThrough := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	store := &candleStoreStub{candidates: []CandleBackfillCandidate{{Mapping: mapping, CoveredThrough: &coveredThrough}}}
	provider := &candleProviderStub{fetch: func(_ []string, _ string, _ string, start, end time.Time) ([]market.ProviderCandle, error) {
		if !start.Equal(coveredThrough) || !end.Equal(time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("incremental candle range = [%s,%s), want [%s,2026-12-16T00:00:00Z)", start, end, coveredThrough)
		}
		return nil, nil
	}}
	collector, err := NewCandleCollector(provider, store, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create candle collector: %v", err)
	}
	if err := collector.Poll(context.Background()); err != nil {
		t.Fatalf("poll incremental candles: %v", err)
	}
	if len(store.persisted) != 1 || len(store.persisted[0].candles) != 0 || !store.persisted[0].coveredThrough.Equal(time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("empty provider window was not recorded as covered: %+v", store.persisted)
	}
}

func TestCandleCollectorRequestsEarliestMissingDayBeforeAdvancingCursor(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	mapping := approvedMapping("coinlore.v2", "90", uuid.New(), now)
	coveredThrough := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	earliestGap := coveredThrough.AddDate(0, 0, -4)
	store := &candleStoreStub{candidates: []CandleBackfillCandidate{{Mapping: mapping, CoveredThrough: &coveredThrough, EarliestGap: &earliestGap}}}
	provider := &candleProviderStub{fetch: func(_ []string, _ string, _ string, start, end time.Time) ([]market.ProviderCandle, error) {
		if !start.Equal(earliestGap) || !end.Equal(coveredThrough) {
			t.Fatalf("gap backfill range = [%s,%s), want [%s,%s)", start, end, earliestGap, coveredThrough)
		}
		return []market.ProviderCandle{dailyProviderCandle("90", earliestGap)}, nil
	}}
	collector, err := NewCandleCollector(provider, store, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create candle collector: %v", err)
	}
	if err := collector.Poll(context.Background()); err != nil {
		t.Fatalf("poll missing candle gap: %v", err)
	}
	if len(store.persisted) != 1 || len(store.persisted[0].candles) != 1 || !store.persisted[0].candles[0].OpenTime.Equal(earliestGap) {
		t.Fatalf("persisted gap candles = %+v", store.persisted)
	}
}

func TestCandleCollectorRejectsMalformedBatchWithoutPartialPersistence(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	mapping := approvedMapping("coinlore.v2", "90", uuid.New(), now)
	store := &candleStoreStub{candidates: []CandleBackfillCandidate{{Mapping: mapping}}}
	provider := &candleProviderStub{fetch: func(_ []string, _ string, _ string, _, end time.Time) ([]market.ProviderCandle, error) {
		candle := dailyProviderCandle("90", end.Add(-24*time.Hour))
		return []market.ProviderCandle{candle, candle}, nil
	}}
	collector, err := NewCandleCollector(provider, store, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create candle collector: %v", err)
	}
	if err := collector.Poll(context.Background()); err == nil {
		t.Fatal("duplicate provider candles unexpectedly succeeded")
	}
	if len(store.persisted) != 0 || len(store.failures) != 1 {
		t.Fatalf("persisted batches/failure records = %d/%d; malformed response must not partially persist", len(store.persisted), len(store.failures))
	}
}

func TestCandleCollectorRetriesProviderFailuresAndBoundsWork(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	candidates := make([]CandleBackfillCandidate, maxCandleBackfillsPerPoll+1)
	for index := range candidates {
		providerAssetID := fmt.Sprintf("asset-%02d", index)
		candidates[index] = CandleBackfillCandidate{Mapping: approvedMapping("coinlore.v2", providerAssetID, uuid.New(), now)}
	}
	store := &candleStoreStub{candidates: candidates}
	provider := &candleProviderStub{fetch: func(_ []string, _ string, _ string, _, _ time.Time) ([]market.ProviderCandle, error) {
		return nil, errors.New("provider unavailable")
	}}
	collector, err := NewCandleCollector(provider, store, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create candle collector: %v", err)
	}
	if err := collector.Poll(context.Background()); err == nil {
		t.Fatal("provider failure unexpectedly succeeded")
	}
	if len(provider.requests) != 1 || len(store.failures) != 1 || !store.failures[0].nextAttemptAt.Equal(now.Add(candleBackfillRetryDelay)) {
		t.Fatalf("requests/failure retry = %d/%+v", len(provider.requests), store.failures)
	}
	if store.requestedLimit != maxCandleBackfillsPerPoll {
		t.Fatalf("requested candidate limit = %d, want %d", store.requestedLimit, maxCandleBackfillsPerPoll)
	}
}

func TestCandleCollectorDoesNotFetchUnapprovedMapping(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	pending := market.ProviderAssetMapping{
		ProviderID: "coinlore.v2", ProviderAssetID: "90", Status: market.MappingPendingReview,
		SourceSymbol: "BTC", SourceName: "Bitcoin",
	}
	store := &candleStoreStub{candidates: []CandleBackfillCandidate{{Mapping: pending}}}
	provider := &candleProviderStub{}
	collector, err := NewCandleCollector(provider, store, nil, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create candle collector: %v", err)
	}
	if err := collector.Poll(context.Background()); err == nil {
		t.Fatal("pending provider mapping unexpectedly accepted")
	}
	if len(provider.requests) != 0 || len(store.persisted) != 0 {
		t.Fatalf("provider requests/persisted batches = %d/%d for an unapproved mapping", len(provider.requests), len(store.persisted))
	}
}

type candleProviderStub struct {
	requests []candleRequest
	fetch    func([]string, string, string, time.Time, time.Time) ([]market.ProviderCandle, error)
}

type candleRequest struct {
	ids      []string
	currency string
	interval string
	start    time.Time
	end      time.Time
}

func (*candleProviderStub) Metadata() market.ProviderMetadata {
	return market.ProviderMetadata{ID: "coinlore.v2", Name: "test provider"}
}

func (*candleProviderStub) Capabilities() market.ProviderCapabilities {
	return market.ProviderCapabilities{Candles: true}
}

func (*candleProviderStub) FetchAssets(context.Context) ([]market.ProviderAsset, error) {
	return nil, errors.New("asset collection is not used by the candle collector")
}

func (*candleProviderStub) FetchQuotes(context.Context, []string, string) ([]market.ProviderQuote, error) {
	return nil, errors.New("quote collection is not used by the candle collector")
}

func (p *candleProviderStub) FetchCandles(_ context.Context, ids []string, currency, interval string, start, end time.Time) ([]market.ProviderCandle, error) {
	p.requests = append(p.requests, candleRequest{ids: append([]string(nil), ids...), currency: currency, interval: interval, start: start, end: end})
	if p.fetch == nil {
		return nil, nil
	}
	return p.fetch(ids, currency, interval, start, end)
}

type candleStoreStub struct {
	candidates     []CandleBackfillCandidate
	requestedLimit int
	persisted      []persistedCandleBatch
	failures       []candleFailure
}

type persistedCandleBatch struct {
	mapping        market.ProviderAssetMapping
	currency       string
	interval       string
	candles        []market.Candle
	coveredThrough time.Time
	attemptedAt    time.Time
	nextAttemptAt  time.Time
}

type candleFailure struct {
	providerAssetID string
	nextAttemptAt   time.Time
}

func (s *candleStoreStub) ListDueCandleBackfills(_ context.Context, _ market.ProviderID, _, _ string, _ time.Time, limit int) ([]CandleBackfillCandidate, error) {
	s.requestedLimit = limit
	if len(s.candidates) < limit {
		return append([]CandleBackfillCandidate(nil), s.candidates...), nil
	}
	return append([]CandleBackfillCandidate(nil), s.candidates[:limit]...), nil
}

func (s *candleStoreStub) PersistCandlesAndAdvanceBackfill(_ context.Context, mapping market.ProviderAssetMapping, currency, interval string, candles []market.Candle, coveredThrough, attemptedAt, nextAttemptAt time.Time) error {
	s.persisted = append(s.persisted, persistedCandleBatch{
		mapping: mapping, currency: currency, interval: interval,
		candles: append([]market.Candle(nil), candles...), coveredThrough: coveredThrough,
		attemptedAt: attemptedAt, nextAttemptAt: nextAttemptAt,
	})
	return nil
}

func (s *candleStoreStub) RecordCandleBackfillAttempt(_ context.Context, _ market.ProviderID, providerAssetID, _, _ string, _ *time.Time, _, nextAttemptAt time.Time) error {
	s.failures = append(s.failures, candleFailure{providerAssetID: providerAssetID, nextAttemptAt: nextAttemptAt})
	return nil
}

func dailyProviderCandle(providerAssetID string, openTime time.Time) market.ProviderCandle {
	return market.ProviderCandle{
		ProviderAssetID: providerAssetID, QuoteCurrency: "USD", Interval: "1d",
		Open: "10.00", High: "12.00", Low: "9.00", Close: "11.00", Volume: "123.456",
		OpenTime: openTime.UTC().Format(time.RFC3339), CloseTime: openTime.UTC().Add(24 * time.Hour).Format(time.RFC3339),
	}
}
