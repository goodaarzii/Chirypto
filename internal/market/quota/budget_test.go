package quota

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestIntervalBudgetSpacesConcurrentWaiters(t *testing.T) {
	const interval = 40 * time.Millisecond
	const waiters = 4
	budget := NewIntervalBudget(interval)
	startedAt := time.Now()

	var workers sync.WaitGroup
	workers.Add(waiters)
	for range waiters {
		go func() {
			defer workers.Done()
			if err := budget.Wait(context.Background()); err != nil {
				t.Errorf("wait for provider budget: %v", err)
			}
		}()
	}
	workers.Wait()

	if elapsed := time.Since(startedAt); elapsed < interval*(waiters-1)-10*time.Millisecond {
		t.Fatalf("concurrent requests completed in %s, expected interval pacing", elapsed)
	}
}

func TestIntervalBudgetWaitCanBeCanceled(t *testing.T) {
	budget := NewIntervalBudget(time.Hour)
	if err := budget.Wait(context.Background()); err != nil {
		t.Fatalf("first budget wait: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	startedAt := time.Now()
	err := budget.Wait(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled budget wait error = %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(startedAt); elapsed > time.Second {
		t.Fatalf("canceled budget wait took %s", elapsed)
	}
}

func TestIntervalBudgetRejectsCanceledContext(t *testing.T) {
	budget := NewIntervalBudget(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := budget.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("budget wait error = %v, want context canceled", err)
	}
	if err := budget.Wait(context.Background()); err != nil {
		t.Fatalf("canceled request consumed the first budget slot: %v", err)
	}
}
