package alert

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound              = errors.New("alert rule not found")
	ErrInvalidInput          = errors.New("invalid alert rule input")
	ErrAssetNotFound         = errors.New("alert asset not found")
	ErrLimitReached          = errors.New("alert rule limit reached")
	ErrIdempotencyConflict   = errors.New("alert create idempotency key was reused with different input")
	ErrEventIdentityConflict = errors.New("alert event ID was reused with different content")
	ErrUnavailable           = errors.New("alert service unavailable")
)

const (
	MaximumRulesPerUser    = 100
	DefaultPageSize        = 50
	MaximumPageSize        = 100
	MaximumPageOffset      = 10000
	DefaultCooldownSeconds = 300
	MinimumCooldownSeconds = 60
	MaximumCooldownSeconds = 86400
)

type RuleType string

const (
	PriceAbove  RuleType = "price_above"
	PriceBelow  RuleType = "price_below"
	PercentUp   RuleType = "percent_up"
	PercentDown RuleType = "percent_down"
)

func (t RuleType) Valid() bool {
	switch t {
	case PriceAbove, PriceBelow, PercentUp, PercentDown:
		return true
	default:
		return false
	}
}

type Rule struct {
	ID              uuid.UUID
	OwnerID         uuid.UUID
	AssetID         uuid.UUID
	Type            RuleType
	Threshold       string
	QuoteCurrency   string
	CooldownSeconds int32
	Revision        int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type RuleInput struct {
	AssetID         uuid.UUID
	Type            RuleType
	Threshold       string
	CooldownSeconds int32
}

type Trigger struct {
	ID                       uuid.UUID
	NotificationID           uuid.UUID
	AlertRuleID              uuid.UUID
	OwnerID                  uuid.UUID
	AssetID                  uuid.UUID
	RuleType                 RuleType
	RuleRevision             int64
	QuoteCurrency            string
	ProviderID               string
	QuoteEventID             uuid.UUID
	ConditionWindowEventID   uuid.UUID
	Threshold                string
	Price                    string
	PercentChange            string
	ReferenceClose           string
	ReferenceCloseTime       *time.Time
	ReferenceProviderAssetID string
	TriggeredAt              time.Time
	DetectedAt               time.Time
}

type Repository interface {
	List(context.Context, uuid.UUID, int32, int32) ([]Rule, int64, error)
	FindByIdempotencyKey(context.Context, uuid.UUID, uuid.UUID, RuleInput) (Rule, bool, error)
	ListTriggerHistory(context.Context, uuid.UUID, uuid.UUID, int32, int32) ([]TriggerHistoryEntry, int64, error)
	ApplyWorkerEvent(context.Context, AlertWorkerEvent, [32]byte, time.Time) error
	Create(context.Context, uuid.UUID, uuid.UUID, RuleInput, time.Time) (Rule, error)
	Update(context.Context, uuid.UUID, uuid.UUID, RuleInput, time.Time) (Rule, bool, error)
	Delete(context.Context, uuid.UUID, uuid.UUID, time.Time) (bool, error)
}

type AssetValidator interface {
	AssetExists(context.Context, string) (bool, error)
}
