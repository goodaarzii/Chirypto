package quota

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Budget coordinates provider request admission for adapters sharing its instance.
type Budget interface {
	Wait(context.Context) error
}

// IntervalBudget spaces requests admitted by one process-local budget instance.
type IntervalBudget struct {
	interval    time.Duration
	mu          sync.Mutex
	nextAllowed time.Time
}

// NewIntervalBudget creates a pacing budget. Non-positive intervals disable pacing.
func NewIntervalBudget(interval time.Duration) *IntervalBudget {
	if interval < 0 {
		interval = 0
	}
	return &IntervalBudget{interval: interval}
}

// Wait reserves the next request slot, returning when it is available or ctx is canceled.
// A canceled wait after reservation conservatively consumes that slot.
func (b *IntervalBudget) Wait(ctx context.Context) error {
	if b == nil {
		return errors.New("provider request budget is not initialized")
	}
	if ctx == nil {
		return errors.New("provider request budget context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.interval == 0 {
		return nil
	}

	now := time.Now()
	b.mu.Lock()
	slot := now
	if b.nextAllowed.After(slot) {
		slot = b.nextAllowed
	}
	b.nextAllowed = slot.Add(b.interval)
	b.mu.Unlock()

	if delay := time.Until(slot); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}
