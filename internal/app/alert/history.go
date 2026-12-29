package alert

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type TriggerHistoryEntry struct {
	Trigger      Trigger
	Notification NotificationUpdate
}

type HistoryDelivery interface {
	Subject() string
	Data() []byte
	DeliveryCount() uint64
	Ack(context.Context) error
	NakWithDelay(time.Duration) error
	Term() error
}

type HistoryPullConsumer interface {
	Fetch(context.Context, int, time.Duration) ([]HistoryDelivery, error)
}

type HistoryDeadLetterRecord struct {
	ID             uuid.UUID
	EventID        uuid.UUID
	Subject        string
	BodySHA256     [sha256.Size]byte
	DeliveryCount  uint32
	FailureCode    string
	DeadLetteredAt time.Time
}

type HistoryProjectorStore interface {
	ApplyWorkerEvent(context.Context, AlertWorkerEvent, [sha256.Size]byte, time.Time) error
	DeadLetterHistoryEvent(context.Context, HistoryDeadLetterRecord) error
	CleanupHistoryEvents(context.Context, time.Time, int) (int64, error)
}

type HistoryProjector struct {
	repository HistoryProjectorStore
	now        func() time.Time
}

func NewHistoryProjector(repository HistoryProjectorStore, now func() time.Time) (*HistoryProjector, error) {
	if repository == nil || now == nil {
		return nil, errors.New("alert history projector dependencies are required")
	}
	return &HistoryProjector{repository: repository, now: now}, nil
}

func (p *HistoryProjector) DeadLetter(ctx context.Context, subject string, body []byte, deliveryCount uint64, failureCode string, deadLetteredAt time.Time) error {
	if p == nil || p.repository == nil || ctx == nil || subject == "" || deliveryCount == 0 || deadLetteredAt.IsZero() {
		return errors.New("alert history dead-letter request is invalid")
	}
	if deliveryCount > uint64(^uint32(0)) {
		deliveryCount = uint64(^uint32(0))
	}
	var envelope struct {
		EventID string `json:"event_id"`
	}
	_ = json.Unmarshal(body, &envelope)
	eventID, err := uuid.Parse(envelope.EventID)
	if err != nil || eventID.String() != envelope.EventID {
		eventID = uuid.Nil
	}
	digest := sha256.Sum256(body)
	deadLetterID := uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprintf("alert-history-dead-letter:%s:%x", subject, digest)))
	return p.repository.DeadLetterHistoryEvent(ctx, HistoryDeadLetterRecord{
		ID: deadLetterID, EventID: eventID, Subject: subject, BodySHA256: digest,
		DeliveryCount: uint32(deliveryCount), FailureCode: failureCode, DeadLetteredAt: deadLetteredAt.UTC(),
	})
}

func (p *HistoryProjector) Cleanup(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	if p == nil || p.repository == nil || ctx == nil || cutoff.IsZero() || batchSize < 1 || batchSize > 10000 {
		return 0, errors.New("alert history cleanup request is invalid")
	}
	return p.repository.CleanupHistoryEvents(ctx, cutoff.UTC(), batchSize)
}

func (p *HistoryProjector) Process(ctx context.Context, subject string, body []byte) error {
	if p == nil || p.repository == nil || ctx == nil || subject == "" || len(body) == 0 || len(body) > 64*1024 {
		return ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var header struct {
		EventType string `json:"event_type"`
	}
	if err := json.Unmarshal(body, &header); err != nil || header.EventType != subject {
		return ErrInvalidInput
	}
	event, err := DecodeAlertWorkerEvent(body)
	if err != nil || event.EventType != subject {
		return fmt.Errorf("decode alert history event: %w", errors.Join(ErrInvalidInput, err))
	}
	processedAt := p.now().UTC()
	if processedAt.IsZero() {
		return errors.New("alert history projector clock returned zero time")
	}
	if err := p.repository.ApplyWorkerEvent(ctx, event, sha256.Sum256(body), processedAt); err != nil {
		return fmt.Errorf("apply alert history projection: %w", err)
	}
	return nil
}

type HistoryRunnerConfig struct {
	BatchSize           int
	FetchWait           time.Duration
	RetryDelay          time.Duration
	RetryMax            time.Duration
	MaxDeliveryAttempts uint64
	ProcessTimeout      time.Duration
	AckTimeout          time.Duration
	ErrorBackoff        time.Duration
	InboxRetention      time.Duration
	CleanupInterval     time.Duration
	CleanupBatchSize    int
	Now                 func() time.Time
}

func DefaultHistoryRunnerConfig() HistoryRunnerConfig {
	return HistoryRunnerConfig{
		BatchSize: 10, FetchWait: 2 * time.Second, RetryDelay: 5 * time.Second,
		RetryMax: 5 * time.Minute, MaxDeliveryAttempts: 12,
		ProcessTimeout: 20 * time.Second, AckTimeout: 5 * time.Second, ErrorBackoff: time.Second,
		InboxRetention: 90 * 24 * time.Hour, CleanupInterval: 6 * time.Hour,
		CleanupBatchSize: 1000, Now: time.Now,
	}
}

type HistoryRunner struct {
	projector *HistoryProjector
	consumer  HistoryPullConsumer
	config    HistoryRunnerConfig
	onError   func(error)
}

func NewHistoryRunner(projector *HistoryProjector, consumer HistoryPullConsumer, config HistoryRunnerConfig, onError func(error)) (*HistoryRunner, error) {
	if projector == nil || consumer == nil || onError == nil || config.BatchSize < 1 || config.BatchSize > 100 ||
		config.FetchWait <= 0 || config.FetchWait > 30*time.Second || config.RetryDelay <= 0 || config.RetryMax < config.RetryDelay ||
		config.MaxDeliveryAttempts < 1 || config.ProcessTimeout <= 0 || config.AckTimeout <= 0 || config.ErrorBackoff <= 0 ||
		config.InboxRetention <= 0 || config.CleanupInterval <= 0 || config.CleanupBatchSize < 1 || config.CleanupBatchSize > 10000 {
		return nil, errors.New("alert history runner configuration is invalid")
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &HistoryRunner{projector: projector, consumer: consumer, config: config, onError: onError}, nil
}

func (r *HistoryRunner) Run(ctx context.Context) error {
	if r == nil || r.projector == nil || r.consumer == nil || ctx == nil {
		return errors.New("alert history runner is not initialized")
	}
	var lastCleanup time.Time
	for {
		if ctx.Err() != nil {
			return nil
		}
		now := r.config.Now().UTC()
		if now.IsZero() {
			return errors.New("alert history runner clock returned zero time")
		}
		if lastCleanup.IsZero() || now.Sub(lastCleanup) >= r.config.CleanupInterval {
			cleanupCtx, cancelCleanup := context.WithTimeout(ctx, r.config.AckTimeout)
			_, cleanupErr := r.projector.Cleanup(cleanupCtx, now.Add(-r.config.InboxRetention), r.config.CleanupBatchSize)
			cancelCleanup()
			lastCleanup = now
			if cleanupErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				r.onError(fmt.Errorf("clean up alert history inbox: %w", cleanupErr))
			}
		}
		deliveries, err := r.consumer.Fetch(ctx, r.config.BatchSize, r.config.FetchWait)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			r.onError(fmt.Errorf("fetch alert history events: %w", err))
			if !waitHistory(ctx, r.config.ErrorBackoff) {
				return nil
			}
			continue
		}
		if len(deliveries) > r.config.BatchSize {
			return errors.New("alert history consumer exceeded requested batch size")
		}
		for _, delivery := range deliveries {
			if delivery == nil {
				r.onError(errors.New("alert history consumer returned a nil delivery"))
				continue
			}
			if !r.processDelivery(ctx, delivery) {
				return nil
			}
		}
	}
}

