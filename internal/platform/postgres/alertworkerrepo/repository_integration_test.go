package alertworkerrepo

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/app/alertworker"
	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/ingest"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/alertdbgen"
)

func TestAlertWorkerRepositoryDeduplicatesAcrossRestartAndPreservesQuoteOrder(t *testing.T) {
	databaseURL := os.Getenv("CHIRYPTO_TEST_ALERT_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set CHIRYPTO_TEST_ALERT_DATABASE_URL to a disposable migrated alert_db to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("connect to Alert Worker integration database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping Alert Worker integration database: %v", err)
	}
	var schemaReady bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('alert_rule_projections') IS NOT NULL AND to_regclass('alert_market_quote_cursors') IS NOT NULL AND to_regclass('alert_worker_event_inbox') IS NOT NULL`).Scan(&schemaReady); err != nil {
		t.Fatalf("check Alert Worker schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("Alert Worker schema is missing; apply alert_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create Alert Worker repository: %v", err)
	}
	restartedRepository, err := New(pool)
	if err != nil {
		t.Fatalf("recreate Alert Worker repository: %v", err)
	}
	ruleID, ownerID, assetID := uuid.New(), uuid.New(), uuid.New()
	baseTime := time.Now().UTC().Truncate(time.Microsecond)
	quoteEventIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	ruleEventIDs := []uuid.UUID{uuid.New(), uuid.New()}
	deadLetterID := uuid.New()
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM alert_worker_event_inbox WHERE event_id = ANY($1::uuid[])`, append(quoteEventIDs, ruleEventIDs...)); err != nil {
			t.Errorf("delete integration inbox events: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM alert_worker_dead_letters WHERE dead_letter_id = $1`, deadLetterID); err != nil {
			t.Errorf("delete integration dead letter: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM alert_worker_outbox_events WHERE event_body #>> '{payload,owner_id}' = $1`, ownerID.String()); err != nil {
			t.Errorf("delete integration worker outbox events: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM alert_notification_outbox WHERE trigger_id IN (SELECT trigger_id FROM alert_triggers WHERE alert_rule_id = $1)`, ruleID); err != nil {
			t.Errorf("delete integration notification outbox rows: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM alert_triggers WHERE alert_rule_id = $1`, ruleID); err != nil {
			t.Errorf("delete integration alert triggers: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM alert_market_quote_cursors WHERE asset_id = $1`, assetID); err != nil {
			t.Errorf("delete integration quote cursor: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM alert_rule_projections WHERE alert_rule_id = $1`, ruleID); err != nil {
			t.Errorf("delete integration rule projection: %v", err)
		}
	})

	rule := appalert.Rule{
		ID: ruleID, OwnerID: ownerID, AssetID: assetID, Type: appalert.PriceAbove, Threshold: "250.00",
		QuoteCurrency: "USD", CooldownSeconds: appalert.DefaultCooldownSeconds, Revision: 1,
		CreatedAt: baseTime.Add(-time.Hour), UpdatedAt: baseTime.Add(-time.Minute),
	}
	ruleCreatedEvent, err := appalert.NewRuleUpsertedEvent(ruleEventIDs[0], rule)
	if err != nil {
		t.Fatal(err)
	}
	createdIdentity := eventIdentity(ruleCreatedEvent.ID, ruleCreatedEvent.EventType, ruleCreatedEvent.Body, baseTime)
	if err := repository.ApplyRuleChange(ctx, appalert.RuleChangeEvent{
		EventID: ruleCreatedEvent.ID, EventType: ruleCreatedEvent.EventType, OccurredAt: ruleCreatedEvent.OccurredAt,
		AlertRuleID: rule.ID, OwnerID: rule.OwnerID, Revision: rule.Revision, Rule: rule,
	}, createdIdentity, baseTime); err != nil {
		t.Fatalf("apply alert rule upsert: %v", err)
	}
	if err := restartedRepository.ApplyRuleChange(ctx, appalert.RuleChangeEvent{
		EventID: ruleCreatedEvent.ID, EventType: ruleCreatedEvent.EventType, OccurredAt: ruleCreatedEvent.OccurredAt,
		AlertRuleID: rule.ID, OwnerID: rule.OwnerID, Revision: rule.Revision, Rule: rule,
	}, createdIdentity, baseTime.Add(time.Second)); err != nil {
		t.Fatalf("redeliver alert rule after restart: %v", err)
	}
	conflictingIdentity := createdIdentity
	conflictingIdentity.BodySHA256[0] ^= 0xff
	if err := restartedRepository.ApplyRuleChange(ctx, appalert.RuleChangeEvent{
		EventID: ruleCreatedEvent.ID, EventType: ruleCreatedEvent.EventType, OccurredAt: ruleCreatedEvent.OccurredAt,
		AlertRuleID: rule.ID, OwnerID: rule.OwnerID, Revision: rule.Revision, Rule: rule,
	}, conflictingIdentity, baseTime.Add(2*time.Second)); err == nil {
		t.Fatal("expected event ID reuse with a different digest to fail")
	}
	projection, err := alertdbProjection(ctx, pool, rule.ID)
	if err != nil || projection.Revision != 1 || projection.LastEventID != ruleCreatedEvent.ID {
		t.Fatalf("projection after duplicate=%+v error=%v", projection, err)
	}

	quote := market.Quote{
		AssetID: assetID, QuoteCurrency: "USD", Price: market.Decimal("251.50"), ProviderID: "coinlore",
		EventTime: baseTime.Add(-30 * time.Second), ReceivedAt: baseTime.Add(-2 * time.Second), ProcessedAt: baseTime,
		Freshness: market.FreshnessFresh,
	}
	firstQuoteEvent, err := ingest.NewQuoteUpdatedEvent(quoteEventIDs[0], quote, "alertworker-integration")
	if err != nil {
		t.Fatal(err)
	}
	firstQuoteIdentity := eventIdentity(firstQuoteEvent.ID, firstQuoteEvent.EventType, firstQuoteEvent.Body, baseTime)
	processor, err := alertworker.NewProcessor(repository, nil, time.Now)
	if err != nil {
		t.Fatalf("create first worker processor: %v", err)
	}
	if err := processor.Process(ctx, firstQuoteEvent.EventType, firstQuoteEvent.Body); err != nil {
		t.Fatalf("process first provider quote: %v", err)
	}
	restartedProcessor, err := alertworker.NewProcessor(restartedRepository, nil, time.Now)
	if err != nil {
		t.Fatalf("create restarted worker processor: %v", err)
	}
	if err := restartedProcessor.Process(ctx, firstQuoteEvent.EventType, firstQuoteEvent.Body); err != nil {
		t.Fatalf("redeliver quote after restart: %v", err)
	}
	badQuoteIdentity := firstQuoteIdentity
	badQuoteIdentity.BodySHA256[0] ^= 0xff
	if _, err := restartedRepository.WasProcessed(ctx, badQuoteIdentity); !errors.Is(err, alertworker.ErrEventIdentityConflict) {
		t.Fatal("expected reused quote event ID with a different digest to fail")
	}

	newerQuote := quote
	newerQuote.Price = market.Decimal("252.75")
	newerQuote.EventTime = baseTime.Add(-10 * time.Second)
	newerQuote.ReceivedAt = baseTime.Add(-time.Second)
	newerQuote.ProcessedAt = baseTime.Add(time.Second)
	newerQuoteEvent, err := ingest.NewQuoteUpdatedEvent(quoteEventIDs[1], newerQuote, "alertworker-integration")
	if err != nil {
		t.Fatal(err)
	}
	newerIdentity := eventIdentity(newerQuoteEvent.ID, newerQuoteEvent.EventType, newerQuoteEvent.Body, baseTime.Add(time.Second))
	if err := processor.Process(ctx, newerQuoteEvent.EventType, newerQuoteEvent.Body); err != nil {
		t.Fatalf("store newer provider quote: %v", err)
	}
	olderQuote := quote
	olderQuoteEvent, err := ingest.NewQuoteUpdatedEvent(quoteEventIDs[2], olderQuote, "alertworker-integration")
	if err != nil {
		t.Fatal(err)
	}
	if err := processor.Process(ctx, olderQuoteEvent.EventType, olderQuoteEvent.Body); err != nil {
		t.Fatalf("store older provider quote: %v", err)
	}
	latest, err := alertdbLatestQuote(ctx, pool, assetID, "coinlore")
	if err != nil || latest.EventID != newerIdentity.EventID || latest.Price != "252.75" {
		t.Fatalf("latest provider quote=%+v error=%v", latest, err)
	}
	var triggerCount, notificationCount, triggerEvents, notificationEvents int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM alert_triggers WHERE alert_rule_id = $1`, ruleID).Scan(&triggerCount); err != nil {
		t.Fatalf("count persisted triggers: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM alert_notification_outbox WHERE trigger_id IN (SELECT trigger_id FROM alert_triggers WHERE alert_rule_id = $1)`, ruleID).Scan(&notificationCount); err != nil {
		t.Fatalf("count notification outbox rows: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE event_type = 'alert.triggered.v1'), count(*) FILTER (WHERE event_type = 'notification.delivery.updated.v1') FROM alert_worker_outbox_events WHERE event_body #>> '{payload,owner_id}' = $1`, ownerID.String()).Scan(&triggerEvents, &notificationEvents); err != nil {
		t.Fatalf("count trigger and delivery events: %v", err)
	}
	if triggerCount != 1 || notificationCount != 1 || triggerEvents != 1 || notificationEvents != 1 {
		t.Fatalf("persisted triggers=%d notifications=%d trigger events=%d notification events=%d", triggerCount, notificationCount, triggerEvents, notificationEvents)
	}

	rule.Revision = 2
	rule.Type = appalert.PriceBelow
	rule.Threshold = "100"
	rule.UpdatedAt = baseTime.Add(time.Minute)
	deletedAt := baseTime.Add(2 * time.Minute)
	rule.Revision = 3
	rule.UpdatedAt = deletedAt
	deletedEvent, err := appalert.NewRuleDeletedEvent(ruleEventIDs[1], rule, deletedAt)
	if err != nil {
		t.Fatal(err)
	}
	deletedIdentity := eventIdentity(deletedEvent.ID, deletedEvent.EventType, deletedEvent.Body, deletedAt.Add(time.Second))
	deletion := appalert.RuleChangeEvent{
		EventID: deletedEvent.ID, EventType: deletedEvent.EventType, OccurredAt: deletedEvent.OccurredAt,
		AlertRuleID: rule.ID, OwnerID: rule.OwnerID, Revision: rule.Revision, DeletedAt: deletedAt,
	}
	if err := repository.ApplyRuleChange(ctx, deletion, deletedIdentity, deletedAt.Add(time.Second)); err != nil {
		t.Fatalf("apply rule tombstone: %v", err)
	}
	if err := restartedRepository.ApplyRuleChange(ctx, deletion, deletedIdentity, deletedAt.Add(2*time.Second)); err != nil {
		t.Fatalf("redeliver rule tombstone after restart: %v", err)
	}
	projection, err = alertdbProjection(ctx, pool, rule.ID)
	if err != nil || projection.Revision != 3 || !projection.DeletedAt || projection.LastEventID != deletedEvent.ID {
		t.Fatalf("projection after deletion=%+v error=%v", projection, err)
	}
	var inboxCount int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM alert_worker_event_inbox WHERE event_id = ANY($1::uuid[])`, append(quoteEventIDs, ruleEventIDs...)).Scan(&inboxCount); err != nil {
		t.Fatalf("count integration inbox rows: %v", err)
	}
	if inboxCount != 5 {
		t.Fatalf("inbox row count=%d, want five unique committed events", inboxCount)
	}
	deadLetter := alertworker.DeadLetterRecord{
		ID: deadLetterID, EventID: uuid.New(), Subject: market.QuoteUpdatedEventType,
		BodySHA256: sha256.Sum256([]byte("malformed quote event")), DeliveryCount: 12,
		FailureCode: "invalid_event", DeadLetteredAt: baseTime,
	}
	if err := repository.DeadLetter(ctx, deadLetter); err != nil {
		t.Fatalf("persist worker dead letter: %v", err)
	}
	if err := restartedRepository.DeadLetter(ctx, deadLetter); err != nil {
		t.Fatalf("redeliver worker dead letter: %v", err)
	}
	var deadLetterCount int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM alert_worker_dead_letters WHERE subject = $1 AND body_sha256 = $2`, deadLetter.Subject, deadLetter.BodySHA256[:]).Scan(&deadLetterCount); err != nil || deadLetterCount != 1 {
		t.Fatalf("dead-letter count=%d error=%v", deadLetterCount, err)
	}
	if deleted, err := repository.CleanupEventInbox(ctx, baseTime.Add(24*time.Hour), 3); err != nil || deleted != 3 {
		t.Fatalf("first bounded inbox cleanup deleted=%d error=%v", deleted, err)
	}
	if deleted, err := repository.CleanupEventInbox(ctx, baseTime.Add(24*time.Hour), 3); err != nil || deleted != 3 {
		t.Fatalf("second bounded retention cleanup deleted=%d error=%v", deleted, err)
	}
}

func eventIdentity(eventID uuid.UUID, subject string, body []byte, processedAt time.Time) alertworker.EventIdentity {
	return alertworker.EventIdentity{
		EventID: eventID, Subject: subject, BodySHA256: sha256.Sum256(body), ProcessedAt: processedAt,
	}
}

type projectionSnapshot struct {
	Revision    int64
	LastEventID uuid.UUID
	DeletedAt   bool
}

func alertdbProjection(ctx context.Context, pool *pgxpool.Pool, ruleID uuid.UUID) (projectionSnapshot, error) {
	row, err := alertdbgen.New(pool).GetAlertRuleProjection(ctx, uuidValue(ruleID))
	if err != nil {
		return projectionSnapshot{}, err
	}
	return projectionSnapshot{
		Revision: row.Revision, LastEventID: uuid.UUID(row.LastEventID.Bytes), DeletedAt: row.DeletedAt.Valid,
	}, nil
}

type quoteSnapshot struct {
	EventID uuid.UUID
	Price   string
}

func alertdbLatestQuote(ctx context.Context, pool *pgxpool.Pool, assetID uuid.UUID, providerID string) (quoteSnapshot, error) {
	row, err := alertdbgen.New(pool).GetLatestAlertMarketQuoteForProvider(ctx, alertdbgen.GetLatestAlertMarketQuoteForProviderParams{
		AssetID: uuidValue(assetID), QuoteCurrency: "USD", ProviderID: providerID,
	})
	if err != nil {
		return quoteSnapshot{}, err
	}
	return quoteSnapshot{EventID: uuid.UUID(row.EventID.Bytes), Price: row.Price}, nil
}
