package alertworkerrepo

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/goodaarzii/Chirypto/internal/app/alertworker"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/alertdbgen"
)

func (r *Repository) DeadLetter(ctx context.Context, record alertworker.DeadLetterRecord) error {
	if r == nil || r.queries == nil {
		return errors.New("Alert Worker PostgreSQL repository is not initialized")
	}
	if ctx == nil || record.ID == uuid.Nil || record.Subject == "" || record.DeliveryCount == 0 ||
		record.DeliveryCount > uint32(math.MaxInt32) || record.FailureCode == "" || record.DeadLetteredAt.IsZero() {
		return errors.New("Alert Worker dead-letter record is invalid")
	}
	eventID := pgtype.UUID{}
	if record.EventID != uuid.Nil {
		eventID = uuidValue(record.EventID)
	}
	if err := r.queries.RecordAlertWorkerDeadLetter(ctx, alertdbgen.RecordAlertWorkerDeadLetterParams{
		DeadLetterID: uuidValue(record.ID), EventID: eventID, Subject: record.Subject, BodySha256: record.BodySHA256[:],
		DeliveryCount: int32(record.DeliveryCount), FailureCode: record.FailureCode,
		DeadLetteredAt: timestampValue(record.DeadLetteredAt),
	}); err != nil {
		return fmt.Errorf("persist Alert Worker dead letter: %w", err)
	}
	return nil
}
