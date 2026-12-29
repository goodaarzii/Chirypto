package alertworker

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type Delivery interface {
	Subject() string
	Data() []byte
	DeliveryCount() uint64
	Ack(context.Context) error
	NakWithDelay(time.Duration) error
	Term() error
}

type PullConsumer interface {
	Fetch(context.Context, int, time.Duration) ([]Delivery, error)
}

type ProcessingOutcome uint8

const (
	ProcessingSucceeded ProcessingOutcome = iota + 1
	ProcessingFailed
	ProcessingCanceled
)

type RetryOutcome uint8

const (
	RetryScheduled RetryOutcome = iota + 1
	RetryFailed
	RetryDeadLettered
)

type AcknowledgementOutcome uint8

const (
	AcknowledgementSucceeded AcknowledgementOutcome = iota + 1
	AcknowledgementFailed
)

type MetricsObserver interface {
	ObserveProcessing(time.Duration, ProcessingOutcome)
	ObserveRetry(RetryOutcome)
	ObserveAcknowledgement(AcknowledgementOutcome)
}

type WorkerConfig struct {
	BatchSize             int
	FetchWait             time.Duration
	RetryDelay            time.Duration
	RetryMax              time.Duration
	MaxDeliveryAttempts   uint64
	ProcessTimeout        time.Duration
	AckTimeout            time.Duration
	ErrorBackoff          time.Duration
	InboxRetention        time.Duration
	InboxCleanupInterval  time.Duration
	InboxCleanupBatchSize int
	Now                   func() time.Time
}

func DefaultWorkerConfig() WorkerConfig {
	return WorkerConfig{
		BatchSize: 10, FetchWait: 2 * time.Second, RetryDelay: 5 * time.Second,
		RetryMax: 5 * time.Minute, MaxDeliveryAttempts: 12,
		ProcessTimeout: 20 * time.Second, AckTimeout: 5 * time.Second, ErrorBackoff: time.Second,
		InboxRetention: 90 * 24 * time.Hour, InboxCleanupInterval: 6 * time.Hour,
		InboxCleanupBatchSize: 1000, Now: time.Now,
	}
}

type Worker struct {
	consumer  PullConsumer
	processor *Processor
	config    WorkerConfig
	onError   func(error)
	metrics   MetricsObserver
}

func NewWorker(consumer PullConsumer, processor *Processor, config WorkerConfig, onError func(error), metrics ...MetricsObserver) (*Worker, error) {
	if consumer == nil || processor == nil || onError == nil || config.BatchSize < 1 || config.BatchSize > 100 ||
		config.FetchWait <= 0 || config.FetchWait > 30*time.Second || config.RetryDelay <= 0 ||
		config.RetryMax < config.RetryDelay || config.MaxDeliveryAttempts < 1 ||
		config.ProcessTimeout <= 0 || config.AckTimeout <= 0 || config.ErrorBackoff <= 0 || config.InboxRetention <= 0 ||
		config.InboxCleanupInterval <= 0 || config.InboxCleanupBatchSize < 1 || config.InboxCleanupBatchSize > 10000 || len(metrics) > 1 {
		return nil, errors.New("alert worker configuration is invalid")
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	var metricsObserver MetricsObserver
	if len(metrics) == 1 {
		metricsObserver = metrics[0]
	}
	return &Worker{consumer: consumer, processor: processor, config: config, onError: onError, metrics: metricsObserver}, nil
}

func (w *Worker) Run(ctx context.Context) error {
	if w == nil || w.consumer == nil || w.processor == nil {
		return errors.New("alert worker is not initialized")
	}
	if ctx == nil {
		return errors.New("alert worker context is required")
	}
	var lastInboxCleanup time.Time
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		now := w.config.Now().UTC()
		if now.IsZero() {
			return errors.New("alert worker clock returned zero time")
		}
		if lastInboxCleanup.IsZero() || now.Sub(lastInboxCleanup) >= w.config.InboxCleanupInterval {
			cleanupCtx, cancelCleanup := context.WithTimeout(ctx, w.config.AckTimeout)
			_, cleanupErr := w.processor.CleanupEventInbox(cleanupCtx, now.Add(-w.config.InboxRetention), w.config.InboxCleanupBatchSize)
			cancelCleanup()
			lastInboxCleanup = now
			if cleanupErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				w.onError(fmt.Errorf("clean up alert worker inbox: %w", cleanupErr))
			}
		}
		deliveries, err := w.consumer.Fetch(ctx, w.config.BatchSize, w.config.FetchWait)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			w.onError(fmt.Errorf("fetch alert worker events: %w", err))
			if !wait(ctx, w.config.ErrorBackoff) {
				return nil
			}
			continue
		}
		if len(deliveries) > w.config.BatchSize {
			return errors.New("alert worker consumer exceeded the requested batch size")
		}
		for _, delivery := range deliveries {
			if delivery == nil {
				w.onError(errors.New("alert worker consumer returned a nil delivery"))
				continue
			}
			if !w.processDelivery(ctx, delivery) {
				return nil
			}
		}
	}
}

