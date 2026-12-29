package alertworkerrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/app/alertworker"
	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/alertdbgen"
	"github.com/goodaarzii/Chirypto/internal/platform/telemetry"
)

type Repository struct {
	pool    *pgxpool.Pool
	queries *alertdbgen.Queries
}

var _ alertworker.EventStore = (*Repository)(nil)
var _ alertworker.OutboxStore = (*Repository)(nil)

const maximumAlertRulesPerQuoteEvent = 10000

func New(pool *pgxpool.Pool) (*Repository, error) {
	if pool == nil {
		return nil, errors.New("Alert Worker PostgreSQL pool is required")
	}
	return &Repository{pool: pool, queries: alertdbgen.New(pool)}, nil
}

func (r *Repository) ApplyRuleChange(ctx context.Context, event appalert.RuleChangeEvent, identity alertworker.EventIdentity, projectedAt time.Time) error {
	if r == nil || r.queries == nil {
		return errors.New("Alert Worker PostgreSQL repository is not initialized")
	}
	if ctx == nil || event.EventID == uuid.Nil || identity.EventID != event.EventID || identity.Subject != event.EventType ||
		identity.ProcessedAt.IsZero() || event.AlertRuleID == uuid.Nil || event.OwnerID == uuid.Nil ||
		event.Revision < 1 || projectedAt.IsZero() || projectedAt.Before(event.OccurredAt) {
		return errors.New("alert rule projection update is invalid")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin alert rule projection transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	queries := alertdbgen.New(tx)
	inserted, err := recordInboxEvent(ctx, queries, identity)
	if err != nil {
		return err
	}
	if !inserted {
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit duplicate alert rule event: %w", err)
		}
		return nil
	}
	var rowsAffected int64
	switch event.EventType {
	case appalert.RuleUpsertedEventType:
		if event.Rule.ID != event.AlertRuleID || event.Rule.OwnerID != event.OwnerID || event.Rule.Revision != event.Revision {
			return errors.New("alert rule projection payload identity is inconsistent")
		}
		rowsAffected, err = queries.UpsertAlertRuleProjection(ctx, alertdbgen.UpsertAlertRuleProjectionParams{
			AlertRuleID: uuidValue(event.AlertRuleID), OwnerID: uuidValue(event.OwnerID), AssetID: uuidValue(event.Rule.AssetID),
			RuleType: textValue(string(event.Rule.Type)), Threshold: event.Rule.Threshold,
			QuoteCurrency: textValue(event.Rule.QuoteCurrency), CooldownSeconds: intValue(event.Rule.CooldownSeconds),
			Revision: event.Revision, CreatedAt: timestampValue(event.Rule.CreatedAt), UpdatedAt: timestampValue(event.Rule.UpdatedAt),
			EventID: uuidValue(event.EventID), ProjectedAt: timestampValue(projectedAt),
		})
	case appalert.RuleDeletedEventType:
		if event.DeletedAt.IsZero() || !event.OccurredAt.Equal(event.DeletedAt) || event.Revision < 2 {
			return errors.New("alert rule tombstone payload is invalid")
		}
		rowsAffected, err = queries.TombstoneAlertRuleProjection(ctx, alertdbgen.TombstoneAlertRuleProjectionParams{
			AlertRuleID: uuidValue(event.AlertRuleID), OwnerID: uuidValue(event.OwnerID), Revision: event.Revision,
			DeletedAt: timestampValue(event.DeletedAt), EventID: uuidValue(event.EventID), ProjectedAt: timestampValue(projectedAt),
		})
	default:
		return errors.New("alert rule event type is unsupported")
	}
	if err != nil {
		return fmt.Errorf("persist alert rule projection: %w", err)
	}
	if rowsAffected == 1 {
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit alert rule projection: %w", err)
		}
		return nil
	}
	current, err := queries.GetAlertRuleProjection(ctx, uuidValue(event.AlertRuleID))
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("alert rule projection was not inserted or updated")
	}
	if err != nil {
		return fmt.Errorf("read alert rule projection after conflict: %w", err)
	}
	currentOwner, err := uuidValueFromDB(current.OwnerID)
	if err != nil || currentOwner != event.OwnerID {
		return errors.New("alert rule projection owner does not match the event")
	}
	currentEventID, err := uuidValueFromDB(current.LastEventID)
	if err != nil {
		return errors.New("alert rule projection event identity is invalid")
	}
	if current.Revision > event.Revision || (current.Revision == event.Revision && currentEventID == event.EventID) ||
		(event.EventType == appalert.RuleUpsertedEventType && current.DeletedAt.Valid) {
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit stale alert rule event: %w", err)
		}
		return nil
	}
	return errors.New("alert rule projection revision conflicts with an event")
}

