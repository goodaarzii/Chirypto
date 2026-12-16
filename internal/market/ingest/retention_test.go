package ingest

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRetentionJobCleanUsesPolicyCutoffsAndBoundedBatches(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	store := &retentionStoreStub{candleDeleted: 12, outboxDeleted: 7}
	job, err := NewRetentionJob(store, DefaultRetentionPolicy(), func() time.Time { return now })
	if err != nil {
		t.Fatalf("create retention job: %v", err)
	}

	result, err := job.Clean(context.Background())
	if err != nil {
		t.Fatalf("clean expired market data: %v", err)
	}
	if result.CandlesDeleted != 12 || result.PublishedOutboxEventsDeleted != 7 {
		t.Fatalf("cleanup result = %+v", result)
	}
	wantCandleCutoff := now.Add(-365 * 24 * time.Hour)
	wantOutboxCutoff := now.Add(-30 * 24 * time.Hour)
	if !store.candleCutoff.Equal(wantCandleCutoff) || !store.outboxCutoff.Equal(wantOutboxCutoff) {
		t.Fatalf("cleanup cutoffs = %s/%s, want %s/%s", store.candleCutoff, store.outboxCutoff, wantCandleCutoff, wantOutboxCutoff)
	}
	if store.candleLimit != 500 || store.outboxLimit != 500 {
		t.Fatalf("cleanup limits = %d/%d, want 500/500", store.candleLimit, store.outboxLimit)
	}
}

func TestRetentionJobAttemptsBothStoresAndPreservesErrors(t *testing.T) {
	candleErr := errors.New("candle database unavailable")
	store := &retentionStoreStub{candleErr: candleErr}
	job, err := NewRetentionJob(store, DefaultRetentionPolicy(), time.Now)
	if err != nil {
		t.Fatalf("create retention job: %v", err)
	}
	_, err = job.Clean(context.Background())
	if !errors.Is(err, candleErr) {
		t.Fatalf("cleanup error = %v, want wrapped candle error", err)
	}
	if !store.candlesCalled || !store.outboxCalled {
		t.Fatalf("cleanup calls = candles:%t outbox:%t; both stores should be attempted", store.candlesCalled, store.outboxCalled)
	}
}

func TestRetentionJobRunCleansImmediatelyAndStopsOnCancellation(t *testing.T) {
	store := &retentionStoreStub{}
	job, err := NewRetentionJob(store, DefaultRetentionPolicy(), time.Now)
	if err != nil {
		t.Fatalf("create retention job: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- job.Run(ctx, func(RetentionResult) {}, func(err error) { t.Errorf("retention cleanup failed: %v", err) })
	}()

	deadline := time.After(time.Second)
	for {
		store.mu.Lock()
		cleaned := store.candlesCalled && store.outboxCalled
		store.mu.Unlock()
		if cleaned {
			break
		}
		select {
		case <-deadline:
			cancel()
			t.Fatal("retention job did not perform its initial cleanup")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("retention job stopped with error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("retention job did not stop after cancellation")
	}
}

func TestNewRetentionJobRejectsInvalidConfiguration(t *testing.T) {
	store := &retentionStoreStub{}
	clock := time.Now
	valid := DefaultRetentionPolicy()
	tests := []struct {
		name   string
		store  RetentionStore
		policy RetentionPolicy
		clock  func() time.Time
		want   string
	}{
		{name: "missing store", policy: valid, clock: clock, want: "store"},
		{name: "zero candle age", store: store, policy: RetentionPolicy{PublishedOutboxAge: valid.PublishedOutboxAge, BatchSize: valid.BatchSize, Interval: valid.Interval}, clock: clock, want: "policy"},
		{name: "oversized batch", store: store, policy: RetentionPolicy{CandleAge: valid.CandleAge, PublishedOutboxAge: valid.PublishedOutboxAge, BatchSize: 1001, Interval: valid.Interval}, clock: clock, want: "policy"},
		{name: "missing clock", store: store, policy: valid, want: "clock"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewRetentionJob(tt.store, tt.policy, tt.clock)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("create retention job error = %v, want message containing %q", err, tt.want)
			}
		})
	}
}

type retentionStoreStub struct {
	mu            sync.Mutex
	candleCutoff  time.Time
	outboxCutoff  time.Time
	candleLimit   int
	outboxLimit   int
	candleDeleted int64
	outboxDeleted int64
	candleErr     error
	outboxErr     error
	candlesCalled bool
	outboxCalled  bool
}

func (s *retentionStoreStub) DeleteExpiredMarketCandles(_ context.Context, cutoff time.Time, limit int) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.candleCutoff, s.candleLimit, s.candlesCalled = cutoff, limit, true
	return s.candleDeleted, s.candleErr
}

func (s *retentionStoreStub) DeletePublishedMarketOutboxEvents(_ context.Context, cutoff time.Time, limit int) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outboxCutoff, s.outboxLimit, s.outboxCalled = cutoff, limit, true
	return s.outboxDeleted, s.outboxErr
}