func (r *HistoryRunner) processDelivery(ctx context.Context, delivery HistoryDelivery) bool {
	eventCtx := ctx
	finishTrace := func(error) {}
	if traced, ok := delivery.(interface {
		TraceContext() context.Context
		FinishTrace(error)
	}); ok {
		if tracedCtx := traced.TraceContext(); tracedCtx != nil {
			eventCtx = tracedCtx
		}
		finishTrace = traced.FinishTrace
	}
	var traceErr error
	defer func() { finishTrace(traceErr) }()
	if err := ctx.Err(); err != nil {
		traceErr = err
		return false
	}
	subject, body := delivery.Subject(), delivery.Data()
	processCtx, cancelProcess := context.WithTimeout(eventCtx, r.config.ProcessTimeout)
	processErr := r.projector.Process(processCtx, subject, body)
	cancelProcess()
	if processErr != nil {
		traceErr = processErr
		if ctx.Err() != nil {
			return false
		}
		deliveryCount := delivery.DeliveryCount()
		if deliveryCount == 0 {
			deliveryCount = 1
		}
		if deliveryCount >= r.config.MaxDeliveryAttempts {
			deadLetterCtx, cancelDeadLetter := context.WithTimeout(eventCtx, r.config.AckTimeout)
			deadLetterErr := r.projector.DeadLetter(deadLetterCtx, subject, body, deliveryCount, historyFailureCode(processErr), r.config.Now().UTC())
			cancelDeadLetter()
			if deadLetterErr == nil {
				if termErr := delivery.Term(); termErr == nil {
					r.onError(processErr)
					return true
				} else {
					deadLetterErr = fmt.Errorf("terminate dead-lettered history event: %w", termErr)
				}
			}
			if nakErr := delivery.NakWithDelay(r.config.RetryMax); nakErr != nil {
				traceErr = errors.Join(processErr, deadLetterErr, nakErr)
				r.onError(errors.Join(processErr, deadLetterErr, fmt.Errorf("negative acknowledge failed history event: %w", nakErr)))
			} else {
				traceErr = errors.Join(processErr, deadLetterErr)
				r.onError(errors.Join(processErr, deadLetterErr))
			}
			return true
		}
		if nakErr := delivery.NakWithDelay(historyRetryDelay(r.config.RetryDelay, r.config.RetryMax, deliveryCount)); nakErr != nil {
			traceErr = errors.Join(processErr, nakErr)
			r.onError(errors.Join(processErr, fmt.Errorf("negatively acknowledge alert history event: %w", nakErr)))
		} else {
			r.onError(processErr)
		}
		return true
	}
	ackCtx, cancelAck := context.WithTimeout(eventCtx, r.config.AckTimeout)
	if err := delivery.Ack(ackCtx); err != nil {
		traceErr = err
		r.onError(fmt.Errorf("acknowledge alert history event: %w", err))
	}
	cancelAck()
	return true
}

func historyFailureCode(err error) string {
	if errors.Is(err, ErrInvalidInput) {
		return "invalid_event"
	}
	if errors.Is(err, ErrEventIdentityConflict) {
		return "event_identity_conflict"
	}
	return "projection_failed"
}

func historyRetryDelay(base, maximum time.Duration, deliveryCount uint64) time.Duration {
	delay := base
	for attempt := uint64(1); attempt < deliveryCount && delay < maximum; attempt++ {
		if delay > maximum/2 {
			return maximum
		}
		delay *= 2
	}
	if delay > maximum {
		return maximum
	}
	return delay
}

func waitHistory(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
