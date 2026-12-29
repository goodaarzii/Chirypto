package alert

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const (
	RuleUpsertedEventType = "app.alert_rule.upserted.v1"
	RuleDeletedEventType  = "app.alert_rule.deleted.v1"
	PublicAPIProducer     = "public-api"
	maximumRuleEventBytes = 64 * 1024
)

type RuleOutboxEvent struct {
	ID          uuid.UUID
	EventType   string
	OccurredAt  time.Time
	Body        []byte
	TraceParent string
	Attempts    int32
}

type RuleChangeEvent struct {
	EventID     uuid.UUID
	EventType   string
	OccurredAt  time.Time
	AlertRuleID uuid.UUID
	OwnerID     uuid.UUID
	Revision    int64
	Rule        Rule
	DeletedAt   time.Time
}

type ruleEventEnvelope struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	SchemaVersion int             `json:"schema_version"`
	OccurredAt    time.Time       `json:"occurred_at"`
	Producer      string          `json:"producer"`
	CorrelationID string          `json:"correlation_id"`
	CausationID   string          `json:"causation_id,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

type ruleUpsertedPayload struct {
	AlertRuleID     uuid.UUID `json:"alert_rule_id"`
	OwnerID         uuid.UUID `json:"owner_id"`
	Revision        int64     `json:"revision"`
	AssetID         uuid.UUID `json:"asset_id"`
	RuleType        RuleType  `json:"rule_type"`
	Threshold       string    `json:"threshold"`
	QuoteCurrency   string    `json:"quote_currency"`
	CooldownSeconds int32     `json:"cooldown_seconds"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type ruleDeletedPayload struct {
	AlertRuleID uuid.UUID `json:"alert_rule_id"`
	OwnerID     uuid.UUID `json:"owner_id"`
	Revision    int64     `json:"revision"`
	DeletedAt   time.Time `json:"deleted_at"`
}

func NewRuleUpsertedEvent(eventID uuid.UUID, rule Rule) (RuleOutboxEvent, error) {
	if eventID == uuid.Nil {
		return RuleOutboxEvent{}, errors.New("alert rule event ID is required")
	}
	if err := validateRule(rule); err != nil {
		return RuleOutboxEvent{}, err
	}
	return newRuleOutboxEvent(eventID, RuleUpsertedEventType, rule.UpdatedAt, rule.ID.String(), ruleUpsertedPayload{
		AlertRuleID: rule.ID, OwnerID: rule.OwnerID, Revision: rule.Revision, AssetID: rule.AssetID,
		RuleType: rule.Type, Threshold: rule.Threshold, QuoteCurrency: rule.QuoteCurrency,
		CooldownSeconds: rule.CooldownSeconds, CreatedAt: rule.CreatedAt.UTC(), UpdatedAt: rule.UpdatedAt.UTC(),
	})
}

func NewRuleDeletedEvent(eventID uuid.UUID, rule Rule, deletedAt time.Time) (RuleOutboxEvent, error) {
	if eventID == uuid.Nil || deletedAt.IsZero() {
		return RuleOutboxEvent{}, errors.New("alert rule deletion event identity and time are required")
	}
	if rule.ID == uuid.Nil || rule.OwnerID == uuid.Nil || rule.Revision < 2 || rule.CreatedAt.IsZero() || rule.UpdatedAt.IsZero() ||
		!rule.UpdatedAt.Equal(deletedAt) || deletedAt.Before(rule.CreatedAt) {
		return RuleOutboxEvent{}, errors.New("alert rule deletion event fields are invalid")
	}
	return newRuleOutboxEvent(eventID, RuleDeletedEventType, deletedAt, rule.ID.String(), ruleDeletedPayload{
		AlertRuleID: rule.ID, OwnerID: rule.OwnerID, Revision: rule.Revision, DeletedAt: deletedAt.UTC(),
	})
}

func (e RuleOutboxEvent) Validate() error {
	change, err := DecodeRuleChangeEvent(e.Body)
	if err != nil {
		return err
	}
	if change.EventID != e.ID || change.EventType != e.EventType || !change.OccurredAt.Equal(e.OccurredAt) {
		return errors.New("alert rule outbox event metadata is inconsistent")
	}
	return nil
}