func (w *Worker) processDelivery(ctx context.Context, delivery Delivery) bool {
	eventCtx := ctx
	finishTrace := func(error) {}
	if traced, ok := delivery.(interface {
		TraceContext() context.Context
		FinishTrace(error)
	}); ok {
		if tracedCtx := traced.TraceContext(); tracedCtx != nil {
			eventCtx = tracedCtx
		}
		finishTrace = traced.FinishTrace
	}
	var traceErr error
	defer func() { finishTrace(traceErr) }()
	if err := ctx.Err(); err != nil {
		traceErr = err
		return false
	}
	subject, body := delivery.Subject(), delivery.Data()
	processCtx, cancelProcess := context.WithTimeout(eventCtx, w.config.ProcessTimeout)
	processStarted := time.Now()
	processErr := w.processor.Process(processCtx, subject, body)
	processDuration := time.Since(processStarted)
	cancelProcess()
	if processErr != nil {
		traceErr = processErr
		if ctx.Err() != nil {
			w.observeProcessing(processDuration, ProcessingCanceled)
			return false
		}
		w.observeProcessing(processDuration, ProcessingFailed)
		deliveryCount := delivery.DeliveryCount()
		if deliveryCount == 0 {
			deliveryCount = 1
		}
		if deliveryCount >= w.config.MaxDeliveryAttempts {
			deadLetterCtx, cancelDeadLetter := context.WithTimeout(ctx, w.config.AckTimeout)
			deadLetterErr := w.processor.DeadLetter(deadLetterCtx, subject, body, deliveryCount, workerFailureCode(processErr), w.config.Now().UTC())
			cancelDeadLetter()
			if deadLetterErr == nil {
				if termErr := delivery.Term(); termErr == nil {
					w.observeRetry(RetryDeadLettered)
					w.onError(processErr)
					return true
				} else {
					deadLetterErr = fmt.Errorf("terminate dead-lettered alert event: %w", termErr)
				}
			}
			if nakErr := delivery.NakWithDelay(w.config.RetryMax); nakErr != nil {
				w.observeRetry(RetryFailed)
				traceErr = errors.Join(processErr, deadLetterErr, nakErr)
				w.onError(errors.Join(processErr, deadLetterErr, fmt.Errorf("negative acknowledge failed alert event: %w", nakErr)))
			} else {
				w.observeRetry(RetryScheduled)
				traceErr = errors.Join(processErr, deadLetterErr)
				w.onError(errors.Join(processErr, deadLetterErr))
			}
			return true
		}
		delay := retryDelay(w.config.RetryDelay, w.config.RetryMax, deliveryCount)
		if nakErr := delivery.NakWithDelay(delay); nakErr != nil {
			w.observeRetry(RetryFailed)
			traceErr = errors.Join(processErr, nakErr)
			w.onError(errors.Join(processErr, fmt.Errorf("negatively acknowledge alert event: %w", nakErr)))
		} else {
			w.observeRetry(RetryScheduled)
			w.onError(processErr)
		}
		return true
	}
	w.observeProcessing(processDuration, ProcessingSucceeded)
	ackCtx, cancelAck := context.WithTimeout(eventCtx, w.config.AckTimeout)
	if err := delivery.Ack(ackCtx); err != nil {
		traceErr = err
		w.observeAcknowledgement(AcknowledgementFailed)
		w.onError(fmt.Errorf("acknowledge alert worker event: %w", err))
	} else {
		w.observeAcknowledgement(AcknowledgementSucceeded)
	}
	cancelAck()
	return true
}

func (w *Worker) observeProcessing(duration time.Duration, outcome ProcessingOutcome) {
	if w.metrics != nil {
		w.metrics.ObserveProcessing(duration, outcome)
	}
}

func (w *Worker) observeRetry(outcome RetryOutcome) {
	if w.metrics != nil {
		w.metrics.ObserveRetry(outcome)
	}
}

func (w *Worker) observeAcknowledgement(outcome AcknowledgementOutcome) {
	if w.metrics != nil {
		w.metrics.ObserveAcknowledgement(outcome)
	}
}

func workerFailureCode(err error) string {
	if errors.Is(err, ErrInvalidEvent) {
		return "invalid_event"
	}
	if errors.Is(err, ErrEventIdentityConflict) {
		return "event_identity_conflict"
	}
	return "processing_failed"
}

func retryDelay(base, maximum time.Duration, deliveryCount uint64) time.Duration {
	delay := base
	for attempt := uint64(1); attempt < deliveryCount && delay < maximum; attempt++ {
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

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
