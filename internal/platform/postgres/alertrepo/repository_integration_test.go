package alertrepo

import (
	"context"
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

func createAlertIntegrationUser(t *testing.T, ctx context.Context, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	userID := uuid.New()
	now := time.Now().UTC()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, password_hash, created_at, updated_at) VALUES ($1, $2, 'integration-hash', $3, $3)`, userID, fmt.Sprintf("alert-test-%s@example.invalid", userID), now); err != nil {
		t.Fatalf("insert integration user: %v", err)
	}
	return userID
}
