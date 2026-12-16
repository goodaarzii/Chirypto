package ingest

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const (
	candleCollectionCurrency  = "USD"
	candleCollectionInterval  = "1d"
	maxCandleBackfillsPerPoll = 10
	maxCandleResponseSize     = 365
	maxDailyCandleHistoryDays = 364
	candleBackfillRetryDelay  = 5 * time.Minute
)

type CandleBackfillCandidate struct {
	Mapping        market.ProviderAssetMapping
	CoveredThrough *time.Time
	EarliestGap    *time.Time
}

type CandleStore interface {
	ListDueCandleBackfills(context.Context, market.ProviderID, string, string, time.Time, int) ([]CandleBackfillCandidate, error)
	PersistCandlesAndAdvanceBackfill(context.Context, market.ProviderAssetMapping, string, string, []market.Candle, time.Time, time.Time, time.Time) error
	RecordCandleBackfillAttempt(context.Context, market.ProviderID, string, string, string, *time.Time, time.Time, time.Time) error
}

type CandleIngestor struct {
	store CandleStore
}

func NewCandleIngestor(store CandleStore) (*CandleIngestor, error) {
	if store == nil {
		return nil, errors.New("market candle store is required")
	}
	return &CandleIngestor{store: store}, nil
}

func (i *CandleIngestor) PersistNormalizedCandles(ctx context.Context, mapping market.ProviderAssetMapping, currency, interval string, candles []market.Candle, start, coveredThrough, attemptedAt, nextAttemptAt time.Time) error {
	if i == nil || i.store == nil {
		return errors.New("market candle ingestor is not initialized")
	}
	if ctx == nil {
		return errors.New("market candle ingestion context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := mapping.Validate(); err != nil || mapping.Status != market.MappingApproved {
		return errors.New("market candle mapping must be approved")
	}
	if !market.ValidProviderAssetID(mapping.ProviderAssetID) || !validCandleWindow(start, coveredThrough, attemptedAt, nextAttemptAt) {
		return errors.New("market candle backfill window is invalid")
	}
	normalized := make([]market.Candle, len(candles))
	seen := make(map[time.Time]struct{}, len(candles))
	for index, candle := range candles {
		candle = normalizeCandleTimestamps(candle)
		if err := candle.Validate(); err != nil {
			return fmt.Errorf("validate normalized market candle: %w", err)
		}
		if candle.ProviderID != mapping.ProviderID || candle.ProviderAssetID != mapping.ProviderAssetID ||
			mapping.AssetID == nil || candle.AssetID != *mapping.AssetID || candle.QuoteCurrency != currency || candle.Interval != interval ||
			candle.OpenTime.Before(start) || !candle.OpenTime.Before(coveredThrough) {
			return errors.New("normalized market candle does not match the approved backfill window")
		}
		if _, duplicate := seen[candle.OpenTime]; duplicate {
			return errors.New("normalized market candle batch contains a duplicate open time")
		}
		seen[candle.OpenTime] = struct{}{}
		normalized[index] = candle
	}
	sort.Slice(normalized, func(i, j int) bool { return normalized[i].OpenTime.Before(normalized[j].OpenTime) })
	if err := i.store.PersistCandlesAndAdvanceBackfill(ctx, mapping, currency, interval, normalized, coveredThrough, attemptedAt, nextAttemptAt); err != nil {
		return fmt.Errorf("persist market candles and advance backfill: %w", err)
	}
	return nil
}

type CandleCollector struct {
	provider   market.Provider
	providerID market.ProviderID
	store      CandleStore
	ingestor   *CandleIngestor
	observer   market.QualityObserver
	metrics    MetricsObserver
	clock      func() time.Time
}

func NewCandleCollector(provider market.Provider, store CandleStore, observer market.QualityObserver, clock func() time.Time, metrics ...MetricsObserver) (*CandleCollector, error) {
	if provider == nil {
		return nil, errors.New("market candle provider is required")
	}
	metadata := provider.Metadata()
	if !metadata.ID.Valid() || !provider.Capabilities().Candles {
		return nil, errors.New("market data provider must have a valid ID and support candles")
	}
	if store == nil {
		return nil, errors.New("market candle repository is required")
	}
	if clock == nil {
		return nil, errors.New("market candle collection clock is required")
	}
	if len(metrics) > 1 {
		return nil, errors.New("at most one market metrics observer may be configured")
	}
	ingestor, err := NewCandleIngestor(store)
	if err != nil {
		return nil, err
	}
	var metricsObserver MetricsObserver
	if len(metrics) == 1 {
		metricsObserver = metrics[0]
	}
	return &CandleCollector{
		provider: provider, providerID: metadata.ID, store: store,
		ingestor: ingestor, observer: observer, metrics: metricsObserver, clock: clock,
	}, nil
}

// Poll backfills approved USD daily candle mappings in bounded batches. A
// successful request advances its UTC coverage cursor; failures remain due
// after a bounded retry delay.
func (c *CandleCollector) Poll(ctx context.Context) (pollErr error) {
	if c == nil || c.provider == nil || c.store == nil || c.ingestor == nil || c.clock == nil {
		return errors.New("market candle collector is not initialized")
	}
	if ctx == nil {
		return errors.New("market candle collection context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	started := time.Now()
	defer func() {
		if c.metrics != nil {
			c.metrics.ObserveCollection(c.providerID, CollectionCandles, time.Since(started), pollErr)
		}
	}()
	now := c.clock().UTC().Truncate(time.Microsecond)
	if now.IsZero() {
		return errors.New("market candle collection clock returned zero time")
	}
	end := now.Truncate(24 * time.Hour)
	candidates, err := c.store.ListDueCandleBackfills(ctx, c.providerID, candleCollectionCurrency, candleCollectionInterval, now, maxCandleBackfillsPerPoll)
	if err != nil {
		return fmt.Errorf("list due market candle backfills: %w", err)
	}
	if len(candidates) > maxCandleBackfillsPerPoll {
		return errors.New("market candle backfill repository exceeded its requested batch size")
	}
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return err
		}
		mapping := candidate.Mapping
		if err := mapping.Validate(); err != nil || mapping.Status != market.MappingApproved || mapping.ProviderID != c.providerID || mapping.AssetID == nil {
			return errors.New("market candle backfill contains an invalid or unapproved mapping")
		}
		if _, duplicate := seen[mapping.ProviderAssetID]; duplicate {
			return errors.New("market candle backfill contains a duplicate provider asset ID")
		}
		seen[mapping.ProviderAssetID] = struct{}{}
		start := end.AddDate(0, 0, -maxDailyCandleHistoryDays)
		if candidate.CoveredThrough != nil {
			start = candidate.CoveredThrough.UTC()
			if start.IsZero() || !start.Equal(start.Truncate(24*time.Hour)) {
				return errors.New("market candle backfill coverage cursor is invalid")
			}
			if candidate.EarliestGap != nil {
				earliestGap := candidate.EarliestGap.UTC()
				if earliestGap.IsZero() || !earliestGap.Equal(earliestGap.Truncate(24*time.Hour)) || !earliestGap.Before(start) {
					return errors.New("market candle backfill gap boundary is invalid")
				}
				start = earliestGap
			}
			if start.Before(end.AddDate(0, 0, -maxDailyCandleHistoryDays)) {
				start = end.AddDate(0, 0, -maxDailyCandleHistoryDays)
			}
		}
		if !start.Before(end) {
			continue
		}
		rawCandles, err := c.provider.FetchCandles(ctx, []string{mapping.ProviderAssetID}, candleCollectionCurrency, candleCollectionInterval, start, end)
		if err != nil {
			return c.recordCandleBackfillFailure(ctx, mapping, now, err)
		}
		candles, err := c.normalizeCandles(rawCandles, mapping, start, end, now)
		if err != nil {
			return c.recordCandleBackfillFailure(ctx, mapping, now, err)
		}
		nextAttemptAt := end.Add(24 * time.Hour)
		if err := c.ingestor.PersistNormalizedCandles(ctx, mapping, candleCollectionCurrency, candleCollectionInterval, candles, start, end, now, nextAttemptAt); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return c.recordCandleBackfillFailure(ctx, mapping, now, err)
		}
		if c.metrics != nil {
			c.metrics.RecordPersisted(c.providerID, CollectionCandles, len(candles))
		}
	}
	return nil
}