func (r *Repository) WasProcessed(ctx context.Context, identity alertworker.EventIdentity) (bool, error) {
	if r == nil || r.queries == nil {
		return false, errors.New("Alert Worker PostgreSQL repository is not initialized")
	}
	if ctx == nil || identity.EventID == uuid.Nil {
		return false, errors.New("Alert Worker event identity is invalid")
	}
	row, err := r.queries.GetAlertWorkerEventInbox(ctx, uuidValue(identity.EventID))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read Alert Worker event inbox: %w", err)
	}
	if row.Subject != identity.Subject || !bytes.Equal(row.BodySha256, identity.BodySHA256[:]) {
		return false, alertworker.ErrEventIdentityConflict
	}
	return true, nil
}

func (r *Repository) HasActivePercentRules(ctx context.Context, assetID uuid.UUID, quoteCurrency string) (bool, error) {
	if r == nil || r.queries == nil {
		return false, errors.New("Alert Worker PostgreSQL repository is not initialized")
	}
	if ctx == nil || assetID == uuid.Nil || quoteCurrency != market.QuoteCurrencyUSD {
		return false, errors.New("percentage alert lookup is invalid")
	}
	hasRules, err := r.queries.HasActivePercentAlertRulesForAsset(ctx, alertdbgen.HasActivePercentAlertRulesForAssetParams{
		AssetID: uuidValue(assetID), QuoteCurrency: textValue(quoteCurrency),
	})
	if err != nil {
		return false, fmt.Errorf("check active percentage alert projections: %w", err)
	}
	return hasRules, nil
}

