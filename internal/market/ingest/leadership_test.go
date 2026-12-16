package ingest

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunAsLeaderRetriesAfterLeadershipLoss(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	locker := &testLeadershipLocker{}
	var workCalls atomic.Int32
	err := RunAsLeader(ctx, locker, time.Millisecond, func(ctx context.Context) error {
		if workCalls.Add(1) == 1 {
			locker.cancelLeader()
			<-ctx.Done()
			return ctx.Err()
		}
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}, func(err error) {
		t.Errorf("unexpected leadership error: %v", err)
	})
	if err != nil {
		t.Fatalf("run as leader: %v", err)
	}
	if got := workCalls.Load(); got != 2 {
		t.Fatalf("leader work calls = %d, want 2 after reacquisition", got)
	}
	if got := locker.attemptCount(); got != 2 {
		t.Fatalf("leadership attempts = %d, want 2", got)
	}
}

func TestRunAsLeaderAllowsOnlyOneConcurrentWorkload(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	locker := &testLeadershipLocker{}
	var active atomic.Int32
	var maximum atomic.Int32
	started := make(chan struct{}, 2)
	var workers sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			results <- RunAsLeader(ctx, locker, time.Millisecond, func(ctx context.Context) error {
				current := active.Add(1)
				for previous := maximum.Load(); current > previous && !maximum.CompareAndSwap(previous, current); previous = maximum.Load() {
				}
				started <- struct{}{}
				<-ctx.Done()
				active.Add(-1)
				return ctx.Err()
			}, func(error) {})
		}()
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("no leader workload started")
	}
	secondStarted := false
	select {
	case <-started:
		secondStarted = true
	case <-time.After(25 * time.Millisecond):
	}
	cancel()
	workers.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Errorf("run as leader: %v", err)
		}
	}
	if got := maximum.Load(); got != 1 {
		t.Fatalf("maximum concurrent leader workloads = %d, want 1", got)
	}
	if secondStarted {
		t.Fatal("a second leader workload started while the first held the lock")
	}
}

func TestRunAsLeaderRetriesAcquisitionErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	locker := &testLeadershipLocker{failures: 1}
	var reported atomic.Int32
	err := RunAsLeader(ctx, locker, time.Millisecond, func(context.Context) error {
		cancel()
		return nil
	}, func(error) {
		reported.Add(1)
	})
	if err != nil {
		t.Fatalf("run as leader: %v", err)
	}
	if got := reported.Load(); got != 1 {
		t.Fatalf("reported acquisition errors = %d, want 1", got)
	}
	if got := locker.attemptCount(); got != 2 {
		t.Fatalf("leadership attempts = %d, want 2", got)
	}
}

func TestRunAsLeaderValidatesArguments(t *testing.T) {
	validLocker := &testLeadershipLocker{}
	validWork := func(context.Context) error { return nil }
	validHandler := func(error) {}
	tests := []struct {
		name string
		call func() error
	}{
		{name: "nil context", call: func() error { return RunAsLeader(nil, validLocker, time.Second, validWork, validHandler) }},
		{name: "nil locker", call: func() error { return RunAsLeader(context.Background(), nil, time.Second, validWork, validHandler) }},
		{name: "invalid interval", call: func() error { return RunAsLeader(context.Background(), validLocker, 0, validWork, validHandler) }},
		{name: "nil work", call: func() error { return RunAsLeader(context.Background(), validLocker, time.Second, nil, validHandler) }},
		{name: "nil error handler", call: func() error { return RunAsLeader(context.Background(), validLocker, time.Second, validWork, nil) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.call(); err == nil {
				t.Fatal("expected invalid arguments to be rejected")
			}
		})
	}
}

type testLeadershipLocker struct {
	mu       sync.Mutex
	held     bool
	attempts int
	failures int
	cancel   context.CancelFunc
}

func (l *testLeadershipLocker) TryAcquire(ctx context.Context) (LeadershipLease, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attempts++
	if l.failures > 0 {
		l.failures--
		return nil, false, errors.New("temporary database failure")
	}
	if l.held {
		return nil, false, nil
	}
	l.held = true
	leaseCtx, cancel := context.WithCancel(ctx)
	l.cancel = cancel
	return &testLeadershipLease{ctx: leaseCtx, locker: l, cancel: cancel}, true, nil
}

func (l *testLeadershipLocker) cancelLeader() {
	l.mu.Lock()
	cancel := l.cancel
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (l *testLeadershipLocker) attemptCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.attempts
}

type testLeadershipLease struct {
	ctx        context.Context
	locker     *testLeadershipLocker
	cancel     context.CancelFunc
	releaseOne sync.Once
}

func (l *testLeadershipLease) Context() context.Context {
	return l.ctx
}

func (l *testLeadershipLease) Release(context.Context) error {
	l.releaseOne.Do(func() {
		l.cancel()
		l.locker.mu.Lock()
		l.locker.held = false
		l.locker.cancel = nil
		l.locker.mu.Unlock()
	})
	return nil
}
