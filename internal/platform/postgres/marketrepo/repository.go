package marketrepo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/goodaarzii/Chirypto/internal/app/marketread"
	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/ingest"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/marketdbgen"
	"github.com/goodaarzii/Chirypto/internal/platform/telemetry"
)

type Repository struct {
	pool    *pgxpool.Pool
	queries *marketdbgen.Queries
}

const providerMappingDiscoveryBatchSize = 1000

func New(pool *pgxpool.Pool) (*Repository, error) {
	if pool == nil {
		return nil, errors.New("PostgreSQL pool is required")
	}
	return &Repository{pool: pool, queries: marketdbgen.New(pool)}, nil
}

func (r *Repository) PersistLatestQuote(ctx context.Context, quote market.Quote, event ingest.QuoteEvent) (accepted bool, resultErr error) {
	if ctx == nil {
		return false, errors.New("market quote persistence context is required")
	}
	if err := event.ValidateForQuote(quote); err != nil {
		return false, fmt.Errorf("validate market quote outbox event: %w", err)
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin market quote persistence transaction: %w", err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(rollbackCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			resultErr = errors.Join(resultErr, fmt.Errorf("rollback market quote persistence transaction: %w", err))
		}
	}()

	queries := r.queries.WithTx(tx)
	rowsAffected, err := queries.UpsertLatestMarketQuote(ctx, marketdbgen.UpsertLatestMarketQuoteParams{
		AssetID: uuidValue(quote.AssetID), QuoteCurrency: quote.QuoteCurrency,
		ProviderID: string(quote.ProviderID), Price: string(quote.Price),
		EventTime: timestampValue(quote.EventTime), ReceivedAt: timestampValue(quote.ReceivedAt),
		ProcessedAt: timestampValue(quote.ProcessedAt), Freshness: string(quote.Freshness),
	})
	if err != nil {
		return false, fmt.Errorf("upsert latest market quote: %w", err)
	}
	if rowsAffected == 0 {
		return false, nil
	}
	if err := queries.CreateMarketOutboxEvent(ctx, marketdbgen.CreateMarketOutboxEventParams{
		ID: uuidValue(event.ID), EventType: event.EventType,
		OccurredAt: timestampValue(event.OccurredAt), EventBody: event.Body, Traceparent: telemetry.TraceParent(ctx),
	}); err != nil {
		return false, fmt.Errorf("insert market quote outbox event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit market quote persistence transaction: %w", err)
	}
	committed = true
	return true, nil
}

