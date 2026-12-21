package alertrepo

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
)

func TestAlertRepositoryEnforcesOwnershipLimitAndAuditsChanges(t *testing.T) {
	connectionURL := os.Getenv("CHIRYPTO_TEST_DATABASE_URL")
	if connectionURL == "" {
		t.Skip("set CHIRYPTO_TEST_DATABASE_URL to a disposable migrated app_db to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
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
	if err := pool.QueryRow(ctx, `SELECT to_regclass('users') IS NOT NULL AND to_regclass('alert_rules') IS NOT NULL AND to_regclass('alert_rule_audit_events') IS NOT NULL`).Scan(&schemaReady); err != nil {
		t.Fatalf("check alert schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("alert schema is missing; apply app_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create repository: %v", err)
	}
	ownerID := createAlertIntegrationUser(t, ctx, pool)
	otherOwnerID := createAlertIntegrationUser(t, ctx, pool)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []uuid.UUID{ownerID, otherOwnerID}); err != nil {
			t.Errorf("delete integration users: %v", err)
		}
	})

	idempotencyKey := uuid.New()
	idempotentInput := appalert.RuleInput{
		AssetID: uuid.New(), Type: appalert.PriceAbove, Threshold: "15.25",
		CooldownSeconds: appalert.DefaultCooldownSeconds,
	}
	first, err := repository.Create(ctx, otherOwnerID, idempotencyKey, idempotentInput, time.Now().UTC())
	if err != nil {
		t.Fatalf("create idempotent alert: %v", err)
	}
	lookup, found, err := repository.FindByIdempotencyKey(ctx, otherOwnerID, idempotencyKey, idempotentInput)
	if err != nil || !found || lookup.ID != first.ID {
		t.Fatalf("find idempotent rule=%+v found=%t error=%v", lookup, found, err)
	}
	if _, found, err := repository.FindByIdempotencyKey(ctx, otherOwnerID, idempotencyKey, appalert.RuleInput{
		AssetID: idempotentInput.AssetID, Type: idempotentInput.Type, Threshold: "16.25", CooldownSeconds: idempotentInput.CooldownSeconds,
	}); !errors.Is(err, appalert.ErrIdempotencyConflict) || found {
		t.Fatalf("conflicting idempotency lookup found=%t error=%v", found, err)
	}
	retry, err := repository.Create(ctx, otherOwnerID, idempotencyKey, idempotentInput, time.Now().UTC())
	if err != nil || retry.ID != first.ID {
		t.Fatalf("idempotent retry rule=%+v error=%v; first=%+v", retry, err, first)
	}
	changedInput := idempotentInput
	changedInput.Threshold = "16.25"
	if _, err := repository.Create(ctx, otherOwnerID, idempotencyKey, changedInput, time.Now().UTC()); !errors.Is(err, appalert.ErrIdempotencyConflict) {
		t.Fatalf("idempotency key reused for different input error=%v, want conflict", err)
	}
	_, otherOwnerCount, err := repository.List(ctx, otherOwnerID, appalert.MaximumPageSize, 0)
	if err != nil || otherOwnerCount != 1 {
		t.Fatalf("other-owner rule count=%d error=%v, want one", otherOwnerCount, err)
	}

	const createAttempts = appalert.MaximumRulesPerUser + 5
	start := make(chan struct{})
	results := make(chan error, createAttempts)
	var workers sync.WaitGroup
	for i := 0; i < createAttempts; i++ {
		workers.Add(1)
		go func(index int) {
			defer workers.Done()
			<-start
			_, err := repository.Create(ctx, ownerID, uuid.New(), appalert.RuleInput{
				AssetID: uuid.New(), Type: appalert.PriceAbove, Threshold: fmt.Sprintf("%d.25", index+1),
				CooldownSeconds: appalert.DefaultCooldownSeconds,
			}, time.Now().UTC())
			results <- err
		}(i)
	}
	close(start)
	workers.Wait()
	close(results)
	succeeded, limited := 0, 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, appalert.ErrLimitReached):
			limited++
		default:
			t.Errorf("concurrent alert create error: %v", err)
		}
	}
	if succeeded != appalert.MaximumRulesPerUser || limited != createAttempts-appalert.MaximumRulesPerUser {
		t.Fatalf("concurrent create results: succeeded=%d limited=%d", succeeded, limited)
	}
	rules, total, err := repository.List(ctx, ownerID, appalert.MaximumPageSize, 0)
	if err != nil || len(rules) != appalert.MaximumRulesPerUser || total != appalert.MaximumRulesPerUser {
		t.Fatalf("owner rule page count=%d total=%d error=%v", len(rules), total, err)
	}
	ruleID := rules[0].ID
	if _, _, err := repository.Update(ctx, otherOwnerID, ruleID, appalert.RuleInput{
		Type: appalert.PriceBelow, Threshold: "2", CooldownSeconds: appalert.DefaultCooldownSeconds,
	}, time.Now().UTC()); !errors.Is(err, appalert.ErrNotFound) {
		t.Fatalf("cross-owner update error=%v, want ErrNotFound", err)
	}
	if _, err := repository.Delete(ctx, otherOwnerID, ruleID, time.Now().UTC()); !errors.Is(err, appalert.ErrNotFound) {
		t.Fatalf("cross-owner delete error=%v, want ErrNotFound", err)
	}
	unchanged, changed, err := repository.Update(ctx, ownerID, ruleID, appalert.RuleInput{
		Type: rules[0].Type, Threshold: rules[0].Threshold, CooldownSeconds: rules[0].CooldownSeconds,
	}, time.Now().UTC())
	if err != nil || changed || unchanged.Revision != rules[0].Revision {
		t.Fatalf("unchanged rule=%+v changed=%t error=%v", unchanged, changed, err)
	}
	updated, changed, err := repository.Update(ctx, ownerID, ruleID, appalert.RuleInput{
		Type: appalert.PriceBelow, Threshold: "987.654", CooldownSeconds: 600,
	}, time.Now().UTC())
	if err != nil || !changed || updated.Revision != rules[0].Revision+1 || updated.Threshold != "987.654" {
		t.Fatalf("updated rule=%+v changed=%t error=%v", updated, changed, err)
	}
	if deleted, err := repository.Delete(ctx, ownerID, ruleID, time.Now().UTC()); err != nil || !deleted {
		t.Fatalf("delete changed=%t error=%v", deleted, err)
	}
	if _, err := repository.Delete(ctx, ownerID, ruleID, time.Now().UTC()); !errors.Is(err, appalert.ErrNotFound) {
		t.Fatalf("repeat delete error=%v, want ErrNotFound", err)
	}
	_, total, err = repository.List(ctx, ownerID, appalert.MaximumPageSize, 0)
	if err != nil || total != appalert.MaximumRulesPerUser-1 {
		t.Fatalf("post-delete total=%d error=%v", total, err)
	}
	var created, updatedCount, deleted int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE event_type = 'alert_rule_created'), count(*) FILTER (WHERE event_type = 'alert_rule_updated'), count(*) FILTER (WHERE event_type = 'alert_rule_deleted') FROM alert_rule_audit_events WHERE owner_id = $1`, ownerID).Scan(&created, &updatedCount, &deleted); err != nil {
		t.Fatalf("count alert audit events: %v", err)
	}
	if created != appalert.MaximumRulesPerUser || updatedCount != 1 || deleted != 1 {
		t.Fatalf("alert audit counts: created=%d updated=%d deleted=%d", created, updatedCount, deleted)
	}
}

func TestAlertHistoryProjectionDeduplicatesAndEnforcesOwnership(t *testing.T) {
	connectionURL := os.Getenv("CHIRYPTO_TEST_DATABASE_URL")
	if connectionURL == "" {
		t.Skip("set CHIRYPTO_TEST_DATABASE_URL to a disposable migrated app_db to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	if err := pool.QueryRow(ctx, `SELECT to_regclass('alert_rules') IS NOT NULL AND to_regclass('alert_trigger_projections') IS NOT NULL AND to_regclass('alert_notification_projections') IS NOT NULL AND to_regclass('alert_history_event_inbox') IS NOT NULL`).Scan(&schemaReady); err != nil {
		t.Fatalf("check alert history schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("alert history schema is missing; apply app_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create alert repository: %v", err)
	}
	ownerID := createAlertIntegrationUser(t, ctx, pool)
	otherOwnerID := createAlertIntegrationUser(t, ctx, pool)
	assetID := uuid.New()
	createdAt := time.Now().UTC().Truncate(time.Microsecond)
	rule, err := repository.Create(ctx, ownerID, uuid.New(), appalert.RuleInput{
		AssetID: assetID, Type: appalert.PercentUp, Threshold: "5", CooldownSeconds: appalert.DefaultCooldownSeconds,
	}, createdAt)
	if err != nil {
		t.Fatalf("create history alert rule: %v", err)
	}
	triggeredAt := createdAt.Add(time.Minute)
	closeTime := triggeredAt.Add(-6 * time.Hour)
	quoteEventID := uuid.New()
	trigger := appalert.Trigger{
		ID: uuid.New(), NotificationID: uuid.New(), AlertRuleID: rule.ID, OwnerID: ownerID, AssetID: assetID,
		RuleType: appalert.PercentUp, RuleRevision: rule.Revision, QuoteCurrency: "USD", ProviderID: "coinlore",
		QuoteEventID: quoteEventID, ConditionWindowEventID: quoteEventID, Threshold: "5", Price: "105",
		PercentChange: "5.00000000", ReferenceClose: "100", ReferenceCloseTime: &closeTime,
		ReferenceProviderAssetID: "coinlore-asset-17", TriggeredAt: triggeredAt, DetectedAt: triggeredAt.Add(time.Second),
	}
	triggerEvent, err := appalert.NewTriggerOutboxEvent(uuid.New(), trigger)
	if err != nil {
		t.Fatal(err)
	}
	decodedTrigger, err := appalert.DecodeAlertWorkerEvent(triggerEvent.Body)
	if err != nil {
		t.Fatal(err)
	}
	triggerHash := sha256.Sum256(triggerEvent.Body)
	projectedAt := triggeredAt.Add(2 * time.Second)
	if err := repository.ApplyWorkerEvent(ctx, decodedTrigger, triggerHash, projectedAt); err != nil {
		t.Fatalf("project alert trigger: %v", err)
	}
	if err := repository.ApplyWorkerEvent(ctx, decodedTrigger, triggerHash, projectedAt.Add(time.Second)); err != nil {
		t.Fatalf("redeliver alert trigger: %v", err)
	}
	conflictingHash := triggerHash
	conflictingHash[0] ^= 0xff
	if err := repository.ApplyWorkerEvent(ctx, decodedTrigger, conflictingHash, projectedAt.Add(2*time.Second)); !errors.Is(err, appalert.ErrEventIdentityConflict) {
		t.Fatalf("conflicting trigger event error=%v", err)
	}

	notificationTime := triggeredAt.Add(10 * time.Second)
	deliveredUpdate := appalert.NotificationUpdate{
		ID: trigger.NotificationID, TriggerID: trigger.ID, AlertRuleID: rule.ID, OwnerID: ownerID,
		Status: appalert.NotificationDelivered, Revision: 2, Attempts: 1,
		LastAttemptAt: &notificationTime, UpdatedAt: notificationTime,
	}
	deliveredEvent, err := appalert.NewNotificationUpdateOutboxEvent(uuid.New(), deliveredUpdate)
	if err != nil {
		t.Fatal(err)
	}
	decodedDelivery, err := appalert.DecodeAlertWorkerEvent(deliveredEvent.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.ApplyWorkerEvent(ctx, decodedDelivery, sha256.Sum256(deliveredEvent.Body), notificationTime); err != nil {
		t.Fatalf("project delivery update: %v", err)
	}
	staleUpdate := appalert.NotificationUpdate{
		ID: trigger.NotificationID, TriggerID: trigger.ID, AlertRuleID: rule.ID, OwnerID: ownerID,
		Status: appalert.NotificationNotConfigured, Revision: 1, LastErrorCode: appalert.NotificationProviderNotConfigured,
		UpdatedAt: triggeredAt.Add(time.Second),
	}
	staleEvent, err := appalert.NewNotificationUpdateOutboxEvent(uuid.New(), staleUpdate)
	if err != nil {
		t.Fatal(err)
	}
	decodedStale, err := appalert.DecodeAlertWorkerEvent(staleEvent.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.ApplyWorkerEvent(ctx, decodedStale, sha256.Sum256(staleEvent.Body), notificationTime.Add(time.Second)); err != nil {
		t.Fatalf("project stale delivery update: %v", err)
	}

	entries, total, err := repository.ListTriggerHistory(ctx, ownerID, rule.ID, 10, 0)
	if err != nil || len(entries) != 1 || total != 1 || entries[0].Trigger.ID != trigger.ID ||
		entries[0].Notification.Status != appalert.NotificationDelivered || entries[0].Notification.Revision != 2 {
		t.Fatalf("owner history=%+v total=%d error=%v", entries, total, err)
	}
	if _, _, err := repository.ListTriggerHistory(ctx, otherOwnerID, rule.ID, 10, 0); !errors.Is(err, appalert.ErrNotFound) {
		t.Fatalf("cross-owner history error=%v, want ErrNotFound", err)
	}
	deadLetter := appalert.HistoryDeadLetterRecord{
		ID: uuid.New(), EventID: uuid.New(), Subject: appalert.TriggerEventType,
		BodySHA256: sha256.Sum256([]byte("malformed alert trigger")), DeliveryCount: 12,
		FailureCode: "invalid_event", DeadLetteredAt: notificationTime,
	}
	if err := repository.DeadLetterHistoryEvent(ctx, deadLetter); err != nil {
		t.Fatalf("persist alert history dead letter: %v", err)
	}
	if deleted, err := repository.CleanupHistoryEvents(ctx, notificationTime.Add(24*time.Hour), 3); err != nil || deleted != 3 {
		t.Fatalf("first history cleanup deleted=%d error=%v", deleted, err)
	}
	if deleted, err := repository.CleanupHistoryEvents(ctx, notificationTime.Add(24*time.Hour), 3); err != nil || deleted != 1 {
		t.Fatalf("second history cleanup deleted=%d error=%v", deleted, err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM alert_history_event_inbox WHERE event_id = ANY($1::uuid[])`, []uuid.UUID{triggerEvent.ID, deliveredEvent.ID, staleEvent.ID}); err != nil {
		t.Fatalf("delete history inbox fixtures: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM alert_rule_outbox_events WHERE event_body #>> '{payload,owner_id}' = $1`, ownerID.String()); err != nil {
		t.Fatalf("delete rule outbox fixtures: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1::uuid[])`, []uuid.UUID{ownerID, otherOwnerID}); err != nil {
		t.Fatalf("delete history integration users: %v", err)
	}
}

func createAlertIntegrationUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	userID := uuid.New()
	now := time.Now().UTC()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, password_hash, created_at, updated_at) VALUES ($1, $2, 'integration-hash', $3, $3)`, userID, fmt.Sprintf("alert-test-%s@example.invalid", userID), now); err != nil {
		t.Fatalf("insert integration user: %v", err)
	}
	return userID
}