func DecodeRuleChangeEvent(body []byte) (RuleChangeEvent, error) {
	if len(body) == 0 || len(body) > maximumRuleEventBytes {
		return RuleChangeEvent{}, errors.New("alert rule event body size is invalid")
	}
	var envelope ruleEventEnvelope
	if err := decodeStrictRuleJSON(body, &envelope); err != nil {
		return RuleChangeEvent{}, errors.New("alert rule event envelope is invalid")
	}
	eventID, err := uuid.Parse(envelope.EventID)
	if err != nil || eventID == uuid.Nil || envelope.EventID != eventID.String() ||
		(envelope.EventType != RuleUpsertedEventType && envelope.EventType != RuleDeletedEventType) ||
		envelope.SchemaVersion != 1 || envelope.OccurredAt.IsZero() || envelope.Producer != PublicAPIProducer ||
		!validCorrelationID(envelope.CorrelationID) ||
		(envelope.CausationID != "" && !validCorrelationID(envelope.CausationID)) {
		return RuleChangeEvent{}, errors.New("alert rule event envelope fields are invalid")
	}
	change := RuleChangeEvent{EventID: eventID, EventType: envelope.EventType, OccurredAt: envelope.OccurredAt.UTC()}
	switch envelope.EventType {
	case RuleUpsertedEventType:
		var payload ruleUpsertedPayload
		if err := decodeStrictRuleJSON(envelope.Payload, &payload); err != nil {
			return RuleChangeEvent{}, errors.New("alert rule upsert payload is invalid")
		}
		if payload.AlertRuleID == uuid.Nil || envelope.CorrelationID != payload.AlertRuleID.String() ||
			!envelope.OccurredAt.Equal(payload.UpdatedAt) {
			return RuleChangeEvent{}, errors.New("alert rule upsert payload identity is inconsistent")
		}
		rule := Rule{
			ID: payload.AlertRuleID, OwnerID: payload.OwnerID, AssetID: payload.AssetID, Type: payload.RuleType,
			Threshold: payload.Threshold, QuoteCurrency: payload.QuoteCurrency, CooldownSeconds: payload.CooldownSeconds,
			Revision: payload.Revision, CreatedAt: payload.CreatedAt, UpdatedAt: payload.UpdatedAt,
		}
		if err := validateRule(rule); err != nil {
			return RuleChangeEvent{}, fmt.Errorf("validate alert rule upsert payload: %w", err)
		}
		change.AlertRuleID, change.OwnerID, change.Revision, change.Rule = rule.ID, rule.OwnerID, rule.Revision, rule
	case RuleDeletedEventType:
		var payload ruleDeletedPayload
		if err := decodeStrictRuleJSON(envelope.Payload, &payload); err != nil {
			return RuleChangeEvent{}, errors.New("alert rule deletion payload is invalid")
		}
		if payload.AlertRuleID == uuid.Nil || payload.OwnerID == uuid.Nil || payload.Revision < 2 ||
			envelope.CorrelationID != payload.AlertRuleID.String() || payload.DeletedAt.IsZero() ||
			!envelope.OccurredAt.Equal(payload.DeletedAt) {
			return RuleChangeEvent{}, errors.New("alert rule deletion payload fields are invalid")
		}
		change.AlertRuleID, change.OwnerID, change.Revision, change.DeletedAt =
			payload.AlertRuleID, payload.OwnerID, payload.Revision, payload.DeletedAt.UTC()
	}
	return change, nil
}

func validateRule(rule Rule) error {
	if rule.ID == uuid.Nil || rule.OwnerID == uuid.Nil || rule.AssetID == uuid.Nil || !rule.Type.Valid() ||
		rule.QuoteCurrency != "USD" || rule.Revision < 1 || rule.CreatedAt.IsZero() || rule.UpdatedAt.IsZero() ||
		rule.UpdatedAt.Before(rule.CreatedAt) {
		return errors.New("alert rule event data is invalid")
	}
	input, err := normalizeInput(RuleInput{
		AssetID: rule.AssetID, Type: rule.Type, Threshold: rule.Threshold, CooldownSeconds: rule.CooldownSeconds,
	})
	if err != nil || input.Threshold != rule.Threshold || input.CooldownSeconds != rule.CooldownSeconds {
		return errors.New("alert rule event data is invalid")
	}
	threshold, _ := market.ParseDecimal(rule.Threshold)
	value, ok := new(big.Rat).SetString(string(threshold))
	if !ok || value.Sign() <= 0 {
		return errors.New("alert rule event threshold is invalid")
	}
	return nil
}

func newRuleOutboxEvent(eventID uuid.UUID, eventType string, occurredAt time.Time, correlationID string, payload any) (RuleOutboxEvent, error) {
	if occurredAt.IsZero() || !validCorrelationID(correlationID) {
		return RuleOutboxEvent{}, errors.New("alert rule event time or correlation ID is invalid")
	}
	body, err := json.Marshal(struct {
		EventID       string    `json:"event_id"`
		EventType     string    `json:"event_type"`
		SchemaVersion int       `json:"schema_version"`
		OccurredAt    time.Time `json:"occurred_at"`
		Producer      string    `json:"producer"`
		CorrelationID string    `json:"correlation_id"`
		Payload       any       `json:"payload"`
	}{
		EventID: eventID.String(), EventType: eventType, SchemaVersion: 1,
		OccurredAt: occurredAt.UTC(), Producer: PublicAPIProducer, CorrelationID: correlationID, Payload: payload,
	})
	if err != nil {
		return RuleOutboxEvent{}, fmt.Errorf("marshal alert rule event: %w", err)
	}
	event := RuleOutboxEvent{ID: eventID, EventType: eventType, OccurredAt: occurredAt.UTC(), Body: body}
	if err := event.Validate(); err != nil {
		return RuleOutboxEvent{}, err
	}
	return event, nil
}

func decodeStrictRuleJSON(body []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("event JSON must contain a single value")
	}
	return nil
}

func validCorrelationID(value string) bool {
	return value != "" && len(value) <= 128 && strings.TrimSpace(value) == value
}
