package alertrepo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/dbgen"
	"github.com/goodaarzii/Chirypto/internal/platform/telemetry"
)

const (
	auditRuleCreated = "alert_rule_created"
	auditRuleUpdated = "alert_rule_updated"
	auditRuleDeleted = "alert_rule_deleted"
)

type Repository struct {
	pool    *pgxpool.Pool
	queries *dbgen.Queries
}

var _ appalert.Repository = (*Repository)(nil)
var _ appalert.RuleOutboxStore = (*Repository)(nil)
var _ appalert.HistoryProjectorStore = (*Repository)(nil)

func New(pool *pgxpool.Pool) (*Repository, error) {
	if pool == nil {
		return nil, errors.New("PostgreSQL pool is required")
	}
	return &Repository{pool: pool, queries: dbgen.New(pool)}, nil
}

func (r *Repository) List(ctx context.Context, ownerID uuid.UUID, limit, offset int32) ([]appalert.Rule, int64, error) {
	if r == nil || r.pool == nil {
		return nil, 0, errors.New("PostgreSQL alert repository is not initialized")
	}
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, 0, fmt.Errorf("begin alert rule listing: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	queries := dbgen.New(tx)
	count, err := queries.CountActiveAlertRulesForOwner(ctx, uuidValue(ownerID))
	if err != nil {
		return nil, 0, fmt.Errorf("count owner alert rules: %w", err)
	}
	rows, err := queries.ListActiveAlertRulesForOwner(ctx, dbgen.ListActiveAlertRulesForOwnerParams{
		OwnerID: uuidValue(ownerID), PageOffset: offset, PageSize: limit,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list owner alert rules: %w", err)
	}
	rules := make([]appalert.Rule, 0, len(rows))
	for _, row := range rows {
		rule, err := ruleFromDB(row.ID, row.OwnerID, row.AssetID, row.RuleType, row.Threshold, row.QuoteCurrency,
			row.CooldownSeconds, row.Revision, row.CreatedAt, row.UpdatedAt, ownerID)
		if err != nil {
			return nil, 0, fmt.Errorf("decode listed alert rule: %w", err)
		}
		rules = append(rules, rule)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, 0, fmt.Errorf("commit alert rule listing: %w", err)
	}
	return rules, count, nil
}

func (r *Repository) FindByIdempotencyKey(ctx context.Context, ownerID, idempotencyKey uuid.UUID, input appalert.RuleInput) (appalert.Rule, bool, error) {
	if r == nil || r.queries == nil {
		return appalert.Rule{}, false, errors.New("PostgreSQL alert repository is not initialized")
	}
	if ctx == nil || ownerID == uuid.Nil || idempotencyKey == uuid.Nil {
		return appalert.Rule{}, false, errors.New("alert idempotency lookup is invalid")
	}
	row, err := r.queries.GetAlertRuleByIdempotencyKey(ctx, dbgen.GetAlertRuleByIdempotencyKeyParams{
		OwnerID: uuidValue(ownerID), CreateIdempotencyKey: uuidValue(idempotencyKey),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return appalert.Rule{}, false, nil
	}
	if err != nil {
		return appalert.Rule{}, false, fmt.Errorf("look up owner alert idempotency key: %w", err)
	}
	requestHash := alertRequestHash(input)
	if !bytes.Equal(row.CreateRequestHash, requestHash[:]) {
		return appalert.Rule{}, false, appalert.ErrIdempotencyConflict
	}
	rule, err := ruleFromDB(row.ID, row.OwnerID, row.AssetID, row.RuleType, row.Threshold, row.QuoteCurrency,
		row.CooldownSeconds, row.Revision, row.CreatedAt, row.UpdatedAt, ownerID)
	if err != nil {
		return appalert.Rule{}, false, fmt.Errorf("decode idempotent alert rule: %w", err)
	}
	return rule, true, nil
}

func (r *Repository) Create(ctx context.Context, ownerID, idempotencyKey uuid.UUID, input appalert.RuleInput, now time.Time) (result appalert.Rule, resultErr error) {
	err := r.transact(ctx, "create alert rule", func(queries *dbgen.Queries) error {
		if err := lockOwner(ctx, queries, ownerID); err != nil {
			return err
		}
		requestHash := alertRequestHash(input)
		existing, err := queries.GetAlertRuleByIdempotencyKey(ctx, dbgen.GetAlertRuleByIdempotencyKeyParams{
			OwnerID: uuidValue(ownerID), CreateIdempotencyKey: uuidValue(idempotencyKey),
		})
		if err == nil {
			if !bytes.Equal(existing.CreateRequestHash, requestHash[:]) {
				return appalert.ErrIdempotencyConflict
			}
			result, err = ruleFromDB(existing.ID, existing.OwnerID, existing.AssetID, existing.RuleType, existing.Threshold,
				existing.QuoteCurrency, existing.CooldownSeconds, existing.Revision, existing.CreatedAt, existing.UpdatedAt, ownerID)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("look up alert create idempotency key: %w", err)
		}
		count, err := queries.CountActiveAlertRulesForOwner(ctx, uuidValue(ownerID))
		if err != nil {
			return fmt.Errorf("count owner alert rules: %w", err)
		}
		if count >= appalert.MaximumRulesPerUser {
			return appalert.ErrLimitReached
		}
		id, err := uuid.NewRandom()
		if err != nil {
			return fmt.Errorf("generate alert rule ID: %w", err)
		}
		row, err := queries.CreateAlertRule(ctx, dbgen.CreateAlertRuleParams{
			ID: uuidValue(id), OwnerID: uuidValue(ownerID), CreateIdempotencyKey: uuidValue(idempotencyKey),
			CreateRequestHash: requestHash[:], AssetID: uuidValue(input.AssetID),
			RuleType: string(input.Type), Threshold: input.Threshold, CooldownSeconds: input.CooldownSeconds,
			CreatedAt: timestampValue(now), UpdatedAt: timestampValue(now),
		})
		if err != nil {
			return fmt.Errorf("insert alert rule: %w", err)
		}
		result, err = ruleFromDB(row.ID, row.OwnerID, row.AssetID, row.RuleType, row.Threshold, row.QuoteCurrency,
			row.CooldownSeconds, row.Revision, row.CreatedAt, row.UpdatedAt, ownerID)
		if err != nil {
			return err
		}
		if err := recordAuditEvent(ctx, queries, ownerID, id, auditRuleCreated, now); err != nil {
			return err
		}
		return recordRuleUpsertedEvent(ctx, queries, result)
	})
	if err != nil {
		return appalert.Rule{}, err
	}
	return result, nil
}

func alertRequestHash(input appalert.RuleInput) [sha256.Size]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d",
		input.AssetID, input.Type, input.Threshold, input.CooldownSeconds)))
}

