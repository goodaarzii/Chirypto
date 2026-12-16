package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	retentionBatchSize = 500
	retentionInterval  = 24 * time.Hour
)

type RetentionPolicy struct {
	CandleAge          time.Duration
	PublishedOutboxAge time.Duration
	BatchSize          int
	Interval           time.Duration
}

func DefaultRetentionPolicy() RetentionPolicy {
	return RetentionPolicy{
		CandleAge:          365 * 24 * time.Hour,
		PublishedOutboxAge: 30 * 24 * time.Hour,
		BatchSize:          retentionBatchSize,
		Interval:           retentionInterval,
	}
}

type RetentionResult struct {
	CandlesDeleted               int64
	PublishedOutboxEventsDeleted int64
}

type RetentionStore interface {
	DeleteExpiredMarketCandles(context.Context, time.Time, int) (int64, error)
	DeletePublishedMarketOutboxEvents(context.Context, time.Time, int) (int64, error)
}

type RetentionJob struct {
	store  RetentionStore
	policy RetentionPolicy
	clock  func() time.Time
}

func NewRetentionJob(store RetentionStore, policy RetentionPolicy, clock func() time.Time) (*RetentionJob, error) {
	if store == nil {
		return nil, errors.New("market retention store is required")
	}
	if policy.CandleAge <= 0 || policy.PublishedOutboxAge <= 0 || policy.BatchSize <= 0 || policy.BatchSize > 1000 || policy.Interval <= 0 {
		return nil, errors.New("market retention policy is invalid")
	}
	if clock == nil {
		return nil, errors.New("market retention clock is required")
	}
	return &RetentionJob{store: store, policy: policy, clock: clock}, nil
}

func (j *RetentionJob) Clean(ctx context.Context) (RetentionResult, error) {
	if j == nil || j.store == nil {
		return RetentionResult{}, errors.New("market retention job is not initialized")
	}
	if ctx == nil {
		return RetentionResult{}, errors.New("market retention context is required")
	}
	if err := ctx.Err(); err != nil {
		return RetentionResult{}, err
	}
	now := j.clock().UTC()
	if now.IsZero() {
		return RetentionResult{}, errors.New("market retention clock returned zero time")
	}
	candlesDeleted, candleErr := j.store.DeleteExpiredMarketCandles(ctx, now.Add(-j.policy.CandleAge), j.policy.BatchSize)
	outboxDeleted, outboxErr := j.store.DeletePublishedMarketOutboxEvents(ctx, now.Add(-j.policy.PublishedOutboxAge), j.policy.BatchSize)
	result := RetentionResult{CandlesDeleted: candlesDeleted, PublishedOutboxEventsDeleted: outboxDeleted}
	if err := errors.Join(candleErr, outboxErr); err != nil {
		return result, fmt.Errorf("clean expired market data: %w", err)
	}
	return result, nil
}

// Run performs an immediate bounded cleanup and repeats it at the policy interval.
// A failed pass is reported and retried on the next interval; it does not stop
// Market Data ingestion or outbox delivery.
func (j *RetentionJob) Run(ctx context.Context, onResult func(RetentionResult), onError func(error)) error {
	if j == nil || j.store == nil {
		return errors.New("market retention job is not initialized")
	}
	if ctx == nil {
		return errors.New("market retention context is required")
	}
	if onResult == nil || onError == nil {
		return errors.New("market retention error handler is required")
	}
	ticker := time.NewTicker(j.policy.Interval)
	defer ticker.Stop()
	cleanup := func() {
		result, err := j.Clean(ctx)
		if err != nil && ctx.Err() == nil {
			onError(err)
		} else if err == nil {
			onResult(result)
		}
	}
	cleanup()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			cleanup()
		}
	}
}