func (r *Repository) ListDueCandleBackfills(ctx context.Context, provider market.ProviderID, currency, interval string, now time.Time, limit int) ([]ingest.CandleBackfillCandidate, error) {
	if r == nil || r.queries == nil {
		return nil, errors.New("market repository is not initialized")
	}
	if ctx == nil || !provider.Valid() || currency != "USD" || interval != "1d" || now.IsZero() || limit <= 0 || limit > 100 {
		return nil, errors.New("market candle backfill query is invalid")
	}
	rows, err := r.queries.ListDueMarketCandleBackfills(ctx, marketdbgen.ListDueMarketCandleBackfillsParams{
		ProviderID: string(provider), QuoteCurrency: currency, Interval: interval,
		Now: timestampValue(now), BatchSize: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list due market candle backfills: %w", err)
	}
	candidates := make([]ingest.CandleBackfillCandidate, 0, len(rows))
	for _, row := range rows {
		assetID, err := uuidFromDB(row.CanonicalAssetID)
		if err != nil {
			return nil, fmt.Errorf("decode candle backfill canonical asset ID: %w", err)
		}
		if !row.ReviewedAt.Valid {
			return nil, errors.New("approved candle backfill mapping has no review timestamp")
		}
		reviewedAt := row.ReviewedAt.Time.UTC()
		mapping := market.ProviderAssetMapping{
			ProviderID: market.ProviderID(row.ProviderID), ProviderAssetID: row.ProviderAssetID,
			AssetID: &assetID, Status: market.MappingStatus(row.ReviewStatus),
			SourceSymbol: row.SourceSymbol, SourceName: row.SourceName, ReviewedAt: &reviewedAt,
		}
		if err := mapping.Validate(); err != nil {
			return nil, fmt.Errorf("validate candle backfill mapping: %w", err)
		}
		candidate := ingest.CandleBackfillCandidate{Mapping: mapping}
		if row.CoveredThrough.Valid {
			coveredThrough := row.CoveredThrough.Time.UTC()
			candidate.CoveredThrough = &coveredThrough
		}
		if row.EarliestGap.Valid {
			earliestGap := row.EarliestGap.Time.UTC()
			candidate.EarliestGap = &earliestGap
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

func (r *Repository) PersistCandlesAndAdvanceBackfill(ctx context.Context, mapping market.ProviderAssetMapping, currency, interval string, candles []market.Candle, coveredThrough, attemptedAt, nextAttemptAt time.Time) (resultErr error) {
	if r == nil || r.queries == nil {
		return errors.New("market repository is not initialized")
	}
	if ctx == nil || mapping.Validate() != nil || mapping.Status != market.MappingApproved || mapping.AssetID == nil ||
		currency != "USD" || interval != "1d" || !validBackfillTimes(coveredThrough, attemptedAt, nextAttemptAt) {
		return errors.New("market candle persistence request is invalid")
	}
	seen := make(map[time.Time]struct{}, len(candles))
	for _, candle := range candles {
		if err := candle.Validate(); err != nil {
			return fmt.Errorf("validate market candle before persistence: %w", err)
		}
		if candle.AssetID != *mapping.AssetID || candle.ProviderID != mapping.ProviderID || candle.ProviderAssetID != mapping.ProviderAssetID ||
			candle.QuoteCurrency != currency || candle.Interval != interval || !candle.OpenTime.Before(coveredThrough) {
			return errors.New("market candle does not match the persistence mapping or coverage cursor")
		}
		if _, duplicate := seen[candle.OpenTime]; duplicate {
			return errors.New("market candle persistence batch contains a duplicate open time")
		}
		seen[candle.OpenTime] = struct{}{}
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin market candle persistence transaction: %w", err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(rollbackCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			resultErr = errors.Join(resultErr, fmt.Errorf("rollback market candle persistence transaction: %w", err))
		}
	}()

	queries := r.queries.WithTx(tx)
	canonicalAssetID, err := queries.VerifyApprovedMarketCandleMapping(ctx, marketdbgen.VerifyApprovedMarketCandleMappingParams{
		ProviderID: string(mapping.ProviderID), ProviderAssetID: mapping.ProviderAssetID,
	})
	if err != nil {
		return fmt.Errorf("verify approved market candle mapping: %w", err)
	}
	verifiedAssetID, err := uuidFromDB(canonicalAssetID)
	if err != nil {
		return fmt.Errorf("decode approved market candle asset ID: %w", err)
	}
	if verifiedAssetID != *mapping.AssetID {
		return errors.New("market candle mapping changed before persistence")
	}
	for _, candle := range candles {
		candle = normalizePersistedCandle(candle)
		if err := queries.UpsertMarketCandle(ctx, marketdbgen.UpsertMarketCandleParams{
			AssetID: uuidValue(candle.AssetID), ProviderID: string(candle.ProviderID), ProviderAssetID: candle.ProviderAssetID,
			QuoteCurrency: candle.QuoteCurrency, Interval: candle.Interval,
			OpenTime: timestampValue(candle.OpenTime), CloseTime: timestampValue(candle.CloseTime),
			Open: string(candle.Open), High: string(candle.High), Low: string(candle.Low), Close: string(candle.Close), Volume: string(candle.Volume),
			ReceivedAt: timestampValue(candle.ReceivedAt), ProcessedAt: timestampValue(candle.ProcessedAt), Freshness: string(candle.Freshness),
		}); err != nil {
			return fmt.Errorf("upsert market candle: %w", err)
		}
	}
	if err := queries.RecordMarketCandleBackfillAttempt(ctx, marketdbgen.RecordMarketCandleBackfillAttemptParams{
		ProviderID: string(mapping.ProviderID), ProviderAssetID: mapping.ProviderAssetID,
		QuoteCurrency: currency, Interval: interval, CoveredThrough: timestampValue(coveredThrough),
		LastAttemptAt: timestampValue(attemptedAt), NextAttemptAt: timestampValue(nextAttemptAt),
	}); err != nil {
		return fmt.Errorf("advance market candle backfill cursor: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit market candle persistence transaction: %w", err)
	}
	committed = true
	return nil
}

func (r *Repository) RecordCandleBackfillAttempt(ctx context.Context, provider market.ProviderID, providerAssetID, currency, interval string, coveredThrough *time.Time, attemptedAt, nextAttemptAt time.Time) error {
	if r == nil || r.queries == nil {
		return errors.New("market repository is not initialized")
	}
	if ctx == nil || !provider.Valid() || !market.ValidProviderAssetID(providerAssetID) || currency != "USD" || interval != "1d" ||
		attemptedAt.IsZero() || nextAttemptAt.IsZero() || nextAttemptAt.Before(attemptedAt) {
		return errors.New("market candle backfill retry is invalid")
	}
	var cursor pgtype.Timestamptz
	if coveredThrough != nil {
		if coveredThrough.IsZero() || !coveredThrough.Equal(coveredThrough.UTC().Truncate(24*time.Hour)) {
			return errors.New("market candle backfill coverage cursor is invalid")
		}
		cursor = timestampValue(*coveredThrough)
	}
	if err := r.queries.RecordMarketCandleBackfillAttempt(ctx, marketdbgen.RecordMarketCandleBackfillAttemptParams{
		ProviderID: string(provider), ProviderAssetID: providerAssetID, QuoteCurrency: currency,
		Interval: interval, CoveredThrough: cursor, LastAttemptAt: timestampValue(attemptedAt), NextAttemptAt: timestampValue(nextAttemptAt),
	}); err != nil {
		return fmt.Errorf("record market candle backfill attempt: %w", err)
	}
	return nil
}

func validBackfillTimes(coveredThrough, attemptedAt, nextAttemptAt time.Time) bool {
	return !coveredThrough.IsZero() && coveredThrough.Equal(coveredThrough.UTC().Truncate(24*time.Hour)) &&
		!attemptedAt.IsZero() && !nextAttemptAt.IsZero() && !nextAttemptAt.Before(attemptedAt)
}

func normalizePersistedCandle(candle market.Candle) market.Candle {
	candle.OpenTime = candle.OpenTime.UTC().Truncate(time.Microsecond)
	candle.CloseTime = candle.CloseTime.UTC().Truncate(time.Microsecond)
	candle.ReceivedAt = candle.ReceivedAt.UTC().Truncate(time.Microsecond)
	candle.ProcessedAt = candle.ProcessedAt.UTC().Truncate(time.Microsecond)
	return candle
}

func (r *Repository) ClaimPendingQuoteEvents(ctx context.Context, claimID uuid.UUID, now, leaseUntil time.Time, limit int) ([]ingest.ClaimedQuoteEvent, error) {
	if r == nil || r.queries == nil {
		return nil, errors.New("market repository is not initialized")
	}
	if ctx == nil || claimID == uuid.Nil || now.IsZero() || !leaseUntil.After(now) || limit <= 0 || limit > 100 {
		return nil, errors.New("market quote outbox claim is invalid")
	}
	rows, err := r.queries.ClaimMarketOutboxEvents(ctx, marketdbgen.ClaimMarketOutboxEventsParams{
		LeaseToken: uuidValue(claimID), LeaseExpiresAt: timestampValue(leaseUntil),
		Now: timestampValue(now), BatchSize: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("claim pending market quote events: %w", err)
	}
	events := make([]ingest.ClaimedQuoteEvent, 0, len(rows))
	for _, row := range rows {
		eventID, err := uuidFromDB(row.ID)
		if err != nil {
			return nil, fmt.Errorf("decode claimed market quote event ID: %w", err)
		}
		if !row.OccurredAt.Valid {
			return nil, errors.New("claimed market quote event occurrence time is null")
		}
		events = append(events, ingest.ClaimedQuoteEvent{
			Event: ingest.QuoteEvent{
				ID: eventID, EventType: row.EventType, OccurredAt: row.OccurredAt.Time.UTC(),
				Body: append([]byte(nil), row.EventBody...), TraceParent: row.Traceparent,
			},
			Attempts: row.Attempts,
		})
	}
	return events, nil
}

func (r *Repository) MarkQuoteEventPublished(ctx context.Context, eventID, claimID uuid.UUID, publishedAt time.Time) error {
	if r == nil || r.queries == nil {
		return errors.New("market repository is not initialized")
	}
	if ctx == nil || eventID == uuid.Nil || claimID == uuid.Nil || publishedAt.IsZero() {
		return errors.New("market quote published acknowledgement is invalid")
	}
	rowsAffected, err := r.queries.MarkMarketOutboxEventPublished(ctx, marketdbgen.MarkMarketOutboxEventPublishedParams{
		PublishedAt: timestampValue(publishedAt), ID: uuidValue(eventID), LeaseToken: uuidValue(claimID),
	})
	if err != nil {
		return fmt.Errorf("mark market quote event published: %w", err)
	}
	if rowsAffected != 1 {
		return errors.New("market quote outbox claim lease was lost")
	}
	return nil
}

func (r *Repository) ScheduleQuoteEventRetry(ctx context.Context, eventID, claimID uuid.UUID, nextAttemptAt time.Time) error {
	if r == nil || r.queries == nil {
		return errors.New("market repository is not initialized")
	}
	if ctx == nil || eventID == uuid.Nil || claimID == uuid.Nil || nextAttemptAt.IsZero() {
		return errors.New("market quote retry schedule is invalid")
	}
	rowsAffected, err := r.queries.ScheduleMarketOutboxEventRetry(ctx, marketdbgen.ScheduleMarketOutboxEventRetryParams{
		NextAttemptAt: timestampValue(nextAttemptAt), ID: uuidValue(eventID), LeaseToken: uuidValue(claimID),
	})
	if err != nil {
		return fmt.Errorf("schedule market quote event retry: %w", err)
	}
	if rowsAffected != 1 {
		return errors.New("market quote outbox claim lease was lost")
	}
	return nil
}

func (r *Repository) CreateAsset(ctx context.Context, asset market.Asset, createdAt time.Time) error {
	if err := asset.Validate(); err != nil {
		return fmt.Errorf("validate market asset: %w", err)
	}
	if createdAt.IsZero() {
		return errors.New("market asset creation time is required")
	}
	if err := r.queries.CreateMarketAsset(ctx, marketdbgen.CreateMarketAssetParams{
		ID: uuidValue(asset.ID), Symbol: asset.Symbol, Name: asset.Name, AssetType: string(asset.AssetType), CreatedAt: timestampValue(createdAt),
	}); err != nil {
		return fmt.Errorf("create market asset: %w", err)
	}
	return nil
}

func (r *Repository) FindAsset(ctx context.Context, id uuid.UUID) (market.Asset, error) {
	row, err := r.queries.FindMarketAssetByID(ctx, uuidValue(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return market.Asset{}, market.ErrAssetNotFound
	}
	if err != nil {
		return market.Asset{}, fmt.Errorf("find market asset: %w", err)
	}
	assetID, err := uuidFromDB(row.ID)
	if err != nil {
		return market.Asset{}, fmt.Errorf("decode market asset ID: %w", err)
	}
	asset := market.Asset{ID: assetID, Symbol: row.Symbol, Name: row.Name, AssetType: market.AssetType(row.AssetType)}
	if err := asset.Validate(); err != nil {
		return market.Asset{}, fmt.Errorf("validate persisted market asset: %w", err)
	}
	return asset, nil
}

func (r *Repository) FindAssetsBySymbol(ctx context.Context, symbol string) ([]market.Asset, error) {
	if !market.ValidAssetSymbol(symbol) {
		return nil, errors.New("market asset symbol is invalid")
	}
	rows, err := r.queries.FindMarketAssetsBySymbol(ctx, symbol)
	if err != nil {
		return nil, fmt.Errorf("find market assets by symbol: %w", err)
	}
	assets := make([]market.Asset, 0, len(rows))
	for _, row := range rows {
		id, err := uuidFromDB(row.ID)
		if err != nil {
			return nil, fmt.Errorf("decode market asset ID: %w", err)
		}
		asset := market.Asset{ID: id, Symbol: row.Symbol, Name: row.Name, AssetType: market.AssetType(row.AssetType)}
		if err := asset.Validate(); err != nil {
			return nil, fmt.Errorf("validate persisted market asset: %w", err)
		}
		assets = append(assets, asset)
	}
	return assets, nil
}

func (r *Repository) GetMarketOverview(ctx context.Context, quoteCurrency string, now time.Time, policy market.FreshnessPolicy) (marketread.Overview, error) {
	if r == nil || r.queries == nil {
		return marketread.Overview{}, errors.New("market repository is not initialized")
	}
	if ctx == nil || quoteCurrency != market.QuoteCurrencyUSD || now.IsZero() || policy.Validate() != nil {
		return marketread.Overview{}, errors.New("market overview query is invalid")
	}
	row, err := r.queries.GetMarketOverview(ctx, marketdbgen.GetMarketOverviewParams{
		FreshCutoff: timestampValue(now.Add(-policy.FreshFor)), FutureCutoff: timestampValue(now.Add(policy.MaximumFutureSkew)),
		DelayedCutoff: timestampValue(now.Add(-policy.DelayedFor)), QuoteCurrency: quoteCurrency,
	})
	if err != nil {
		return marketread.Overview{}, fmt.Errorf("%w: get market overview: %w", marketread.ErrDependencyUnavailable, err)
	}
	if row.CanonicalAssetCount < 0 || row.QuotedAssetCount < 0 || row.QuotedAssetCount > row.CanonicalAssetCount ||
		row.FreshQuoteCount < 0 || row.DelayedQuoteCount < 0 || row.StaleQuoteCount < 0 || row.UnquotedAssetCount < 0 ||
		row.FreshQuoteCount+row.DelayedQuoteCount+row.StaleQuoteCount != row.QuotedAssetCount ||
		row.UnquotedAssetCount+row.QuotedAssetCount != row.CanonicalAssetCount {
		return marketread.Overview{}, errors.New("market overview query returned inconsistent counts")
	}
	return marketread.Overview{
		QuoteCurrency: quoteCurrency, CanonicalAssetCount: row.CanonicalAssetCount, QuotedAssetCount: row.QuotedAssetCount,
		FreshQuoteCount: row.FreshQuoteCount, DelayedQuoteCount: row.DelayedQuoteCount, StaleQuoteCount: row.StaleQuoteCount,
		UnquotedAssetCount: row.UnquotedAssetCount,
	}, nil
}

func (r *Repository) ListCanonicalAssets(ctx context.Context, search string, pageSize, offset int) (marketread.AssetPage, error) {
	if r == nil || r.queries == nil {
		return marketread.AssetPage{}, errors.New("market repository is not initialized")
	}
	if ctx == nil || len(search) > marketread.MaximumSearchSize || pageSize < 1 || pageSize > marketread.MaximumPageSize || offset < 0 || offset > marketread.MaximumPageOffset {
		return marketread.AssetPage{}, errors.New("canonical market asset query is invalid")
	}
	totalCount, err := r.queries.CountCanonicalMarketAssets(ctx, search)
	if err != nil {
		return marketread.AssetPage{}, fmt.Errorf("%w: count canonical market assets: %w", marketread.ErrDependencyUnavailable, err)
	}
	rows, err := r.queries.ListCanonicalMarketAssets(ctx, marketdbgen.ListCanonicalMarketAssetsParams{
		Search: search, PageOffset: int32(offset), PageSize: int32(pageSize),
	})
	if err != nil {
		return marketread.AssetPage{}, fmt.Errorf("%w: list canonical market assets: %w", marketread.ErrDependencyUnavailable, err)
	}
	assets := make([]market.Asset, 0, len(rows))
	for _, row := range rows {
		assetID, err := uuidFromDB(row.ID)
		if err != nil {
			return marketread.AssetPage{}, fmt.Errorf("decode canonical market asset ID: %w", err)
		}
		asset := market.Asset{ID: assetID, Symbol: row.Symbol, Name: row.Name, AssetType: market.AssetType(row.AssetType)}
		if err := asset.Validate(); err != nil {
			return marketread.AssetPage{}, fmt.Errorf("validate canonical market asset: %w", err)
		}
		assets = append(assets, asset)
	}
	return marketread.AssetPage{Assets: assets, TotalCount: totalCount}, nil
}

func (r *Repository) FindCanonicalAsset(ctx context.Context, id uuid.UUID) (market.Asset, error) {
	if r == nil || r.queries == nil {
		return market.Asset{}, errors.New("market repository is not initialized")
	}
	if ctx == nil || id == uuid.Nil {
		return market.Asset{}, errors.New("canonical market asset ID is invalid")
	}
	row, err := r.queries.FindCanonicalMarketAssetByID(ctx, uuidValue(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return market.Asset{}, market.ErrAssetNotFound
	}
	if err != nil {
		return market.Asset{}, fmt.Errorf("%w: find canonical market asset: %w", marketread.ErrDependencyUnavailable, err)
	}
	assetID, err := uuidFromDB(row.ID)
	if err != nil {
		return market.Asset{}, fmt.Errorf("decode canonical market asset ID: %w", err)
	}
	asset := market.Asset{ID: assetID, Symbol: row.Symbol, Name: row.Name, AssetType: market.AssetType(row.AssetType)}
	if err := asset.Validate(); err != nil {
		return market.Asset{}, fmt.Errorf("validate canonical market asset: %w", err)
	}
	return asset, nil
}

func (r *Repository) FindLatestCanonicalQuote(ctx context.Context, id uuid.UUID, quoteCurrency string) (market.Quote, error) {
	if r == nil || r.queries == nil {
		return market.Quote{}, errors.New("market repository is not initialized")
	}
	if ctx == nil || id == uuid.Nil || quoteCurrency != market.QuoteCurrencyUSD {
		return market.Quote{}, errors.New("canonical market quote query is invalid")
	}
	row, err := r.queries.FindLatestCanonicalMarketQuote(ctx, marketdbgen.FindLatestCanonicalMarketQuoteParams{
		AssetID: uuidValue(id), QuoteCurrency: quoteCurrency,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return market.Quote{}, market.ErrQuoteNotFound
	}
	if err != nil {
		return market.Quote{}, fmt.Errorf("%w: find latest canonical market quote: %w", marketread.ErrDependencyUnavailable, err)
	}
	assetID, err := uuidFromDB(row.AssetID)
	if err != nil {
		return market.Quote{}, fmt.Errorf("decode canonical market quote asset ID: %w", err)
	}
	if !row.EventTime.Valid || !row.ReceivedAt.Valid || !row.ProcessedAt.Valid {
		return market.Quote{}, errors.New("canonical market quote timestamps are missing")
	}
	quote := market.Quote{
		AssetID: assetID, QuoteCurrency: row.QuoteCurrency, Price: market.Decimal(row.Price), ProviderID: market.ProviderID(row.ProviderID),
		EventTime: row.EventTime.Time.UTC(), ReceivedAt: row.ReceivedAt.Time.UTC(), ProcessedAt: row.ProcessedAt.Time.UTC(),
		Freshness: market.Freshness(row.Freshness),
	}
	if err := quote.Validate(); err != nil {
		return market.Quote{}, fmt.Errorf("validate persisted canonical market quote: %w", err)
	}
	return quote, nil
}

func (r *Repository) ListCanonicalCandles(ctx context.Context, assetID uuid.UUID, quoteCurrency, interval string, startTime, endTime time.Time, pageSize, offset int) (marketread.CandlePage, error) {
	if r == nil || r.queries == nil {
		return marketread.CandlePage{}, errors.New("market repository is not initialized")
	}
	_, startOffset := startTime.Zone()
	_, endOffset := endTime.Zone()
	if ctx == nil || assetID == uuid.Nil || quoteCurrency != market.QuoteCurrencyUSD || interval != market.CandleIntervalDaily ||
		startTime.IsZero() || endTime.IsZero() || startOffset != 0 || endOffset != 0 || !startTime.Before(endTime) ||
		endTime.Sub(startTime) > marketread.MaximumCandleHistory || pageSize < 1 || pageSize > marketread.MaximumPageSize ||
		offset < 0 || offset > marketread.MaximumPageOffset {
		return marketread.CandlePage{}, errors.New("canonical market candle query is invalid")
	}
	params := marketdbgen.CountCanonicalMarketCandlesParams{
		AssetID: uuidValue(assetID), QuoteCurrency: quoteCurrency, Interval: interval,
		StartTime: timestampValue(startTime.UTC()), EndTime: timestampValue(endTime.UTC()),
	}
	totalCount, err := r.queries.CountCanonicalMarketCandles(ctx, params)
	if err != nil {
		return marketread.CandlePage{}, fmt.Errorf("%w: count canonical market candles: %w", marketread.ErrDependencyUnavailable, err)
	}
	rows, err := r.queries.ListCanonicalMarketCandles(ctx, marketdbgen.ListCanonicalMarketCandlesParams{
		AssetID: uuidValue(assetID), QuoteCurrency: quoteCurrency, Interval: interval,
		StartTime: timestampValue(startTime.UTC()), EndTime: timestampValue(endTime.UTC()),
		PageOffset: int32(offset), PageSize: int32(pageSize),
	})
	if err != nil {
		return marketread.CandlePage{}, fmt.Errorf("%w: list canonical market candles: %w", marketread.ErrDependencyUnavailable, err)
	}
	candles := make([]market.Candle, 0, len(rows))
	for _, row := range rows {
		rowAssetID, err := uuidFromDB(row.AssetID)
		if err != nil {
			return marketread.CandlePage{}, fmt.Errorf("decode canonical market candle asset ID: %w", err)
		}
		if !row.OpenTime.Valid || !row.CloseTime.Valid || !row.ReceivedAt.Valid || !row.ProcessedAt.Valid {
			return marketread.CandlePage{}, errors.New("canonical market candle timestamps are missing")
		}
		candle := market.Candle{
			AssetID: rowAssetID, QuoteCurrency: row.QuoteCurrency, Interval: row.Interval,
			Open: market.Decimal(row.Open), High: market.Decimal(row.High), Low: market.Decimal(row.Low),
			Close: market.Decimal(row.Close), Volume: market.Decimal(row.Volume),
			OpenTime: row.OpenTime.Time.UTC(), CloseTime: row.CloseTime.Time.UTC(),
			ProviderID: market.ProviderID(row.ProviderID), ProviderAssetID: row.ProviderAssetID,
			ReceivedAt: row.ReceivedAt.Time.UTC(), ProcessedAt: row.ProcessedAt.Time.UTC(), Freshness: market.Freshness(row.Freshness),
		}
		if err := candle.Validate(); err != nil || candle.AssetID != assetID || candle.QuoteCurrency != quoteCurrency ||
			candle.Interval != interval || candle.OpenTime.Before(startTime) || !candle.OpenTime.Before(endTime) {
			return marketread.CandlePage{}, errors.New("persisted canonical market candle is invalid")
		}
		candles = append(candles, candle)
	}
	if totalCount < 0 || int64(len(candles)) > totalCount {
		return marketread.CandlePage{}, errors.New("canonical market candle query returned inconsistent counts")
	}
	return marketread.CandlePage{Candles: candles, TotalCount: totalCount}, nil
}

func (r *Repository) ListMoverCandidates(ctx context.Context, windowDays int, asOf time.Time) ([]marketread.MoverCandidate, error) {
	if r == nil || r.queries == nil {
		return nil, errors.New("market repository is not initialized")
	}
	if ctx == nil || (windowDays != 1 && windowDays != 7 && windowDays != 30) || asOf.IsZero() {
		return nil, errors.New("market mover query is invalid")
	}
	rows, err := r.queries.ListMarketMoverCandidates(ctx, marketdbgen.ListMarketMoverCandidatesParams{
		AsOf: timestampValue(asOf.UTC()), WindowDays: int32(windowDays),
	})
	if err != nil {
		return nil, fmt.Errorf("%w: list market mover candidates: %w", marketread.ErrDependencyUnavailable, err)
	}
	candidates := make([]marketread.MoverCandidate, 0, len(rows))
	for _, row := range rows {
		assetID, err := uuidFromDB(row.AssetID)
		if err != nil {
			return nil, fmt.Errorf("decode market mover asset ID: %w", err)
		}
		if !row.LatestCandleOpenTime.Valid || !row.LatestCandleCloseTime.Valid || !row.ComparisonCandleOpenTime.Valid ||
			!row.ComparisonCandleCloseTime.Valid || !row.ReceivedAt.Valid || !row.ProcessedAt.Valid {
			return nil, errors.New("market mover timestamps are missing")
		}
		asset := market.Asset{ID: assetID, Symbol: row.Symbol, Name: row.Name, AssetType: market.AssetType(row.AssetType)}
		if err := asset.Validate(); err != nil {
			return nil, fmt.Errorf("validate market mover asset: %w", err)
		}
		candidates = append(candidates, marketread.MoverCandidate{
			Asset: asset, QuoteCurrency: row.QuoteCurrency, LatestClose: market.Decimal(row.LatestClose),
			ComparisonClose: market.Decimal(row.ComparisonClose), ProviderID: market.ProviderID(row.ProviderID),
			ProviderAssetID: row.ProviderAssetID, LatestCandleOpenTime: row.LatestCandleOpenTime.Time.UTC(),
			LatestCandleCloseTime: row.LatestCandleCloseTime.Time.UTC(), ComparisonCandleOpenTime: row.ComparisonCandleOpenTime.Time.UTC(),
			ComparisonCandleCloseTime: row.ComparisonCandleCloseTime.Time.UTC(), ReceivedAt: row.ReceivedAt.Time.UTC(),
			ProcessedAt: row.ProcessedAt.Time.UTC(), Freshness: market.Freshness(row.Freshness),
		})
	}
	return candidates, nil
}

func (r *Repository) DiscoverProviderAssets(ctx context.Context, provider market.ProviderID, assets []market.ProviderAsset, seenAt time.Time) (discovered []market.ProviderAssetMapping, resultErr error) {
	if r == nil || r.pool == nil || r.queries == nil {
		return nil, errors.New("market repository is not initialized")
	}
	if ctx == nil || !provider.Valid() || len(assets) == 0 || len(assets) > market.MaxProviderAssetsPerPoll || seenAt.IsZero() {
		return nil, errors.New("provider asset discovery request is invalid")
	}
	type providerMappingInput struct {
		ProviderAssetID string `json:"provider_asset_id"`
		SourceSymbol    string `json:"source_symbol"`
		SourceName      string `json:"source_name"`
	}
	inputs := make([]providerMappingInput, len(assets))
	seen := make(map[string]struct{}, len(assets))
	for index, asset := range assets {
		if err := asset.Validate(); err != nil {
			return nil, fmt.Errorf("validate provider asset discovery item: %w", err)
		}
		if _, ok := seen[asset.ProviderAssetID]; ok {
			return nil, errors.New("provider asset discovery contains a duplicate provider ID")
		}
		seen[asset.ProviderAssetID] = struct{}{}
		inputs[index] = providerMappingInput{
			ProviderAssetID: asset.ProviderAssetID, SourceSymbol: asset.Symbol, SourceName: asset.Name,
		}
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin provider asset discovery transaction: %w", err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(rollbackCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			resultErr = errors.Join(resultErr, fmt.Errorf("rollback provider asset discovery transaction: %w", err))
		}
	}()

	queries := r.queries.WithTx(tx)
	discovered = make([]market.ProviderAssetMapping, 0, len(assets))
	for start := 0; start < len(inputs); start += providerMappingDiscoveryBatchSize {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := min(start+providerMappingDiscoveryBatchSize, len(inputs))
		batch := inputs[start:end]
		payload, err := json.Marshal(batch)
		if err != nil {
			return nil, fmt.Errorf("encode provider asset discovery batch: %w", err)
		}
		if err := queries.CreatePendingMarketProviderMappings(ctx, marketdbgen.CreatePendingMarketProviderMappingsParams{
			ProviderID: string(provider), SeenAt: timestampValue(seenAt), MappingJson: payload,
		}); err != nil {
			return nil, fmt.Errorf("create pending provider mapping batch: %w", err)
		}
		providerAssetIDs := make([]string, len(batch))
		for index, asset := range batch {
			providerAssetIDs[index] = asset.ProviderAssetID
		}
		rows, err := queries.ListMarketProviderMappings(ctx, marketdbgen.ListMarketProviderMappingsParams{
			ProviderID: string(provider), Column2: providerAssetIDs,
		})
		if err != nil {
			return nil, fmt.Errorf("list discovered provider mappings: %w", err)
		}
		if len(rows) != len(batch) {
			return nil, errors.New("provider mapping discovery returned an incomplete batch")
		}
		for _, row := range rows {
			mapping, err := mappingFromDB(row)
			if err != nil {
				return nil, fmt.Errorf("decode discovered provider mapping: %w", err)
			}
			discovered = append(discovered, mapping)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit provider asset discovery transaction: %w", err)
	}
	committed = true
	return discovered, nil
}

func (r *Repository) CreateProviderMapping(ctx context.Context, mapping market.ProviderAssetMapping, firstSeenAt time.Time) error {
	if err := mapping.Validate(); err != nil {
		return fmt.Errorf("validate provider asset mapping: %w", err)
	}
	if firstSeenAt.IsZero() {
		return errors.New("provider asset first-seen time is required")
	}
	var canonicalAssetID pgtype.UUID
	if mapping.AssetID != nil {
		canonicalAssetID = uuidValue(*mapping.AssetID)
	}
	var reviewedAt pgtype.Timestamptz
	if mapping.ReviewedAt != nil {
		reviewedAt = timestampValue(*mapping.ReviewedAt)
	}
	if err := r.queries.CreateProviderAssetMapping(ctx, marketdbgen.CreateProviderAssetMappingParams{
		ProviderID: string(mapping.ProviderID), ProviderAssetID: mapping.ProviderAssetID,
		CanonicalAssetID: canonicalAssetID, ReviewStatus: string(mapping.Status),
		SourceSymbol: mapping.SourceSymbol, SourceName: mapping.SourceName,
		FirstSeenAt: timestampValue(firstSeenAt), ReviewedAt: reviewedAt,
	}); err != nil {
		return fmt.Errorf("create provider asset mapping: %w", err)
	}
	return nil
}

func (r *Repository) FindProviderMapping(ctx context.Context, provider market.ProviderID, providerAssetID string) (market.ProviderAssetMapping, error) {
	row, err := r.queries.FindProviderAssetMapping(ctx, marketdbgen.FindProviderAssetMappingParams{
		ProviderID: string(provider), ProviderAssetID: providerAssetID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return market.ProviderAssetMapping{}, market.ErrProviderMappingNotFound
	}
	if err != nil {
		return market.ProviderAssetMapping{}, fmt.Errorf("find provider asset mapping: %w", err)
	}
	mapping, err := mappingFromDB(row)
	if err != nil {
		return market.ProviderAssetMapping{}, fmt.Errorf("decode provider asset mapping: %w", err)
	}
	return mapping, nil
}

func (r *Repository) ReviewProviderMapping(ctx context.Context, provider market.ProviderID, providerAssetID string, status market.MappingStatus, assetID *uuid.UUID, reviewedAt time.Time) error {
	if !provider.Valid() || !market.ValidProviderAssetID(providerAssetID) || reviewedAt.IsZero() {
		return errors.New("provider asset mapping review is invalid")
	}
	var canonicalAssetID pgtype.UUID
	switch status {
	case market.MappingApproved:
		if assetID == nil || *assetID == uuid.Nil {
			return errors.New("approved mapping review requires a canonical asset ID")
		}
		canonicalAssetID = uuidValue(*assetID)
	case market.MappingRejected:
		if assetID != nil {
			return errors.New("rejected mapping review cannot have a canonical asset ID")
		}
	default:
		return errors.New("mapping review must approve or reject the provider asset")
	}
	rowsAffected, err := r.queries.ReviewProviderAssetMapping(ctx, marketdbgen.ReviewProviderAssetMappingParams{
		ProviderID: string(provider), ProviderAssetID: providerAssetID,
		CanonicalAssetID: canonicalAssetID, ReviewStatus: string(status), ReviewedAt: timestampValue(reviewedAt),
	})
	if err != nil {
		return fmt.Errorf("review provider asset mapping: %w", err)
	}
	if rowsAffected == 0 {
		return market.ErrProviderMappingNotFound
	}
	return nil
}

func (r *Repository) DeleteExpiredMarketCandles(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if r == nil || r.queries == nil {
		return 0, errors.New("market repository is not initialized")
	}
	if ctx == nil || cutoff.IsZero() || limit <= 0 || limit > 1000 {
		return 0, errors.New("market candle retention request is invalid")
	}
	deleted, err := r.queries.DeleteExpiredMarketCandles(ctx, marketdbgen.DeleteExpiredMarketCandlesParams{
		Cutoff: timestampValue(cutoff), BatchSize: int32(limit),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired market candles: %w", err)
	}
	return deleted, nil
}

func (r *Repository) DeletePublishedMarketOutboxEvents(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if r == nil || r.queries == nil {
		return 0, errors.New("market repository is not initialized")
	}
	if ctx == nil || cutoff.IsZero() || limit <= 0 || limit > 1000 {
		return 0, errors.New("market outbox retention request is invalid")
	}
	deleted, err := r.queries.DeletePublishedMarketOutboxEvents(ctx, marketdbgen.DeletePublishedMarketOutboxEventsParams{
		Cutoff: timestampValue(cutoff), BatchSize: int32(limit),
	})
	if err != nil {
		return 0, fmt.Errorf("delete published market outbox events: %w", err)
	}
	return deleted, nil
}

func mappingFromDB(row marketdbgen.ProviderAssetMapping) (market.ProviderAssetMapping, error) {
	mapping := market.ProviderAssetMapping{
		ProviderID: market.ProviderID(row.ProviderID), ProviderAssetID: row.ProviderAssetID,
		Status: market.MappingStatus(row.ReviewStatus), SourceSymbol: row.SourceSymbol, SourceName: row.SourceName,
	}
	if row.CanonicalAssetID.Valid {
		assetID, err := uuidFromDB(row.CanonicalAssetID)
		if err != nil {
			return market.ProviderAssetMapping{}, err
		}
		mapping.AssetID = &assetID
	}
	if row.ReviewedAt.Valid {
		reviewedAt := row.ReviewedAt.Time.UTC()
		mapping.ReviewedAt = &reviewedAt
	}
	if err := mapping.Validate(); err != nil {
		return market.ProviderAssetMapping{}, err
	}
	return mapping, nil
}

func uuidValue(value uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: value, Valid: true}
}

func uuidFromDB(value pgtype.UUID) (uuid.UUID, error) {
	if !value.Valid {
		return uuid.Nil, errors.New("database UUID is null")
	}
	return uuid.UUID(value.Bytes), nil
}

func timestampValue(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value.UTC(), Valid: true}
}

var (
	_ market.AssetRepository           = (*Repository)(nil)
	_ marketread.Repository            = (*Repository)(nil)
	_ market.ProviderMappingRepository = (*Repository)(nil)
	_ ingest.QuoteStore                = (*Repository)(nil)
	_ ingest.QuoteOutboxStore          = (*Repository)(nil)
	_ ingest.RetentionStore            = (*Repository)(nil)
)
