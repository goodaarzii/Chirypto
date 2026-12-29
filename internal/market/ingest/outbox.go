package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const maxQuoteEventBodyBytes = 64 * 1024

type ClaimedQuoteEvent struct {
	Event    QuoteEvent
	Attempts int32
}

type QuoteOutboxStore interface {
	ClaimPendingQuoteEvents(context.Context, uuid.UUID, time.Time, time.Time, int) ([]ClaimedQuoteEvent, error)
	MarkQuoteEventPublished(context.Context, uuid.UUID, uuid.UUID, time.Time) error
	ScheduleQuoteEventRetry(context.Context, uuid.UUID, uuid.UUID, time.Time) error
}

type QuoteEventPublisher interface {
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
	store     QuoteOutboxStore
	publisher QuoteEventPublisher
	config    OutboxRelayConfig
	onError   func(error)
	metrics   MetricsObserver
}

func NewOutboxRelay(store QuoteOutboxStore, publisher QuoteEventPublisher, config OutboxRelayConfig, onError func(error), metrics ...MetricsObserver) (*OutboxRelay, error) {
	if store == nil {
		return nil, errors.New("market quote outbox store is required")
	}
	if publisher == nil {
		return nil, errors.New("market quote event publisher is required")
	}
	if onError == nil {
		return nil, errors.New("market quote outbox error handler is required")
	}
	if len(metrics) > 1 {
		return nil, errors.New("at most one market metrics observer may be configured")
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	if config.BatchSize <= 0 || config.BatchSize > 100 || config.PollInterval <= 0 || config.LeaseDuration <= 0 ||
		config.PublishTimeout <= 0 || config.OperationTimeout <= 0 || config.RetryBase <= 0 || config.RetryMax < config.RetryBase {
		return nil, errors.New("invalid market quote outbox relay configuration")
	}
	maxDuration := time.Duration(1<<63 - 1)
	if config.OperationTimeout > maxDuration-config.PublishTimeout {
		return nil, errors.New("invalid market quote outbox relay configuration")
	}
	perEventDuration := config.PublishTimeout + config.OperationTimeout
	if perEventDuration > maxDuration/time.Duration(config.BatchSize) {
		return nil, errors.New("invalid market quote outbox relay configuration")
	}
	minimumLease := time.Duration(config.BatchSize) * perEventDuration
	if config.OperationTimeout > maxDuration-minimumLease {
		return nil, errors.New("invalid market quote outbox relay configuration")
	}
	minimumLease += config.OperationTimeout
	if config.LeaseDuration <= minimumLease {
		return nil, errors.New("market quote outbox lease must exceed the maximum batch processing time")
	}
	var metricsObserver MetricsObserver
	if len(metrics) == 1 {
		metricsObserver = metrics[0]
	}
	return &OutboxRelay{store: store, publisher: publisher, config: config, onError: onError, metrics: metricsObserver}, nil
}

func (r *OutboxRelay) Run(ctx context.Context) error {
	if r == nil || r.store == nil || r.publisher == nil {
		return errors.New("market quote outbox relay is not initialized")
	}
	if ctx == nil {
		return errors.New("market quote outbox relay context is required")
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
	if r == nil || r.store == nil || r.publisher == nil {
		return 0, errors.New("market quote outbox relay is not initialized")
	}
	if ctx == nil {
		return 0, errors.New("market quote outbox relay context is required")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	started := time.Now()
	defer func() {
		if r.metrics != nil {
			r.metrics.ObserveOutboxRelay(time.Since(started), published, relayErr)
		}
	}()
	claimID, err := uuid.NewRandom()
	if err != nil {
		return 0, fmt.Errorf("generate market quote outbox claim ID: %w", err)
	}
	now := r.config.Now().UTC()
	if now.IsZero() {
		return 0, errors.New("market quote outbox relay clock returned zero time")
	}
	claimCtx, cancelClaim := context.WithTimeout(ctx, r.config.OperationTimeout)
	events, err := r.store.ClaimPendingQuoteEvents(claimCtx, claimID, now, now.Add(r.config.LeaseDuration), r.config.BatchSize)
	cancelClaim()
	if err != nil {
		return 0, fmt.Errorf("claim pending market quote events: %w", err)
	}
	if len(events) > r.config.BatchSize {
		return 0, errors.New("market quote outbox store returned more events than requested")
	}

	var resultErr error
	for _, pending := range events {
		if err := ctx.Err(); err != nil {
			return published, errors.Join(resultErr, err)
		}
		if err := pending.Event.Validate(); err != nil {
			resultErr = errors.Join(resultErr, r.retry(ctx, pending, claimID, fmt.Errorf("validate claimed market quote event: %w", err)))
			continue
		}
		publishCtx, cancelPublish := context.WithTimeout(ctx, r.config.PublishTimeout)
		err := r.publisher.PublishWithTraceParent(publishCtx, pending.Event.EventType, pending.Event.ID.String(), pending.Event.Body, pending.Event.TraceParent)
		cancelPublish()
		if err != nil {
			resultErr = errors.Join(resultErr, r.retry(ctx, pending, claimID, fmt.Errorf("publish market quote event %s: %w", pending.Event.ID, err)))
			continue
		}
		publishedAt := r.config.Now().UTC()
		if publishedAt.IsZero() {
			resultErr = errors.Join(resultErr, errors.New("market quote outbox relay clock returned zero time"))
			continue
		}
		markCtx, cancelMark := context.WithTimeout(ctx, r.config.OperationTimeout)
		err = r.store.MarkQuoteEventPublished(markCtx, pending.Event.ID, claimID, publishedAt)
		cancelMark()
		if err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("mark market quote event %s published: %w", pending.Event.ID, err))
			continue
		}
		published++
	}
	return published, resultErr
}

func (r *OutboxRelay) retry(ctx context.Context, pending ClaimedQuoteEvent, claimID uuid.UUID, cause error) error {
	now := r.config.Now().UTC()
	if now.IsZero() {
		return errors.Join(cause, errors.New("market quote outbox relay clock returned zero time"))
	}
	nextAttemptAt := now.Add(retryDelay(r.config.RetryBase, r.config.RetryMax, pending.Attempts))
	retryCtx, cancelRetry := context.WithTimeout(ctx, r.config.OperationTimeout)
	err := r.store.ScheduleQuoteEventRetry(retryCtx, pending.Event.ID, claimID, nextAttemptAt)
	cancelRetry()
	if err != nil {
		return errors.Join(cause, fmt.Errorf("schedule market quote event retry: %w", err))
	}
	if r.metrics != nil {
		r.metrics.RecordOutboxRetry()
	}
	return cause
}

func retryDelay(base, maximum time.Duration, attempts int32) time.Duration {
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
