package alertworker

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
)

type OutboxStore interface {
	ClaimPendingWorkerEvents(context.Context, uuid.UUID, time.Time, time.Time, int) ([]appalert.WorkerOutboxEvent, error)
	MarkWorkerEventPublished(context.Context, uuid.UUID, uuid.UUID, time.Time) error
	ScheduleWorkerEventRetry(context.Context, uuid.UUID, uuid.UUID, time.Time) error
}

type EventPublisher interface {
	PublishWithTraceParent(context.Context, string, string, []byte, string) error
}

type OutboxRelayConfig struct {
	BatchSize        int
	PollInterval     time.Duration
	LeaseDuration    time.Duration
	PublishTimeout   time.Duration
	OperationTimeout time.Duration
	RetryBase        time.Duration
	RetryMax         time.Duration
	Now              func() time.Time
}

func DefaultOutboxRelayConfig() OutboxRelayConfig {
	return OutboxRelayConfig{
		BatchSize: 10, PollInterval: time.Second, LeaseDuration: 2 * time.Minute,
		PublishTimeout: 5 * time.Second, OperationTimeout: 5 * time.Second,
		RetryBase: time.Second, RetryMax: 5 * time.Minute, Now: time.Now,
	}
}

type OutboxRelay struct {
	store     OutboxStore
	publisher EventPublisher
	config    OutboxRelayConfig
	onError   func(error)
}

func NewOutboxRelay(store OutboxStore, publisher EventPublisher, config OutboxRelayConfig, onError func(error)) (*OutboxRelay, error) {
	if store == nil || publisher == nil || onError == nil {
		return nil, errors.New("Alert Worker outbox relay dependencies are required")
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	if config.BatchSize < 1 || config.BatchSize > 100 || config.PollInterval <= 0 || config.LeaseDuration <= 0 ||
		config.PublishTimeout <= 0 || config.OperationTimeout <= 0 || config.RetryBase <= 0 || config.RetryMax < config.RetryBase {
		return nil, errors.New("Alert Worker outbox relay configuration is invalid")
	}
	maxDuration := time.Duration(math.MaxInt64)
	if config.OperationTimeout > maxDuration-config.PublishTimeout {
		return nil, errors.New("Alert Worker outbox relay configuration is invalid")
	}
	perEventDuration := config.PublishTimeout + config.OperationTimeout
	if perEventDuration > maxDuration/time.Duration(config.BatchSize) {
		return nil, errors.New("Alert Worker outbox relay configuration is invalid")
	}
	minimumLease := time.Duration(config.BatchSize) * perEventDuration
	if config.OperationTimeout > maxDuration-minimumLease || config.LeaseDuration <= minimumLease+config.OperationTimeout {
		return nil, errors.New("Alert Worker outbox lease does not cover bounded batch processing")
	}
	return &OutboxRelay{store: store, publisher: publisher, config: config, onError: onError}, nil
}

func (r *OutboxRelay) Run(ctx context.Context) error {
	if r == nil || r.store == nil || r.publisher == nil || ctx == nil {
		return errors.New("Alert Worker outbox relay is not initialized")
	}
	ticker := time.NewTicker(r.config.PollInterval)
	defer ticker.Stop()
	for {
		if _, err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
			r.onError(err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (r *OutboxRelay) RunOnce(ctx context.Context) (published int, relayErr error) {
	if r == nil || r.store == nil || r.publisher == nil || ctx == nil {
		return 0, errors.New("Alert Worker outbox relay is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	claimID, err := uuid.NewRandom()
	if err != nil {
		return 0, fmt.Errorf("generate Alert Worker outbox claim ID: %w", err)
	}
	now := r.config.Now().UTC()
	if now.IsZero() {
		return 0, errors.New("Alert Worker outbox relay clock returned zero time")
	}
	claimCtx, cancelClaim := context.WithTimeout(ctx, r.config.OperationTimeout)
	events, err := r.store.ClaimPendingWorkerEvents(claimCtx, claimID, now, now.Add(r.config.LeaseDuration), r.config.BatchSize)
	cancelClaim()
	if err != nil {
		return 0, fmt.Errorf("claim Alert Worker outbox events: %w", err)
	}
	if len(events) > r.config.BatchSize {
		return 0, errors.New("Alert Worker outbox store exceeded requested batch size")
	}
	var resultErr error
	for _, event := range events {
		if err := ctx.Err(); err != nil {
			return published, errors.Join(resultErr, err)
		}
		if err := event.Validate(); err != nil {
			resultErr = errors.Join(resultErr, r.retry(ctx, event, claimID, fmt.Errorf("validate Alert Worker event: %w", err)))
			continue
		}
		publishCtx, cancelPublish := context.WithTimeout(ctx, r.config.PublishTimeout)
		err := r.publisher.PublishWithTraceParent(publishCtx, event.EventType, event.ID.String(), event.Body, event.TraceParent)
		cancelPublish()
		if err != nil {
			resultErr = errors.Join(resultErr, r.retry(ctx, event, claimID, fmt.Errorf("publish Alert Worker event %s: %w", event.ID, err)))
			continue
		}
		publishedAt := r.config.Now().UTC()
		if publishedAt.IsZero() {
			resultErr = errors.Join(resultErr, errors.New("Alert Worker outbox relay clock returned zero time"))
			continue
		}
		markCtx, cancelMark := context.WithTimeout(ctx, r.config.OperationTimeout)
		err = r.store.MarkWorkerEventPublished(markCtx, event.ID, claimID, publishedAt)
		cancelMark()
		if err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("mark Alert Worker event %s published: %w", event.ID, err))
			continue
		}
		published++
	}
	return published, resultErr
}

func (r *OutboxRelay) retry(ctx context.Context, event appalert.WorkerOutboxEvent, claimID uuid.UUID, cause error) error {
	now := r.config.Now().UTC()
	if now.IsZero() {
		return errors.Join(cause, errors.New("Alert Worker outbox relay clock returned zero time"))
	}
	nextAttemptAt := now.Add(workerOutboxRetryDelay(r.config.RetryBase, r.config.RetryMax, event.Attempts))
	retryCtx, cancelRetry := context.WithTimeout(ctx, r.config.OperationTimeout)
	err := r.store.ScheduleWorkerEventRetry(retryCtx, event.ID, claimID, nextAttemptAt)
	cancelRetry()
	if err != nil {
		return errors.Join(cause, fmt.Errorf("schedule Alert Worker event retry: %w", err))
	}
	return cause
}

func workerOutboxRetryDelay(base, maximum time.Duration, attempts int32) time.Duration {
	delay := base
	for attempt := int32(1); attempt < attempts && delay < maximum; attempt++ {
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
