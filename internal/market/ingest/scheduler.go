package ingest

import (
	"context"
	"errors"
	"sync"
	"time"
)

// SchedulerConfig bounds the work a scheduler can run or hold in memory.
type SchedulerConfig struct {
	Interval      time.Duration
	Workers       int
	QueueCapacity int
}

// Scheduler runs a recurring poll without creating a goroutine per schedule tick.
type Scheduler struct {
	interval time.Duration
	workers  int
	jobs     chan struct{}
	poll     func(context.Context) error
	onError  func(error)
	errorMu  sync.Mutex

	mu      sync.Mutex
	started bool
}

// NewScheduler creates a scheduler with a fixed worker count and bounded queue.
// Poll errors are passed to onError; they do not stop subsequent polls.
func NewScheduler(config SchedulerConfig, poll func(context.Context) error, onError func(error)) (*Scheduler, error) {
	if config.Interval <= 0 {
		return nil, errors.New("market data poll interval must be positive")
	}
	if config.Workers <= 0 {
		return nil, errors.New("market data poll worker count must be positive")
	}
	if config.QueueCapacity <= 0 {
		return nil, errors.New("market data poll queue capacity must be positive")
	}
	if poll == nil {
		return nil, errors.New("market data poll function is required")
	}
	if onError == nil {
		return nil, errors.New("market data poll error handler is required")
	}
	return &Scheduler{
		interval: config.Interval,
		workers:  config.Workers,
		jobs:     make(chan struct{}, config.QueueCapacity),
		poll:     poll,
		onError:  onError,
	}, nil
}

// Run starts the fixed worker pool and schedules an initial poll followed by
// periodic polls. If work is queued at the next tick, scheduling applies
// backpressure; the ticker coalesces missed ticks rather than growing a backlog.
// Cancellation stops scheduling and passes the canceled context to in-flight
// polls before waiting for workers to exit. Run may be called only once.
func (s *Scheduler) Run(ctx context.Context) error {
	if ctx == nil {
		return errors.New("market data scheduler context is required")
	}

	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return errors.New("market data scheduler can only be run once")
	}
	s.started = true
	s.mu.Unlock()

	workerCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()

	for i := 0; i < s.workers; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			s.work(workerCtx)
		}()
	}
	if err := s.enqueue(workerCtx); err != nil {
		return nil
	}

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-workerCtx.Done():
			return nil
		case <-ticker.C:
			if err := s.enqueue(workerCtx); err != nil {
				return nil
			}
		}
	}
}

func (s *Scheduler) enqueue(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case s.jobs <- struct{}{}:
		return nil
	}
}

func (s *Scheduler) work(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.jobs:
			if ctx.Err() != nil {
				return
			}
			if err := s.poll(ctx); err != nil && ctx.Err() == nil {
				s.errorMu.Lock()
				s.onError(err)
				s.errorMu.Unlock()
			}
		}
	}
}