func (c *CandleCollector) normalizeCandles(rawCandles []market.ProviderCandle, mapping market.ProviderAssetMapping, start, end, now time.Time) ([]market.Candle, error) {
	if len(rawCandles) > maxCandleResponseSize {
		return nil, errors.New("market provider candle response exceeds the supported bound")
	}
	normalized := make([]market.Candle, 0, len(rawCandles))
	seen := make(map[time.Time]struct{}, len(rawCandles))
	for _, raw := range rawCandles {
		if raw.ProviderAssetID != mapping.ProviderAssetID || raw.QuoteCurrency != candleCollectionCurrency || raw.Interval != candleCollectionInterval {
			return nil, errors.New("market provider candle response contains an unexpected identity or interval")
		}
		openTime, err := market.ParseTimestamp(raw.OpenTime)
		if err != nil || openTime.Before(start) || !openTime.Before(end) || openTime.Hour() != 0 || openTime.Minute() != 0 || openTime.Second() != 0 || openTime.Nanosecond() != 0 {
			return nil, errors.New("market provider candle response contains an invalid daily open time")
		}
		closeTime, err := market.ParseTimestamp(raw.CloseTime)
		if err != nil || !closeTime.Equal(openTime.Add(24*time.Hour)) {
			return nil, errors.New("market provider candle response contains an invalid daily close time")
		}
		if _, duplicate := seen[openTime]; duplicate {
			return nil, errors.New("market provider candle response contains a duplicate open time")
		}
		seen[openTime] = struct{}{}
		candle, err := market.NormalizeCandle(c.providerID, mapping, raw, now, market.DefaultFreshnessPolicy(), c.observer)
		if err != nil {
			return nil, fmt.Errorf("normalize market provider candle: %w", err)
		}
		normalized = append(normalized, candle)
	}
	return normalized, nil
}