func (r *Repository) ProcessQuote(ctx context.Context, identity alertworker.EventIdentity, quote market.Quote,
	reference *market.Candle, referenceResolved bool, evaluator *alertworker.RuleEvaluator) error {
	if r == nil || r.queries == nil {
		return errors.New("Alert Worker PostgreSQL repository is not initialized")
	}
	if ctx == nil || identity.EventID == uuid.Nil || identity.Subject != market.QuoteUpdatedEventType ||
		identity.ProcessedAt.IsZero() {
		return errors.New("alert quote cursor update is invalid")
	}
	if err := quote.Validate(); err != nil {
		return fmt.Errorf("validate alert quote cursor: %w", err)
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin alert quote cursor transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	queries := alertdbgen.New(tx)
	inserted, err := recordInboxEvent(ctx, queries, identity)
	if err != nil {
		return err
	}
	if !inserted {
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit duplicate market quote event: %w", err)
		}
		return nil
	}
	rowsAffected, err := queries.StoreLatestAlertMarketQuote(ctx, alertdbgen.StoreLatestAlertMarketQuoteParams{
		AssetID: uuidValue(quote.AssetID), QuoteCurrency: quote.QuoteCurrency, ProviderID: string(quote.ProviderID),
		EventID: uuidValue(identity.EventID), EventTime: timestampValue(quote.EventTime), Price: string(quote.Price),
		ReceivedAt: timestampValue(quote.ReceivedAt), ProcessedAt: timestampValue(quote.ProcessedAt),
		Freshness: string(quote.Freshness),
	})
	if err != nil {
		return fmt.Errorf("persist latest provider quote cursor: %w", err)
	}
	if rowsAffected == 0 || quote.Freshness != market.FreshnessFresh {
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit non-evaluable provider quote: %w", err)
		}
		return nil
	}
	projections, err := queries.ListActiveAlertRuleProjectionsForAsset(ctx, alertdbgen.ListActiveAlertRuleProjectionsForAssetParams{
		AssetID: uuidValue(quote.AssetID), QuoteCurrency: textValue(quote.QuoteCurrency),
		MaxRulesPlusOne: maximumAlertRulesPerQuoteEvent + 1,
	})
	if err != nil {
		return fmt.Errorf("list active alert rule projections for quote: %w", err)
	}
	if len(projections) > maximumAlertRulesPerQuoteEvent {
		return fmt.Errorf("asset exceeds the %d-rule evaluation batch limit", maximumAlertRulesPerQuoteEvent)
	}
	if len(projections) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit provider quote without active rules: %w", err)
		}
		return nil
	}
	hasPercentRules := false
	contexts := make([]alertworker.RuleEvaluationContext, 0, len(projections))
	for _, projection := range projections {
		rule, err := ruleFromProjection(projection, quote.AssetID, quote.QuoteCurrency)
		if err != nil {
			return fmt.Errorf("decode active alert rule projection: %w", err)
		}
		if rule.Type == appalert.PercentUp || rule.Type == appalert.PercentDown {
			hasPercentRules = true
		}
		state, err := queries.GetAlertRuleEvaluationState(ctx, alertdbgen.GetAlertRuleEvaluationStateParams{
			AlertRuleID: uuidValue(rule.ID), ProviderID: string(quote.ProviderID),
		})
		var stateRevision int64
		conditionActive := false
		var lastTriggeredAt *time.Time
		if err == nil {
			stateRevision = state.RuleRevision
			conditionActive = state.ConditionActive
			if state.LastTriggeredAt.Valid {
				lastTriggeredAt = timePointer(state.LastTriggeredAt.Time)
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read alert rule evaluation state: %w", err)
		}
		contexts = append(contexts, alertworker.RuleEvaluationContext{
			Rule: rule, ProviderID: quote.ProviderID, StateRevision: stateRevision,
			ConditionActive: conditionActive, LastTriggeredAt: lastTriggeredAt,
		})
	}
	if hasPercentRules && !referenceResolved {
		return alertworker.ErrReferenceLookupRequired
	}
	if evaluator == nil {
		return errors.New("alert rule evaluator is not configured")
	}
	evaluations, err := evaluator.EvaluateQuote(quote, identity.EventID, contexts, reference, identity.ProcessedAt)
	if err != nil {
		return fmt.Errorf("evaluate provider quote: %w", err)
	}
	for _, evaluation := range evaluations {
		if !evaluation.Evaluated {
			continue
		}
		var lastTriggeredAt pgtype.Timestamptz
		if evaluation.LastTriggeredAt != nil {
			lastTriggeredAt = timestampValue(*evaluation.LastTriggeredAt)
		}
		updated, err := queries.UpsertAlertRuleEvaluationState(ctx, alertdbgen.UpsertAlertRuleEvaluationStateParams{
			AlertRuleID: uuidValue(evaluation.RuleID), ProviderID: string(evaluation.ProviderID),
			RuleRevision: evaluation.RuleRevision, LastQuoteEventID: uuidValue(evaluation.LastQuoteEventID),
			LastQuoteEventTime: timestampValue(evaluation.LastQuoteEventTime), ConditionActive: evaluation.ConditionActive,
			LastTriggeredAt: lastTriggeredAt, UpdatedAt: timestampValue(identity.ProcessedAt),
		})
		if err != nil {
			return fmt.Errorf("persist alert rule condition state: %w", err)
		}
		if updated != 1 {
			return errors.New("alert rule condition state update was not applied")
		}
		if evaluation.Trigger != nil {
			if err := persistAlertTrigger(ctx, queries, *evaluation.Trigger); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit alert quote evaluation: %w", err)
	}
	return nil
}

func recordInboxEvent(ctx context.Context, queries *alertdbgen.Queries, identity alertworker.EventIdentity) (bool, error) {
	if identity.EventID == uuid.Nil || identity.Subject == "" || identity.ProcessedAt.IsZero() {
		return false, errors.New("alert worker inbox event identity is invalid")
	}
	rowsAffected, err := queries.RecordAlertWorkerEventInbox(ctx, alertdbgen.RecordAlertWorkerEventInboxParams{
		EventID: uuidValue(identity.EventID), Subject: identity.Subject,
		BodySha256: identity.BodySHA256[:], ProcessedAt: timestampValue(identity.ProcessedAt),
	})
	if err != nil {
		return false, fmt.Errorf("record alert worker inbox event: %w", err)
	}
	if rowsAffected == 1 {
		return true, nil
	}
	existing, err := queries.GetAlertWorkerEventInbox(ctx, uuidValue(identity.EventID))
	if err != nil {
		return false, fmt.Errorf("read duplicate alert worker inbox event: %w", err)
	}
	if existing.Subject != identity.Subject || !bytes.Equal(existing.BodySha256, identity.BodySHA256[:]) {
		return false, alertworker.ErrEventIdentityConflict
	}
	return false, nil
}

func ruleFromProjection(row alertdbgen.ListActiveAlertRuleProjectionsForAssetRow, assetID uuid.UUID, quoteCurrency string) (appalert.Rule, error) {
	ruleID, err := uuidValueFromDB(row.AlertRuleID)
	if err != nil {
		return appalert.Rule{}, errors.New("projected alert rule ID is invalid")
	}
	ownerID, err := uuidValueFromDB(row.OwnerID)
	if err != nil || ownerID == uuid.Nil {
		return appalert.Rule{}, errors.New("projected alert rule owner is invalid")
	}
	projectedAssetID, err := uuidValueFromDB(row.AssetID)
	if err != nil || projectedAssetID != assetID || !row.RuleType.Valid || !row.QuoteCurrency.Valid ||
		!row.CooldownSeconds.Valid || !row.CreatedAt.Valid || !row.UpdatedAt.Valid {
		return appalert.Rule{}, errors.New("projected alert rule fields are invalid")
	}
	ruleType := appalert.RuleType(row.RuleType.String)
	if !ruleType.Valid() || row.QuoteCurrency.String != quoteCurrency || row.Revision < 1 ||
		row.CooldownSeconds.Int32 < appalert.MinimumCooldownSeconds || row.CooldownSeconds.Int32 > appalert.MaximumCooldownSeconds ||
		row.UpdatedAt.Time.Before(row.CreatedAt.Time) {
		return appalert.Rule{}, errors.New("projected alert rule values are invalid")
	}
	threshold, err := market.ParseDecimal(row.Threshold)
	if err != nil {
		return appalert.Rule{}, errors.New("projected alert rule threshold is invalid")
	}
	return appalert.Rule{
		ID: ruleID, OwnerID: ownerID, AssetID: projectedAssetID, Type: ruleType, Threshold: string(threshold),
		QuoteCurrency: row.QuoteCurrency.String, CooldownSeconds: row.CooldownSeconds.Int32, Revision: row.Revision,
		CreatedAt: row.CreatedAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC(),
	}, nil
}

func persistAlertTrigger(ctx context.Context, queries *alertdbgen.Queries, trigger appalert.Trigger) error {
	percentChange, referenceClose := pgtype.Text{}, pgtype.Text{}
	referenceCloseTime, referenceProviderAssetID := pgtype.Timestamptz{}, pgtype.Text{}
	if trigger.PercentChange != "" {
		percentChange = textValue(trigger.PercentChange)
		referenceClose = textValue(trigger.ReferenceClose)
		referenceCloseTime = timestampValue(*trigger.ReferenceCloseTime)
		referenceProviderAssetID = textValue(trigger.ReferenceProviderAssetID)
	}
	rowsAffected, err := queries.InsertAlertTrigger(ctx, alertdbgen.InsertAlertTriggerParams{
		TriggerID: uuidValue(trigger.ID), NotificationID: uuidValue(trigger.NotificationID),
		AlertRuleID: uuidValue(trigger.AlertRuleID), OwnerID: uuidValue(trigger.OwnerID), AssetID: uuidValue(trigger.AssetID),
		RuleType: string(trigger.RuleType), RuleRevision: trigger.RuleRevision, QuoteCurrency: trigger.QuoteCurrency,
		ProviderID: trigger.ProviderID, QuoteEventID: uuidValue(trigger.QuoteEventID),
		ConditionWindowEventID: uuidValue(trigger.ConditionWindowEventID), Threshold: trigger.Threshold, Price: trigger.Price,
		PercentChange: percentChange, ReferenceClose: referenceClose, ReferenceCloseTime: referenceCloseTime,
		ReferenceProviderAssetID: referenceProviderAssetID,
		TriggeredAt:              timestampValue(trigger.TriggeredAt), DetectedAt: timestampValue(trigger.DetectedAt),
		CreatedAt: timestampValue(trigger.DetectedAt),
	})
	if err != nil {
		return fmt.Errorf("persist alert trigger: %w", err)
	}
	if rowsAffected == 0 {
		return nil
	}
	update := appalert.NotificationUpdate{
		ID: trigger.NotificationID, TriggerID: trigger.ID, AlertRuleID: trigger.AlertRuleID, OwnerID: trigger.OwnerID,
		Status: appalert.NotificationNotConfigured, Revision: 1, Attempts: 0,
		LastErrorCode: appalert.NotificationProviderNotConfigured, UpdatedAt: trigger.DetectedAt,
	}
	if err := queries.CreateAlertNotificationOutbox(ctx, alertdbgen.CreateAlertNotificationOutboxParams{
		NotificationID: uuidValue(update.ID), TriggerID: uuidValue(update.TriggerID), OwnerID: uuidValue(update.OwnerID),
		Status: string(update.Status), LastErrorCode: textValue(update.LastErrorCode),
		CreatedAt: timestampValue(update.UpdatedAt), UpdatedAt: timestampValue(update.UpdatedAt),
	}); err != nil {
		return fmt.Errorf("persist alert notification outbox: %w", err)
	}
	triggerEventID, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate alert trigger event ID: %w", err)
	}
	triggerEvent, err := appalert.NewTriggerOutboxEvent(triggerEventID, trigger)
	if err != nil {
		return fmt.Errorf("build alert trigger event: %w", err)
	}
	if err := insertWorkerOutboxEvent(ctx, queries, triggerEvent); err != nil {
		return err
	}
	notificationEventID, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate notification event ID: %w", err)
	}
	notificationEvent, err := appalert.NewNotificationUpdateOutboxEvent(notificationEventID, update)
	if err != nil {
		return fmt.Errorf("build notification delivery event: %w", err)
	}
	return insertWorkerOutboxEvent(ctx, queries, notificationEvent)
}

