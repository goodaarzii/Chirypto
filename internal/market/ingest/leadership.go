package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// LeadershipLease represents ownership of the exclusive poll-leader role.
type LeadershipLease interface {
	Context() context.Context
	Release(context.Context) error
}

// LeadershipLocker attempts to acquire the exclusive poll-leader role.
type LeadershipLocker interface {
	TryAcquire(context.Context) (LeadershipLease, bool, error)
}

// RunAsLeader retries leadership acquisition and runs work only while a lease
// is held. A canceled lease context stops work before another instance can take
// over; failures to acquire are reported and retried until the parent is done.
func RunAsLeader(ctx context.Context, locker LeadershipLocker, retryInterval time.Duration, work func(context.Context) error, onError func(error)) error {
	if ctx == nil {
		return errors.New("market data leadership context is required")
	}
	if locker == nil {
		return errors.New("market data leadership locker is required")
	}
	if retryInterval <= 0 {
		return errors.New("market data leadership retry interval must be positive")
	}
	if work == nil {
		return errors.New("market data leader work function is required")
	}
	if onError == nil {
		return errors.New("market data leadership error handler is required")
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		lease, acquired, err := locker.TryAcquire(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			onError(fmt.Errorf("acquire market data leadership: %w", err))
			if !waitForLeadershipRetry(ctx, retryInterval) {
				return nil
			}
			continue
		}
		if !acquired {
			if lease != nil {
				releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				releaseErr := lease.Release(releaseCtx)
				cancel()
				return errors.Join(errors.New("market data leadership locker returned a lease without ownership"), releaseErr)
			}
			if !waitForLeadershipRetry(ctx, retryInterval) {
				return nil
			}
			continue
		}
		if lease == nil {
			return errors.New("market data leadership locker returned an invalid lease")
		}

		leaderCtx := lease.Context()
		if leaderCtx == nil {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			releaseErr := lease.Release(releaseCtx)
			cancel()
			return errors.Join(errors.New("market data leadership lease has no context"), releaseErr)
		}
		workErr := work(leaderCtx)
		leaseErr := leaderCtx.Err()
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		releaseErr := lease.Release(releaseCtx)
		cancel()
		if releaseErr != nil {
			onError(fmt.Errorf("release market data leadership: %w", releaseErr))
		}
		if ctx.Err() != nil {
			return nil
		}
		if leaseErr != nil {
			if releaseErr != nil {
				onError(fmt.Errorf("market data leadership ended after lease cancellation: %w", leaseErr))
			}
			if !waitForLeadershipRetry(ctx, retryInterval) {
				return nil
			}
			continue
		}
		if releaseErr != nil {
			return releaseErr
		}
		if workErr != nil {
			return fmt.Errorf("run market data leader work: %w", workErr)
		}
		return errors.New("market data leader work stopped before cancellation")
	}
}

func waitForLeadershipRetry(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}
