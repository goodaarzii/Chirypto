package alertworker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/market"
)

var (
	ErrInvalidEvent            = errors.New("alert worker event is invalid")
	ErrReferenceLookupRequired = errors.New("daily alert reference lookup is required")
	ErrEventIdentityConflict   = errors.New("alert worker event ID was reused with different content")
)

type EventStore interface {
	ApplyRuleChange(context.Context, appalert.RuleChangeEvent, EventIdentity, time.Time) error
	WasProcessed(context.Context, EventIdentity) (bool, error)
	HasActivePercentRules(context.Context, uuid.UUID, string) (bool, error)
	ProcessQuote(context.Context, EventIdentity, market.Quote, *market.Candle, bool, *RuleEvaluator) error
	CleanupEventInbox(context.Context, time.Time, int) (int64, error)
	DeadLetter(context.Context, DeadLetterRecord) error
}

type DeadLetterRecord struct {
	ID             uuid.UUID
	EventID        uuid.UUID
	Subject        string
	BodySHA256     [sha256.Size]byte
	DeliveryCount  uint32
	FailureCode    string
	DeadLetteredAt time.Time
}

type CandleReferenceProvider interface {
	GetDailyReferenceCandle(context.Context, uuid.UUID, market.ProviderID, time.Time) (market.Candle, bool, error)
}

type EventIdentity struct {
	EventID     uuid.UUID
	Subject     string
	BodySHA256  [sha256.Size]byte
	ProcessedAt time.Time
}

type Processor struct {
	store      EventStore
	references CandleReferenceProvider
	evaluator  *RuleEvaluator
	now        func() time.Time
}

func NewProcessor(store EventStore, references CandleReferenceProvider, now func() time.Time) (*Processor, error) {
	if store == nil || now == nil {
		return nil, errors.New("alert worker event processor dependencies are required")
	}
	return &Processor{store: store, references: references, evaluator: NewRuleEvaluator(), now: now}, nil
}

func (p *Processor) Process(ctx context.Context, subject string, body []byte) error {
	if p == nil || p.store == nil || ctx == nil || subject == "" || len(body) == 0 || len(body) > 64*1024 {
		return ErrInvalidEvent
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var header struct {
		EventType string `json:"event_type"`
	}
	if err := json.Unmarshal(body, &header); err != nil || header.EventType != subject {
		return ErrInvalidEvent
	}
	switch header.EventType {
	case market.QuoteUpdatedEventType:
		event, err := market.DecodeQuoteUpdatedEvent(body)
		if err != nil {
			return fmt.Errorf("decode market quote event: %w", errors.Join(ErrInvalidEvent, err))
		}
		if subject != market.QuoteUpdatedEventType {
			return ErrInvalidEvent
		}
		identity, err := p.eventIdentity(event.EventID, subject, body)
		if err != nil {
			return err
		}
		processed, err := p.store.WasProcessed(ctx, identity)
		if err != nil {
			return fmt.Errorf("check market quote deduplication: %w", err)
		}
		if processed {
			return nil
		}
		var reference *market.Candle
		referenceResolved := event.Quote.Freshness != market.FreshnessFresh
		if !referenceResolved {
			needsReference, err := p.store.HasActivePercentRules(ctx, event.Quote.AssetID, event.Quote.QuoteCurrency)
			if err != nil {
				return fmt.Errorf("check percentage alert projections: %w", err)
			}
			if needsReference {
				if p.references == nil {
					return errors.New("percentage alert reference provider is unavailable")
				}
				candle, found, err := p.references.GetDailyReferenceCandle(ctx, event.Quote.AssetID, event.Quote.ProviderID, event.Quote.EventTime)
				if err != nil {
					return fmt.Errorf("load daily percentage reference: %w", err)
				}
				if found {
					reference = &candle
				}
				referenceResolved = true
			}
		}
		if err := p.store.ProcessQuote(ctx, identity, event.Quote, reference, referenceResolved, p.evaluator); err != nil {
			return fmt.Errorf("process market quote event: %w", err)
		}
		return nil
	case appalert.RuleUpsertedEventType, appalert.RuleDeletedEventType:
		event, err := appalert.DecodeRuleChangeEvent(body)
		if err != nil {
			return fmt.Errorf("decode alert rule event: %w", errors.Join(ErrInvalidEvent, err))
		}
		if event.EventType != subject {
			return ErrInvalidEvent
		}
		identity, err := p.eventIdentity(event.EventID, subject, body)
		if err != nil {
			return err
		}
		projectedAt := identity.ProcessedAt
		if projectedAt.Before(event.OccurredAt) {
			projectedAt = event.OccurredAt
		}
		if err := p.store.ApplyRuleChange(ctx, event, identity, projectedAt); err != nil {
			return fmt.Errorf("apply alert rule projection: %w", err)
		}
		return nil
	default:
		return ErrInvalidEvent
	}
}

func (p *Processor) eventIdentity(eventID uuid.UUID, subject string, body []byte) (EventIdentity, error) {
	processedAt := p.now().UTC()
	if processedAt.IsZero() {
		return EventIdentity{}, errors.New("alert worker clock returned zero time")
	}
	return EventIdentity{
		EventID: eventID, Subject: subject, BodySHA256: sha256.Sum256(body), ProcessedAt: processedAt,
	}, nil
}

func (p *Processor) CleanupEventInbox(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	if p == nil || p.store == nil || ctx == nil || cutoff.IsZero() || batchSize < 1 || batchSize > 10000 {
		return 0, errors.New("alert worker inbox cleanup request is invalid")
	}
	return p.store.CleanupEventInbox(ctx, cutoff.UTC(), batchSize)
}

func (p *Processor) DeadLetter(ctx context.Context, subject string, body []byte, deliveryCount uint64, failureCode string, deadLetteredAt time.Time) error {
	if p == nil || p.store == nil || ctx == nil || subject == "" || deliveryCount == 0 || deadLetteredAt.IsZero() {
		return errors.New("Alert Worker dead-letter request is invalid")
	}
	if deliveryCount > uint64(^uint32(0)) {
		deliveryCount = uint64(^uint32(0))
	}
	var envelope struct {
		EventID string `json:"event_id"`
	}
	_ = json.Unmarshal(body, &envelope)
	eventID, err := uuid.Parse(envelope.EventID)
	if err != nil || eventID.String() != envelope.EventID {
		eventID = uuid.Nil
	}
	digest := sha256.Sum256(body)
	deadLetterID := uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprintf("alert-dead-letter:%s:%x", subject, digest)))
	return p.store.DeadLetter(ctx, DeadLetterRecord{
		ID: deadLetterID, EventID: eventID, Subject: subject, BodySHA256: digest,
		DeliveryCount: uint32(deliveryCount), FailureCode: failureCode, DeadLetteredAt: deadLetteredAt.UTC(),
	})
}
