package ingest

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestSchedulerBoundsConcurrencyAndStopsOnCancellation(t *testing.T) {
	var active atomic.Int32
	var maximum atomic.Int32
	poll := func(ctx context.Context) error {
		current := active.Add(1)
		defer active.Add(-1)
		for observed := maximum.Load(); current > observed; observed = maximum.Load() {
			if maximum.CompareAndSwap(observed, current) {
				break
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}

	scheduler, err := NewScheduler(SchedulerConfig{
		Interval: 5 * time.Millisecond, Workers: 2, QueueCapacity: 1,
	}, poll, func(error) {})
	if err != nil {
		t.Fatalf("create scheduler: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- scheduler.Run(ctx) }()
	waitFor(t, func() bool { return active.Load() == 2 })
	time.Sleep(20 * time.Millisecond)
	if got := maximum.Load(); got > 2 {
		t.Fatalf("maximum concurrent polls = %d, want at most 2", got)
	}
	if queued := len(scheduler.jobs); queued > 1 {
		t.Fatalf("queued polls = %d, want at most 1", queued)
	}

	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("run scheduler after cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop after cancellation")
	}
	if err := scheduler.Run(context.Background()); err == nil {
		t.Fatal("second scheduler run should be rejected")
	}
}

func TestSchedulerContinuesAfterPollError(t *testing.T) {
	var failures atomic.Int32
	scheduler, err := NewScheduler(SchedulerConfig{
		Interval: 5 * time.Millisecond, Workers: 1, QueueCapacity: 1,
	}, func(context.Context) error {
		return errors.New("provider unavailable")
	}, func(error) { failures.Add(1) })
	if err != nil {
		t.Fatalf("create scheduler: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- scheduler.Run(ctx) }()
	waitFor(t, func() bool { return failures.Load() >= 3 })
	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("run scheduler after cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop after cancellation")
	}
	if got := failures.Load(); got < 3 {
		t.Fatalf("poll errors reported = %d, want at least 3", got)
	}
}

func TestNewSchedulerValidatesConfiguration(t *testing.T) {
	validConfig := SchedulerConfig{Interval: time.Second, Workers: 1, QueueCapacity: 1}
	validPoll := func(context.Context) error { return nil }
	validOnError := func(error) {}
	tests := []struct {
		name   string
		config SchedulerConfig
		poll   func(context.Context) error
		onErr  func(error)
	}{
		{name: "interval", config: SchedulerConfig{Workers: 1, QueueCapacity: 1}, poll: validPoll, onErr: validOnError},
		{name: "workers", config: SchedulerConfig{Interval: time.Second, QueueCapacity: 1}, poll: validPoll, onErr: validOnError},
		{name: "queue", config: SchedulerConfig{Interval: time.Second, Workers: 1}, poll: validPoll, onErr: validOnError},
		{name: "poll", config: validConfig, onErr: validOnError},
		{name: "error handler", config: validConfig, poll: validPoll},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewScheduler(test.config, test.poll, test.onErr); err == nil {
				t.Fatal("expected invalid scheduler configuration to be rejected")
			}
		})
	}
}

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition was not met before timeout")
}
