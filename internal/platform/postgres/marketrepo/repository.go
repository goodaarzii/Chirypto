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

	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/ingest"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/marketdbgen"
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
		OccurredAt: timestampValue(event.OccurredAt), EventBody: event.Body,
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
				ID: eventID, EventType: row.EventType, OccurredAt: row.OccurredAt.Time.UTC(), Body: append([]byte(nil), row.EventBody...),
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
			ProviderID: string(provider), FirstSeenAt: timestampValue(seenAt), MappingJson: payload,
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
	_ market.ProviderMappingRepository = (*Repository)(nil)
	_ ingest.QuoteStore                = (*Repository)(nil)
	_ ingest.QuoteOutboxStore          = (*Repository)(nil)
	_ ingest.RetentionStore            = (*Repository)(nil)
)