func (r *Repository) Update(ctx context.Context, ownerID, ruleID uuid.UUID, input appalert.RuleInput, now time.Time) (result appalert.Rule, changed bool, resultErr error) {
	err := r.transact(ctx, "update alert rule", func(queries *dbgen.Queries) error {
		if err := lockOwner(ctx, queries, ownerID); err != nil {
			return err
		}
		current, err := lockRule(ctx, queries, ownerID, ruleID)
		if err != nil {
			return err
		}
		result, err = ruleFromDB(current.ID, current.OwnerID, current.AssetID, current.RuleType, current.Threshold,
			current.QuoteCurrency, current.CooldownSeconds, current.Revision, current.CreatedAt, current.UpdatedAt, ownerID)
		if err != nil {
			return err
		}
		if result.Type == input.Type && result.Threshold == input.Threshold && result.CooldownSeconds == input.CooldownSeconds {
			return nil
		}
		row, err := queries.UpdateAlertRule(ctx, dbgen.UpdateAlertRuleParams{
			RuleType: string(input.Type), Threshold: input.Threshold, CooldownSeconds: input.CooldownSeconds,
			UpdatedAt: timestampValue(now), AlertRuleID: uuidValue(ruleID), OwnerID: uuidValue(ownerID),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return appalert.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("update alert rule: %w", err)
		}
		result, err = ruleFromDB(row.ID, row.OwnerID, row.AssetID, row.RuleType, row.Threshold, row.QuoteCurrency,
			row.CooldownSeconds, row.Revision, row.CreatedAt, row.UpdatedAt, ownerID)
		if err != nil {
			return err
		}
		if err := recordAuditEvent(ctx, queries, ownerID, ruleID, auditRuleUpdated, now); err != nil {
			return err
		}
		if err := recordRuleUpsertedEvent(ctx, queries, result); err != nil {
			return err
		}
		changed = true
		return nil
	})
	if err != nil {
		return appalert.Rule{}, false, err
	}
	return result, changed, nil
}

func (r *Repository) Delete(ctx context.Context, ownerID, ruleID uuid.UUID, now time.Time) (deleted bool, resultErr error) {
	err := r.transact(ctx, "delete alert rule", func(queries *dbgen.Queries) error {
		if err := lockOwner(ctx, queries, ownerID); err != nil {
			return err
		}
		if _, err := lockRule(ctx, queries, ownerID, ruleID); err != nil {
			return err
		}
		row, err := queries.SoftDeleteAlertRule(ctx, dbgen.SoftDeleteAlertRuleParams{
			DeletedAt: timestampValue(now), AlertRuleID: uuidValue(ruleID), OwnerID: uuidValue(ownerID),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return appalert.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("soft-delete alert rule: %w", err)
		}
		deletedRule, err := ruleFromDB(row.ID, row.OwnerID, row.AssetID, row.RuleType, row.Threshold, row.QuoteCurrency,
			row.CooldownSeconds, row.Revision, row.CreatedAt, row.UpdatedAt, ownerID)
		if err != nil {
			return err
		}
		if err := recordAuditEvent(ctx, queries, ownerID, ruleID, auditRuleDeleted, now); err != nil {
			return err
		}
		if err := recordRuleDeletedEvent(ctx, queries, deletedRule); err != nil {
			return err
		}
		deleted = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return deleted, nil
}

func (r *Repository) ApplyWorkerEvent(ctx context.Context, event appalert.AlertWorkerEvent, bodyHash [32]byte, processedAt time.Time) error {
	if r == nil || r.pool == nil {
		return errors.New("PostgreSQL alert repository is not initialized")
	}
	if ctx == nil || event.EventID == uuid.Nil || processedAt.IsZero() {
		return errors.New("alert history event identity is invalid")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin alert history projection transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	queries := dbgen.New(tx)
	inserted, err := recordAlertHistoryInbox(ctx, queries, event, bodyHash, processedAt)
	if err != nil {
		return err
	}
	if !inserted {
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit duplicate alert history event: %w", err)
		}
		return nil
	}
	switch {
	case event.EventType == appalert.TriggerEventType && event.Trigger != nil:
		projectedAt := processedAt
		if projectedAt.Before(event.OccurredAt) {
			projectedAt = event.OccurredAt
		}
		projected, err := projectAlertTrigger(ctx, queries, *event.Trigger, projectedAt)
		if err != nil {
			return err
		}
		if !projected {
			if err := tx.Commit(ctx); err != nil {
				return fmt.Errorf("commit ignored alert trigger event: %w", err)
			}
			return nil
		}
		update := appalert.NotificationUpdate{
			ID: event.Trigger.NotificationID, TriggerID: event.Trigger.ID, AlertRuleID: event.Trigger.AlertRuleID,
			OwnerID: event.Trigger.OwnerID, Status: appalert.NotificationNotConfigured, Revision: 1,
			Attempts: 0, LastErrorCode: appalert.NotificationProviderNotConfigured, UpdatedAt: event.Trigger.DetectedAt,
		}
		if err := projectAlertNotification(ctx, queries, update); err != nil {
			return err
		}
	case event.EventType == appalert.NotificationDeliveryEventType && event.Notification != nil:
		if err := projectAlertNotification(ctx, queries, *event.Notification); err != nil {
			return err
		}
	default:
		return errors.New("alert history event payload does not match its type")
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit alert history projection transaction: %w", err)
	}
	return nil
}

func (r *Repository) ListTriggerHistory(ctx context.Context, ownerID, ruleID uuid.UUID, limit, offset int32) ([]appalert.TriggerHistoryEntry, int64, error) {
	if r == nil || r.pool == nil {
		return nil, 0, errors.New("PostgreSQL alert repository is not initialized")
	}
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, 0, fmt.Errorf("begin alert history listing: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	queries := dbgen.New(tx)
	owned, err := queries.HasAlertRuleForOwner(ctx, dbgen.HasAlertRuleForOwnerParams{
		AlertRuleID: uuidValue(ruleID), OwnerID: uuidValue(ownerID),
	})
	if err != nil {
		return nil, 0, fmt.Errorf("verify alert history ownership: %w", err)
	}
	if !owned {
		return nil, 0, appalert.ErrNotFound
	}
	total, err := queries.CountAlertTriggerHistoryForOwner(ctx, dbgen.CountAlertTriggerHistoryForOwnerParams{
		OwnerID: uuidValue(ownerID), AlertRuleID: uuidValue(ruleID),
	})
	if err != nil {
		return nil, 0, fmt.Errorf("count alert trigger history: %w", err)
	}
	rows, err := queries.ListAlertTriggerHistoryForOwner(ctx, dbgen.ListAlertTriggerHistoryForOwnerParams{
		OwnerID: uuidValue(ownerID), AlertRuleID: uuidValue(ruleID), PageOffset: offset, PageSize: limit,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("list alert trigger history: %w", err)
	}
	entries := make([]appalert.TriggerHistoryEntry, 0, len(rows))
	for _, row := range rows {
		entry, err := triggerHistoryEntryFromDB(row, ownerID, ruleID)
		if err != nil {
			return nil, 0, fmt.Errorf("decode alert trigger history: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, 0, fmt.Errorf("commit alert history listing: %w", err)
	}
	return entries, total, nil
}

func recordAlertHistoryInbox(ctx context.Context, queries *dbgen.Queries, event appalert.AlertWorkerEvent, bodyHash [32]byte, processedAt time.Time) (bool, error) {
	rowsAffected, err := queries.RecordAlertHistoryEventInbox(ctx, dbgen.RecordAlertHistoryEventInboxParams{
		EventID: uuidValue(event.EventID), Subject: event.EventType, BodySha256: bodyHash[:], ProcessedAt: timestampValue(processedAt),
	})
	if err != nil {
		return false, fmt.Errorf("record alert history event inbox: %w", err)
	}
	if rowsAffected == 1 {
		return true, nil
	}
	row, err := queries.GetAlertHistoryEventInbox(ctx, uuidValue(event.EventID))
	if err != nil {
		return false, fmt.Errorf("read duplicate alert history event inbox: %w", err)
	}
	if row.Subject != event.EventType || !bytes.Equal(row.BodySha256, bodyHash[:]) {
		return false, appalert.ErrEventIdentityConflict
	}
	return false, nil
}

func projectAlertTrigger(ctx context.Context, queries *dbgen.Queries, trigger appalert.Trigger, projectedAt time.Time) (bool, error) {
	percentChange, referenceClose := pgtype.Text{}, pgtype.Text{}
	referenceCloseTime, referenceProviderAssetID := pgtype.Timestamptz{}, pgtype.Text{}
	if trigger.PercentChange != "" {
		percentChange = textValue(trigger.PercentChange)
		referenceClose = textValue(trigger.ReferenceClose)
		referenceCloseTime = timestampValue(*trigger.ReferenceCloseTime)
		referenceProviderAssetID = textValue(trigger.ReferenceProviderAssetID)
	}
	rowsAffected, err := queries.ProjectAlertTrigger(ctx, dbgen.ProjectAlertTriggerParams{
		TriggerID: uuidValue(trigger.ID), NotificationID: uuidValue(trigger.NotificationID),
		AlertRuleID: uuidValue(trigger.AlertRuleID), OwnerID: uuidValue(trigger.OwnerID), AssetID: uuidValue(trigger.AssetID),
		RuleType: string(trigger.RuleType), RuleRevision: trigger.RuleRevision, QuoteCurrency: trigger.QuoteCurrency,
		ProviderID: trigger.ProviderID, QuoteEventID: uuidValue(trigger.QuoteEventID),
		ConditionWindowEventID: uuidValue(trigger.ConditionWindowEventID), Threshold: trigger.Threshold, Price: trigger.Price,
		PercentChange: percentChange, ReferenceClose: referenceClose, ReferenceCloseTime: referenceCloseTime,
		ReferenceProviderAssetID: referenceProviderAssetID, TriggeredAt: timestampValue(trigger.TriggeredAt),
		DetectedAt: timestampValue(trigger.DetectedAt), ProjectedAt: timestampValue(projectedAt),
	})
	if err != nil {
		return false, fmt.Errorf("project alert trigger: %w", err)
	}
	if rowsAffected == 1 {
		return true, nil
	}
	owned, err := queries.HasAlertRuleForOwner(ctx, dbgen.HasAlertRuleForOwnerParams{
		AlertRuleID: uuidValue(trigger.AlertRuleID), OwnerID: uuidValue(trigger.OwnerID),
	})
	if err != nil {
		return false, fmt.Errorf("verify trigger alert owner: %w", err)
	}
	if !owned {
		return false, nil
	}
	existing, err := queries.GetAlertTriggerProjection(ctx, uuidValue(trigger.ID))
	if err == nil {
		if !triggerProjectionMatches(existing, trigger) {
			return false, appalert.ErrEventIdentityConflict
		}
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read existing alert trigger projection: %w", err)
	}
	existingWindow, err := queries.GetAlertTriggerProjectionForWindow(ctx, dbgen.GetAlertTriggerProjectionForWindowParams{
		AlertRuleID: uuidValue(trigger.AlertRuleID), ProviderID: trigger.ProviderID,
		ConditionWindowEventID: uuidValue(trigger.ConditionWindowEventID),
	})
	if err == nil {
		existingID, uuidErr := uuidValueFromDB(existingWindow.TriggerID)
		if uuidErr != nil || existingID != trigger.ID {
			return false, appalert.ErrEventIdentityConflict
		}
		return true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("read existing alert trigger condition window: %w", err)
	}
	return false, errors.New("alert trigger projection was not inserted")
}

func triggerProjectionMatches(row dbgen.GetAlertTriggerProjectionRow, trigger appalert.Trigger) bool {
	triggerID, triggerErr := uuidValueFromDB(row.TriggerID)
	notificationID, notificationErr := uuidValueFromDB(row.NotificationID)
	alertRuleID, ruleErr := uuidValueFromDB(row.AlertRuleID)
	ownerID, ownerErr := uuidValueFromDB(row.OwnerID)
	quoteEventID, quoteErr := uuidValueFromDB(row.QuoteEventID)
	windowEventID, windowErr := uuidValueFromDB(row.ConditionWindowEventID)
	return triggerErr == nil && notificationErr == nil && ruleErr == nil && ownerErr == nil && quoteErr == nil && windowErr == nil &&
		triggerID == trigger.ID && notificationID == trigger.NotificationID && alertRuleID == trigger.AlertRuleID &&
		ownerID == trigger.OwnerID && quoteEventID == trigger.QuoteEventID && windowEventID == trigger.ConditionWindowEventID
}

func projectAlertNotification(ctx context.Context, queries *dbgen.Queries, update appalert.NotificationUpdate) error {
	lastAttemptAt := pgtype.Timestamptz{}
	if update.LastAttemptAt != nil {
		lastAttemptAt = timestampValue(*update.LastAttemptAt)
	}
	lastErrorCode := pgtype.Text{}
	if update.LastErrorCode != "" {
		lastErrorCode = textValue(update.LastErrorCode)
	}
	rowsAffected, err := queries.ProjectAlertNotification(ctx, dbgen.ProjectAlertNotificationParams{
		NotificationID: uuidValue(update.ID), TriggerID: uuidValue(update.TriggerID), OwnerID: uuidValue(update.OwnerID),
		Status: string(update.Status), Revision: update.Revision, Attempts: update.Attempts,
		LastAttemptAt: lastAttemptAt, LastErrorCode: lastErrorCode, UpdatedAt: timestampValue(update.UpdatedAt),
		AlertRuleID: uuidValue(update.AlertRuleID),
	})
	if err != nil {
		return fmt.Errorf("project alert notification status: %w", err)
	}
	if rowsAffected == 1 {
		return nil
	}
	owned, err := queries.HasAlertRuleForOwner(ctx, dbgen.HasAlertRuleForOwnerParams{
		AlertRuleID: uuidValue(update.AlertRuleID), OwnerID: uuidValue(update.OwnerID),
	})
	if err != nil {
		return fmt.Errorf("verify notification alert owner: %w", err)
	}
	if !owned {
		return nil
	}
	current, err := queries.GetAlertNotificationProjection(ctx, uuidValue(update.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("alert notification projection was not inserted")
	}
	if err != nil {
		return fmt.Errorf("read alert notification projection: %w", err)
	}
	currentOwner, ownerErr := uuidValueFromDB(current.OwnerID)
	currentTrigger, triggerErr := uuidValueFromDB(current.TriggerID)
	if ownerErr != nil || triggerErr != nil || currentOwner != update.OwnerID || currentTrigger != update.TriggerID {
		return appalert.ErrEventIdentityConflict
	}
	if current.Revision > update.Revision {
		return nil
	}
	if current.Revision == update.Revision && current.Status == string(update.Status) && current.Attempts == update.Attempts &&
		current.LastErrorCode.String == update.LastErrorCode && current.UpdatedAt.Valid && current.UpdatedAt.Time.Equal(update.UpdatedAt) {
		return nil
	}
	return appalert.ErrEventIdentityConflict
}

func triggerHistoryEntryFromDB(row dbgen.ListAlertTriggerHistoryForOwnerRow, expectedOwner, expectedRule uuid.UUID) (appalert.TriggerHistoryEntry, error) {
	triggerID, err := uuidValueFromDB(row.TriggerID)
	if err != nil {
		return appalert.TriggerHistoryEntry{}, err
	}
	notificationID, err := uuidValueFromDB(row.NotificationID)
	if err != nil {
		return appalert.TriggerHistoryEntry{}, err
	}
	alertRuleID, err := uuidValueFromDB(row.AlertRuleID)
	if err != nil || alertRuleID != expectedRule {
		return appalert.TriggerHistoryEntry{}, errors.New("alert history rule ownership is invalid")
	}
	ownerID, err := uuidValueFromDB(row.OwnerID)
	if err != nil || ownerID != expectedOwner {
		return appalert.TriggerHistoryEntry{}, errors.New("alert history owner is invalid")
	}
	assetID, err := uuidValueFromDB(row.AssetID)
	if err != nil {
		return appalert.TriggerHistoryEntry{}, err
	}
	quoteEventID, err := uuidValueFromDB(row.QuoteEventID)
	if err != nil {
		return appalert.TriggerHistoryEntry{}, err
	}
	ruleType := appalert.RuleType(row.RuleType)
	if !ruleType.Valid() || row.QuoteCurrency != market.QuoteCurrencyUSD || !row.TriggeredAt.Valid || !row.DetectedAt.Valid ||
		!row.NotificationUpdatedAt.Valid || row.RuleRevision < 1 || row.NotificationRevision < 1 || row.NotificationAttempts < 0 ||
		!market.ProviderID(row.ProviderID).Valid() {
		return appalert.TriggerHistoryEntry{}, errors.New("alert history fields are invalid")
	}
	threshold, err := market.ParseDecimal(row.Threshold)
	if err != nil {
		return appalert.TriggerHistoryEntry{}, errors.New("alert history threshold is invalid")
	}
	price, err := market.ParseDecimal(row.Price)
	if err != nil {
		return appalert.TriggerHistoryEntry{}, errors.New("alert history quote price is invalid")
	}
	trigger := appalert.Trigger{
		ID: triggerID, NotificationID: notificationID, AlertRuleID: alertRuleID, OwnerID: ownerID, AssetID: assetID,
		RuleType: ruleType, RuleRevision: row.RuleRevision, QuoteCurrency: row.QuoteCurrency, ProviderID: row.ProviderID,
		QuoteEventID: quoteEventID, ConditionWindowEventID: quoteEventID, Threshold: string(threshold), Price: string(price),
		TriggeredAt: row.TriggeredAt.Time.UTC(), DetectedAt: row.DetectedAt.Time.UTC(),
	}
	percentChange, err := sqlString(row.PercentChange)
	if err != nil {
		return appalert.TriggerHistoryEntry{}, fmt.Errorf("decode alert history percentage: %w", err)
	}
	referenceCloseValue, err := sqlString(row.ReferenceClose)
	if err != nil {
		return appalert.TriggerHistoryEntry{}, fmt.Errorf("decode alert history reference close: %w", err)
	}
	if percentChange != "" {
		change, err := market.ParseDecimal(percentChange)
		if err != nil || !row.ReferenceCloseTime.Valid || !row.ReferenceProviderAssetID.Valid {
			return appalert.TriggerHistoryEntry{}, errors.New("alert history percentage reference is invalid")
		}
		referenceClose, err := market.ParseDecimal(referenceCloseValue)
		if err != nil {
			return appalert.TriggerHistoryEntry{}, errors.New("alert history reference close is invalid")
		}
		trigger.PercentChange = string(change)
		trigger.ReferenceClose = string(referenceClose)
		trigger.ReferenceCloseTime = timePointer(row.ReferenceCloseTime.Time)
		trigger.ReferenceProviderAssetID = row.ReferenceProviderAssetID.String
	}
	var lastAttemptAt *time.Time
	if row.LastAttemptAt.Valid {
		lastAttemptAt = timePointer(row.LastAttemptAt.Time)
	}
	return appalert.TriggerHistoryEntry{
		Trigger: trigger,
		Notification: appalert.NotificationUpdate{
			ID: notificationID, TriggerID: triggerID, AlertRuleID: alertRuleID, OwnerID: ownerID,
			Status: appalert.NotificationStatus(row.NotificationStatus), Revision: row.NotificationRevision,
			Attempts: row.NotificationAttempts, LastAttemptAt: lastAttemptAt,
			LastErrorCode: row.LastErrorCode.String, UpdatedAt: row.NotificationUpdatedAt.Time.UTC(),
		},
	}, nil
}

func sqlString(value any) (string, error) {
	switch decoded := value.(type) {
	case nil:
		return "", nil
	case string:
		return decoded, nil
	case []byte:
		return string(decoded), nil
	default:
		return "", fmt.Errorf("unexpected SQL string value type %T", value)
	}
}

func timePointer(value time.Time) *time.Time {
	cloned := value.UTC()
	return &cloned
}

func (r *Repository) transact(ctx context.Context, operation string, apply func(*dbgen.Queries) error) error {
	if r == nil || r.pool == nil {
		return errors.New("PostgreSQL alert repository is not initialized")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin %s transaction: %w", operation, err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if err := apply(dbgen.New(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit %s transaction: %w", operation, err)
	}
	return nil
}

func lockOwner(ctx context.Context, queries *dbgen.Queries, ownerID uuid.UUID) error {
	if _, err := queries.LockActiveAlertOwner(ctx, uuidValue(ownerID)); errors.Is(err, pgx.ErrNoRows) {
		return appalert.ErrNotFound
	} else if err != nil {
		return fmt.Errorf("lock alert rule owner: %w", err)
	}
	return nil
}

func lockRule(ctx context.Context, queries *dbgen.Queries, ownerID, ruleID uuid.UUID) (dbgen.GetActiveAlertRuleForOwnerRow, error) {
	row, err := queries.GetActiveAlertRuleForOwner(ctx, dbgen.GetActiveAlertRuleForOwnerParams{
		AlertRuleID: uuidValue(ruleID), OwnerID: uuidValue(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.GetActiveAlertRuleForOwnerRow{}, appalert.ErrNotFound
	}
	if err != nil {
		return dbgen.GetActiveAlertRuleForOwnerRow{}, fmt.Errorf("lock owner alert rule: %w", err)
	}
	return row, nil
}

func recordAuditEvent(ctx context.Context, queries *dbgen.Queries, ownerID, ruleID uuid.UUID, eventType string, occurredAt time.Time) error {
	eventID, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate alert rule audit event ID: %w", err)
	}
	if err := queries.RecordAlertRuleAuditEvent(ctx, dbgen.RecordAlertRuleAuditEventParams{
		ID: uuidValue(eventID), OwnerID: uuidValue(ownerID), AlertRuleID: uuidValue(ruleID),
		EventType: eventType, OccurredAt: timestampValue(occurredAt),
	}); err != nil {
		return fmt.Errorf("insert alert rule audit event: %w", err)
	}
	return nil
}

func recordRuleUpsertedEvent(ctx context.Context, queries *dbgen.Queries, rule appalert.Rule) error {
	eventID, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate alert rule outbox event ID: %w", err)
	}
	event, err := appalert.NewRuleUpsertedEvent(eventID, rule)
	if err != nil {
		return fmt.Errorf("build alert rule upsert event: %w", err)
	}
	return insertRuleOutboxEvent(ctx, queries, event)
}

func recordRuleDeletedEvent(ctx context.Context, queries *dbgen.Queries, rule appalert.Rule) error {
	eventID, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate alert rule outbox event ID: %w", err)
	}
	event, err := appalert.NewRuleDeletedEvent(eventID, rule, rule.UpdatedAt)
	if err != nil {
		return fmt.Errorf("build alert rule deletion event: %w", err)
	}
	return insertRuleOutboxEvent(ctx, queries, event)
}

func insertRuleOutboxEvent(ctx context.Context, queries *dbgen.Queries, event appalert.RuleOutboxEvent) error {
	if err := event.Validate(); err != nil {
		return fmt.Errorf("validate alert rule outbox event: %w", err)
	}
	if err := queries.CreateAlertRuleOutboxEvent(ctx, dbgen.CreateAlertRuleOutboxEventParams{
		ID: uuidValue(event.ID), EventType: event.EventType, OccurredAt: timestampValue(event.OccurredAt),
		EventBody: event.Body, Traceparent: telemetry.TraceParent(ctx),
	}); err != nil {
		return fmt.Errorf("insert alert rule outbox event: %w", err)
	}
	return nil
}

func (r *Repository) ClaimPendingRuleEvents(ctx context.Context, claimID uuid.UUID, now, leaseUntil time.Time, limit int) ([]appalert.RuleOutboxEvent, error) {
	if r == nil || r.queries == nil {
		return nil, errors.New("PostgreSQL alert repository is not initialized")
	}
	if ctx == nil || claimID == uuid.Nil || now.IsZero() || !leaseUntil.After(now) || limit <= 0 || limit > 100 {
		return nil, errors.New("alert rule outbox claim is invalid")
	}
	rows, err := r.queries.ClaimAlertRuleOutboxEvents(ctx, dbgen.ClaimAlertRuleOutboxEventsParams{
		LeaseToken: uuidValue(claimID), LeaseExpiresAt: timestampValue(leaseUntil),
		Now: timestampValue(now), BatchSize: int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("claim pending alert rule events: %w", err)
	}
	events := make([]appalert.RuleOutboxEvent, 0, len(rows))
	for _, row := range rows {
		eventID, err := uuidValueFromDB(row.ID)
		if err != nil {
			return nil, fmt.Errorf("decode claimed alert rule event ID: %w", err)
		}
		if !row.OccurredAt.Valid || row.Attempts < 1 {
			return nil, errors.New("claimed alert rule event metadata is invalid")
		}
		events = append(events, appalert.RuleOutboxEvent{
			ID: eventID, EventType: row.EventType, OccurredAt: row.OccurredAt.Time.UTC(),
			Body: append([]byte(nil), row.EventBody...), TraceParent: row.Traceparent, Attempts: row.Attempts,
		})
	}
	return events, nil
}

func (r *Repository) MarkRuleEventPublished(ctx context.Context, eventID, claimID uuid.UUID, publishedAt time.Time) error {
	if r == nil || r.queries == nil {
		return errors.New("PostgreSQL alert repository is not initialized")
	}
	if ctx == nil || eventID == uuid.Nil || claimID == uuid.Nil || publishedAt.IsZero() {
		return errors.New("alert rule outbox published acknowledgement is invalid")
	}
	rowsAffected, err := r.queries.MarkAlertRuleOutboxEventPublished(ctx, dbgen.MarkAlertRuleOutboxEventPublishedParams{
		PublishedAt: timestampValue(publishedAt), ID: uuidValue(eventID), LeaseToken: uuidValue(claimID),
	})
	if err != nil {
		return fmt.Errorf("mark alert rule event published: %w", err)
	}
	if rowsAffected != 1 {
		return errors.New("alert rule outbox claim lease was lost")
	}
	return nil
}

func (r *Repository) ScheduleRuleEventRetry(ctx context.Context, eventID, claimID uuid.UUID, nextAttemptAt time.Time) error {
	if r == nil || r.queries == nil {
		return errors.New("PostgreSQL alert repository is not initialized")
	}
	if ctx == nil || eventID == uuid.Nil || claimID == uuid.Nil || nextAttemptAt.IsZero() {
		return errors.New("alert rule retry schedule is invalid")
	}
	rowsAffected, err := r.queries.ScheduleAlertRuleOutboxEventRetry(ctx, dbgen.ScheduleAlertRuleOutboxEventRetryParams{
		NextAttemptAt: timestampValue(nextAttemptAt), ID: uuidValue(eventID), LeaseToken: uuidValue(claimID),
	})
	if err != nil {
		return fmt.Errorf("schedule alert rule event retry: %w", err)
	}
	if rowsAffected != 1 {
		return errors.New("alert rule outbox claim lease was lost")
	}
	return nil
}

func ruleFromDB(idValue, ownerValue, assetValue pgtype.UUID, ruleType, threshold, quoteCurrency string,
	cooldownSeconds int32, revision int64, createdAt, updatedAt pgtype.Timestamptz, expectedOwner uuid.UUID) (appalert.Rule, error) {
	id, err := uuidValueFromDB(idValue)
	if err != nil {
		return appalert.Rule{}, fmt.Errorf("decode alert rule ID: %w", err)
	}
	ownerID, err := uuidValueFromDB(ownerValue)
	if err != nil || ownerID != expectedOwner {
		return appalert.Rule{}, errors.New("database alert rule owner is invalid")
	}
	assetID, err := uuidValueFromDB(assetValue)
	if err != nil {
		return appalert.Rule{}, fmt.Errorf("decode alert asset ID: %w", err)
	}
	parsedThreshold, err := market.ParseDecimal(threshold)
	value, ok := new(big.Rat).SetString(string(parsedThreshold))
	if err != nil || !ok || value.Sign() <= 0 {
		return appalert.Rule{}, errors.New("database alert threshold is invalid")
	}
	typeValue := appalert.RuleType(ruleType)
	if !typeValue.Valid() || quoteCurrency != "USD" || cooldownSeconds < appalert.MinimumCooldownSeconds ||
		cooldownSeconds > appalert.MaximumCooldownSeconds || revision < 1 {
		return appalert.Rule{}, errors.New("database alert rule fields are invalid")
	}
	if !createdAt.Valid || !updatedAt.Valid || updatedAt.Time.Before(createdAt.Time) {
		return appalert.Rule{}, errors.New("database alert rule timestamps are invalid")
	}
	return appalert.Rule{
		ID: id, OwnerID: ownerID, AssetID: assetID, Type: typeValue, Threshold: string(parsedThreshold),
		QuoteCurrency: quoteCurrency, CooldownSeconds: cooldownSeconds, Revision: revision,
		CreatedAt: createdAt.Time.UTC(), UpdatedAt: updatedAt.Time.UTC(),
	}, nil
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
