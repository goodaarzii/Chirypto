package alertrepo

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/dbgen"
)

func (r *Repository) DeadLetterHistoryEvent(ctx context.Context, record appalert.HistoryDeadLetterRecord) error {
	if r == nil || r.queries == nil {
		return errors.New("PostgreSQL alert repository is not initialized")
	}
	if ctx == nil || record.ID == uuid.Nil || record.Subject == "" || record.DeliveryCount == 0 ||
		record.DeliveryCount > uint32(math.MaxInt32) || record.FailureCode == "" || record.DeadLetteredAt.IsZero() {
		return errors.New("alert history dead-letter record is invalid")
	}
	eventID := uuidValue(record.EventID)
	if record.EventID == uuid.Nil {
		eventID.Valid = false
	}
	if err := r.queries.RecordAlertHistoryDeadLetter(ctx, dbgen.RecordAlertHistoryDeadLetterParams{
		DeadLetterID: uuidValue(record.ID), EventID: eventID, Subject: record.Subject, BodySha256: record.BodySHA256[:],
		DeliveryCount: int32(record.DeliveryCount), FailureCode: record.FailureCode,
		DeadLetteredAt: timestampValue(record.DeadLetteredAt),
	}); err != nil {
		return fmt.Errorf("persist alert history dead letter: %w", err)
	}
	return nil
}

func (r *Repository) CleanupHistoryEvents(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	if r == nil || r.pool == nil {
		return 0, errors.New("PostgreSQL alert repository is not initialized")
	}
	if ctx == nil || cutoff.IsZero() || batchSize < 1 || batchSize > 10000 {
		return 0, errors.New("alert history cleanup request is invalid")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin alert history cleanup: %w", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	queries := dbgen.New(tx)
	deletedInbox, err := queries.DeleteExpiredAlertHistoryInboxRows(ctx, dbgen.DeleteExpiredAlertHistoryInboxRowsParams{
		Cutoff: timestampValue(cutoff), BatchSize: int32(batchSize),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired alert history inbox rows: %w", err)
	}
	deletedDeadLetters, err := queries.DeleteExpiredAlertHistoryDeadLetters(ctx, dbgen.DeleteExpiredAlertHistoryDeadLettersParams{
		Cutoff: timestampValue(cutoff), BatchSize: int32(batchSize),
	})
	if err != nil {
		return 0, fmt.Errorf("delete expired alert history dead letters: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit alert history cleanup: %w", err)
	}
	return deletedInbox + deletedDeadLetters, nil
}

var _ appalert.HistoryProjectorStore = (*Repository)(nil)