func (c *CandleCollector) recordCandleBackfillFailure(ctx context.Context, mapping market.ProviderAssetMapping, now time.Time, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	retryAt := now.Add(candleBackfillRetryDelay)
	if err := c.store.RecordCandleBackfillAttempt(ctx, c.providerID, mapping.ProviderAssetID, candleCollectionCurrency, candleCollectionInterval, nil, now, retryAt); err != nil {
		return errors.Join(cause, fmt.Errorf("record market candle backfill retry: %w", err))
	}
	return cause
}

func validCandleWindow(start, end, attemptedAt, nextAttemptAt time.Time) bool {
	return !start.IsZero() && !end.IsZero() && start.Before(end) &&
		start.Equal(start.UTC().Truncate(24*time.Hour)) && end.Equal(end.UTC().Truncate(24*time.Hour)) &&
		!attemptedAt.IsZero() && !nextAttemptAt.IsZero() && !nextAttemptAt.Before(attemptedAt)
}

func normalizeCandleTimestamps(candle market.Candle) market.Candle {
	candle.OpenTime = candle.OpenTime.UTC().Truncate(time.Microsecond)
	candle.CloseTime = candle.CloseTime.UTC().Truncate(time.Microsecond)
	candle.ReceivedAt = candle.ReceivedAt.UTC().Truncate(time.Microsecond)
	candle.ProcessedAt = candle.ProcessedAt.UTC().Truncate(time.Microsecond)
	return candle
}