func insertWorkerOutboxEvent(ctx context.Context, queries *alertdbgen.Queries, event appalert.WorkerOutboxEvent) error {
	if err := event.Validate(); err != nil {
		return fmt.Errorf("validate Alert Worker outbox event: %w", err)
	}
	if err := queries.CreateAlertWorkerOutboxEvent(ctx, alertdbgen.CreateAlertWorkerOutboxEventParams{
		ID: uuidValue(event.ID), EventType: event.EventType, OccurredAt: timestampValue(event.OccurredAt),
		EventBody: event.Body, Traceparent: telemetry.TraceParent(ctx),
	}); err != nil {
		return fmt.Errorf("insert Alert Worker outbox event: %w", err)
	}
	return nil
}

func timePointer(value time.Time) *time.Time {
	cloned := value.UTC()
	return &cloned
}

func (r *Repository) CleanupEventInbox(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	if r == nil || r.queries == nil {
		return 0, errors.New("Alert Worker PostgreSQL repository is not initialized")
	}
	if ctx == nil || cutoff.IsZero() || batchSize < 1 || batchSize > 10000 {
		return 0, errors.New("Alert Worker inbox cleanup request is invalid")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin Alert Worker retention cleanup: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	queries := alertdbgen.New(tx)
	deletedInbox, err := queries.DeleteExpiredAlertWorkerInboxRows(ctx, alertdbgen.DeleteExpiredAlertWorkerInboxRowsParams{
		Cutoff: timestampValue(cutoff), BatchSize: int32(batchSize),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired Alert Worker inbox rows: %w", err)
	}
	deletedDeadLetters, err := queries.DeleteExpiredAlertWorkerDeadLetters(ctx, alertdbgen.DeleteExpiredAlertWorkerDeadLettersParams{
		Cutoff: timestampValue(cutoff), BatchSize: int32(batchSize),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired Alert Worker dead letters: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit Alert Worker retention cleanup: %w", err)
	}
	return deletedInbox + deletedDeadLetters, nil
}

func (r *Repository) ClaimPendingWorkerEvents(ctx context.Context, claimID uuid.UUID, now, leaseUntil time.Time, limit int) ([]appalert.WorkerOutboxEvent, error) {
	if r == nil || r.queries == nil {
		return nil, errors.New("Alert Worker PostgreSQL repository is not initialized")
	}
	if ctx == nil || claimID == uuid.Nil || now.IsZero() || !leaseUntil.After(now) || limit < 1 || limit > 100 {
		return nil, errors.New("Alert Worker outbox claim is invalid")
	}
	rows, err := r.queries.ClaimAlertWorkerOutboxEvents(ctx, alertdbgen.ClaimAlertWorkerOutboxEventsParams{
		LeaseToken: uuidValue(claimID), LeaseExpiresAt: timestampValue(leaseUntil),
		Now: timestampValue(now), BatchSize: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("claim Alert Worker outbox events: %w", err)
	}
	events := make([]appalert.WorkerOutboxEvent, 0, len(rows))
	for _, row := range rows {
		eventID, err := uuidValueFromDB(row.ID)
		if err != nil {
			return nil, fmt.Errorf("decode Alert Worker outbox event ID: %w", err)
		}
		if !row.OccurredAt.Valid || row.Attempts < 1 {
			return nil, errors.New("Alert Worker outbox event metadata is invalid")
		}
		events = append(events, appalert.WorkerOutboxEvent{
			ID: eventID, EventType: row.EventType, OccurredAt: row.OccurredAt.Time.UTC(),
			Body: append([]byte(nil), row.EventBody...), TraceParent: row.Traceparent, Attempts: row.Attempts,
		})
	}
	return events, nil
}

func (r *Repository) MarkWorkerEventPublished(ctx context.Context, eventID, claimID uuid.UUID, publishedAt time.Time) error {
	if r == nil || r.queries == nil {
		return errors.New("Alert Worker PostgreSQL repository is not initialized")
	}
	if ctx == nil || eventID == uuid.Nil || claimID == uuid.Nil || publishedAt.IsZero() {
		return errors.New("Alert Worker outbox acknowledgement is invalid")
	}
	rowsAffected, err := r.queries.MarkAlertWorkerOutboxEventPublished(ctx, alertdbgen.MarkAlertWorkerOutboxEventPublishedParams{
		PublishedAt: timestampValue(publishedAt), ID: uuidValue(eventID), LeaseToken: uuidValue(claimID),
	})
	if err != nil {
		return fmt.Errorf("mark Alert Worker outbox event published: %w", err)
	}
	if rowsAffected != 1 {
		return errors.New("Alert Worker outbox claim lease was lost")
	}
	return nil
}

func (r *Repository) ScheduleWorkerEventRetry(ctx context.Context, eventID, claimID uuid.UUID, nextAttemptAt time.Time) error {
	if r == nil || r.queries == nil {
		return errors.New("Alert Worker PostgreSQL repository is not initialized")
	}
	if ctx == nil || eventID == uuid.Nil || claimID == uuid.Nil || nextAttemptAt.IsZero() {
		return errors.New("Alert Worker outbox retry time is invalid")
	}
	rowsAffected, err := r.queries.ScheduleAlertWorkerOutboxEventRetry(ctx, alertdbgen.ScheduleAlertWorkerOutboxEventRetryParams{
		NextAttemptAt: timestampValue(nextAttemptAt), ID: uuidValue(eventID), LeaseToken: uuidValue(claimID),
	})
	if err != nil {
		return fmt.Errorf("schedule Alert Worker outbox retry: %w", err)
	}
	if rowsAffected != 1 {
		return errors.New("Alert Worker outbox claim lease was lost")
	}
	return nil
}

func uuidValue(value uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: [16]byte(value), Valid: true}
}

func uuidValueFromDB(value pgtype.UUID) (uuid.UUID, error) {
	if !value.Valid {
		return uuid.Nil, errors.New("database UUID is null")
	}
	return uuid.UUID(value.Bytes), nil
}

func timestampValue(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value.UTC(), Valid: true}
}

func textValue(value string) pgtype.Text {
	return pgtype.Text{String: value, Valid: true}
}

func intValue(value int32) pgtype.Int4 {
	return pgtype.Int4{Int32: value, Valid: true}
}
