package alert

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/market"
)

const (
	TriggerEventType                  = "alert.triggered.v1"
	NotificationDeliveryEventType     = "notification.delivery.updated.v1"
	AlertWorkerProducer               = "alert-worker"
	NotificationProviderNotConfigured = "provider_not_configured"
	NotificationProviderTimeout       = "provider_timeout"
	NotificationProviderUnavailable   = "provider_unavailable"
	NotificationProviderRejected      = "provider_rejected"
	NotificationInvalidRecipient      = "invalid_recipient"
	NotificationAttemptsExhausted     = "max_attempts"
)

type NotificationStatus string

const (
	NotificationPending       NotificationStatus = "pending"
	NotificationRetrying      NotificationStatus = "retrying"
	NotificationDelivered     NotificationStatus = "delivered"
	NotificationFailed        NotificationStatus = "failed"
	NotificationDeadLetter    NotificationStatus = "dead_letter"
	NotificationNotConfigured NotificationStatus = NotificationProviderNotConfigured
)

type NotificationUpdate struct {
	ID            uuid.UUID
	TriggerID     uuid.UUID
	AlertRuleID   uuid.UUID
	OwnerID       uuid.UUID
	Status        NotificationStatus
	Revision      int64
	Attempts      int32
	LastAttemptAt *time.Time
	LastErrorCode string
	UpdatedAt     time.Time
}

type WorkerOutboxEvent struct {
	ID          uuid.UUID
	EventType   string
	OccurredAt  time.Time
	Body        []byte
	TraceParent string
	Attempts    int32
}

type AlertWorkerEvent struct {
	EventID      uuid.UUID
	EventType    string
	OccurredAt   time.Time
	Trigger      *Trigger
	Notification *NotificationUpdate
}

type alertWorkerEventEnvelope struct {
	EventID       string          `json:"event_id"`
	EventType     string          `json:"event_type"`
	SchemaVersion int             `json:"schema_version"`
	OccurredAt    time.Time       `json:"occurred_at"`
	Producer      string          `json:"producer"`
	CorrelationID string          `json:"correlation_id"`
	CausationID   string          `json:"causation_id,omitempty"`
	Payload       json.RawMessage `json:"payload"`
}

type triggerPayload struct {
	TriggerID                uuid.UUID  `json:"trigger_id"`
	NotificationID           uuid.UUID  `json:"notification_id"`
	AlertRuleID              uuid.UUID  `json:"alert_rule_id"`
	OwnerID                  uuid.UUID  `json:"owner_id"`
	AssetID                  uuid.UUID  `json:"asset_id"`
	RuleType                 RuleType   `json:"rule_type"`
	RuleRevision             int64      `json:"rule_revision"`
	QuoteCurrency            string     `json:"quote_currency"`
	ProviderID               string     `json:"provider_id"`
	QuoteEventID             uuid.UUID  `json:"quote_event_id"`
	ConditionWindowEventID   uuid.UUID  `json:"condition_window_event_id"`
	Threshold                string     `json:"threshold"`
	Price                    string     `json:"price"`
	PercentChange            *string    `json:"percent_change,omitempty"`
	ReferenceClose           *string    `json:"reference_close,omitempty"`
	ReferenceCloseTime       *time.Time `json:"reference_close_time,omitempty"`
	ReferenceProviderAssetID string     `json:"reference_provider_asset_id,omitempty"`
	TriggeredAt              time.Time  `json:"triggered_at"`
	DetectedAt               time.Time  `json:"detected_at"`
}

type notificationUpdatePayload struct {
	NotificationID string             `json:"notification_id"`
	TriggerID      string             `json:"trigger_id"`
	AlertRuleID    string             `json:"alert_rule_id"`
	OwnerID        string             `json:"owner_id"`
	Status         NotificationStatus `json:"status"`
	Revision       int64              `json:"revision"`
	Attempts       int32              `json:"attempts"`
	LastAttemptAt  *time.Time         `json:"last_attempt_at,omitempty"`
	LastErrorCode  string             `json:"last_error_code,omitempty"`
	UpdatedAt      time.Time          `json:"updated_at"`
}

func NewTriggerOutboxEvent(eventID uuid.UUID, trigger Trigger) (WorkerOutboxEvent, error) {
	if eventID == uuid.Nil {
		return WorkerOutboxEvent{}, errors.New("alert trigger event ID is required")
	}
	if err := validateTrigger(trigger); err != nil {
		return WorkerOutboxEvent{}, err
	}
	payload := triggerPayload{
		TriggerID: trigger.ID, NotificationID: trigger.NotificationID, AlertRuleID: trigger.AlertRuleID,
		OwnerID: trigger.OwnerID, AssetID: trigger.AssetID, RuleType: trigger.RuleType,
		RuleRevision: trigger.RuleRevision, QuoteCurrency: trigger.QuoteCurrency, ProviderID: trigger.ProviderID,
		QuoteEventID: trigger.QuoteEventID, ConditionWindowEventID: trigger.ConditionWindowEventID,
		Threshold: trigger.Threshold, Price: trigger.Price, TriggeredAt: trigger.TriggeredAt.UTC(), DetectedAt: trigger.DetectedAt.UTC(),
	}
	if trigger.PercentChange != "" {
		payload.PercentChange = stringPointer(trigger.PercentChange)
		payload.ReferenceClose = stringPointer(trigger.ReferenceClose)
		payload.ReferenceCloseTime = cloneTime(trigger.ReferenceCloseTime)
		payload.ReferenceProviderAssetID = trigger.ReferenceProviderAssetID
	}
	return newWorkerOutboxEvent(eventID, TriggerEventType, trigger.DetectedAt, trigger.AlertRuleID.String(), payload)
}

func NewNotificationUpdateOutboxEvent(eventID uuid.UUID, update NotificationUpdate) (WorkerOutboxEvent, error) {
	if eventID == uuid.Nil {
		return WorkerOutboxEvent{}, errors.New("notification event ID is required")
	}
	if err := validateNotificationUpdate(update); err != nil {
		return WorkerOutboxEvent{}, err
	}
	payload := notificationUpdatePayload{
		NotificationID: update.ID.String(), TriggerID: update.TriggerID.String(), AlertRuleID: update.AlertRuleID.String(), OwnerID: update.OwnerID.String(),
		Status: update.Status, Revision: update.Revision, Attempts: update.Attempts, LastAttemptAt: cloneTime(update.LastAttemptAt),
		LastErrorCode: update.LastErrorCode, UpdatedAt: update.UpdatedAt.UTC(),
	}
	return newWorkerOutboxEvent(eventID, NotificationDeliveryEventType, update.UpdatedAt, update.TriggerID.String(), payload)
}

func (e WorkerOutboxEvent) Validate() error {
	decoded, err := DecodeAlertWorkerEvent(e.Body)
	if err != nil {
		return err
	}
	if decoded.EventID != e.ID || decoded.EventType != e.EventType || !decoded.OccurredAt.Equal(e.OccurredAt) {
		return errors.New("Alert Worker outbox metadata is inconsistent")
	}
	return nil
}

func DecodeAlertWorkerEvent(body []byte) (AlertWorkerEvent, error) {
	if len(body) == 0 || len(body) > maximumRuleEventBytes {
		return AlertWorkerEvent{}, errors.New("Alert Worker event body size is invalid")
	}
	var envelope alertWorkerEventEnvelope
	if err := decodeStrictRuleJSON(body, &envelope); err != nil {
		return AlertWorkerEvent{}, errors.New("Alert Worker event envelope is invalid")
	}
	eventID, err := uuid.Parse(envelope.EventID)
	if err != nil || eventID == uuid.Nil || envelope.EventID != eventID.String() || envelope.SchemaVersion != 1 ||
		envelope.Producer != AlertWorkerProducer || envelope.OccurredAt.IsZero() || !validCorrelationID(envelope.CorrelationID) ||
		(envelope.CausationID != "" && !validCorrelationID(envelope.CausationID)) {
		return AlertWorkerEvent{}, errors.New("Alert Worker event envelope fields are invalid")
	}
	result := AlertWorkerEvent{EventID: eventID, EventType: envelope.EventType, OccurredAt: envelope.OccurredAt.UTC()}
	switch envelope.EventType {
	case TriggerEventType:
		var payload triggerPayload
		if err := decodeStrictRuleJSON(envelope.Payload, &payload); err != nil {
			return AlertWorkerEvent{}, errors.New("alert trigger payload is invalid")
		}
		trigger, err := triggerFromPayload(payload)
		if err != nil || envelope.CorrelationID != trigger.AlertRuleID.String() ||
			!envelope.OccurredAt.Equal(trigger.DetectedAt) {
			return AlertWorkerEvent{}, errors.New("alert trigger payload fields are invalid")
		}
		result.Trigger = &trigger
	case NotificationDeliveryEventType:
		var payload notificationUpdatePayload
		if err := decodeStrictRuleJSON(envelope.Payload, &payload); err != nil {
			return AlertWorkerEvent{}, errors.New("notification delivery payload is invalid")
		}
		update, err := notificationUpdateFromPayload(payload)
		if err != nil || envelope.CorrelationID != update.TriggerID.String() || !envelope.OccurredAt.Equal(update.UpdatedAt) {
			return AlertWorkerEvent{}, errors.New("notification delivery payload fields are invalid")
		}
		result.Notification = &update
	default:
		return AlertWorkerEvent{}, errors.New("Alert Worker event type is unsupported")
	}
	return result, nil
}

func triggerFromPayload(payload triggerPayload) (Trigger, error) {
	trigger := Trigger{
		ID: payload.TriggerID, NotificationID: payload.NotificationID, AlertRuleID: payload.AlertRuleID,
		OwnerID: payload.OwnerID, AssetID: payload.AssetID, RuleType: payload.RuleType,
		RuleRevision: payload.RuleRevision, QuoteCurrency: payload.QuoteCurrency, ProviderID: payload.ProviderID,
		QuoteEventID: payload.QuoteEventID, ConditionWindowEventID: payload.ConditionWindowEventID,
		Threshold: payload.Threshold, Price: payload.Price, TriggeredAt: payload.TriggeredAt, DetectedAt: payload.DetectedAt,
	}
	if payload.PercentChange != nil {
		trigger.PercentChange = *payload.PercentChange
	}
	if payload.ReferenceClose != nil {
		trigger.ReferenceClose = *payload.ReferenceClose
	}
	trigger.ReferenceCloseTime = cloneTime(payload.ReferenceCloseTime)
	trigger.ReferenceProviderAssetID = payload.ReferenceProviderAssetID
	if err := validateTrigger(trigger); err != nil {
		return Trigger{}, err
	}
	return trigger, nil
}

func notificationUpdateFromPayload(payload notificationUpdatePayload) (NotificationUpdate, error) {
	notificationID, notificationErr := uuid.Parse(payload.NotificationID)
	triggerID, triggerErr := uuid.Parse(payload.TriggerID)
	alertRuleID, alertRuleErr := uuid.Parse(payload.AlertRuleID)
	ownerID, ownerErr := uuid.Parse(payload.OwnerID)
	if notificationErr != nil || triggerErr != nil || alertRuleErr != nil || ownerErr != nil ||
		payload.NotificationID != notificationID.String() || payload.TriggerID != triggerID.String() ||
		payload.AlertRuleID != alertRuleID.String() || payload.OwnerID != ownerID.String() {
		return NotificationUpdate{}, errors.New("notification delivery event UUIDs are invalid")
	}
	update := NotificationUpdate{
		ID: notificationID, TriggerID: triggerID, AlertRuleID: alertRuleID, OwnerID: ownerID, Status: payload.Status,
		Revision: payload.Revision, Attempts: payload.Attempts, LastAttemptAt: cloneTime(payload.LastAttemptAt),
		LastErrorCode: payload.LastErrorCode, UpdatedAt: payload.UpdatedAt,
	}
	if err := validateNotificationUpdate(update); err != nil {
		return NotificationUpdate{}, err
	}
	return update, nil
}

func validateTrigger(trigger Trigger) error {
	if trigger.ID == uuid.Nil || trigger.NotificationID == uuid.Nil || trigger.AlertRuleID == uuid.Nil ||
		trigger.OwnerID == uuid.Nil || trigger.AssetID == uuid.Nil || !trigger.RuleType.Valid() || trigger.RuleRevision < 1 ||
		trigger.QuoteCurrency != market.QuoteCurrencyUSD || !market.ProviderID(trigger.ProviderID).Valid() ||
		trigger.QuoteEventID == uuid.Nil || trigger.ConditionWindowEventID != trigger.QuoteEventID ||
		trigger.TriggeredAt.IsZero() || trigger.DetectedAt.IsZero() {
		return errors.New("alert trigger fields are invalid")
	}
	if _, err := positiveEventDecimal(trigger.Threshold); err != nil {
		return errors.New("alert trigger threshold is invalid")
	}
	if _, err := positiveEventDecimal(trigger.Price); err != nil {
		return errors.New("alert trigger price is invalid")
	}
	percentRule := trigger.RuleType == PercentUp || trigger.RuleType == PercentDown
	if percentRule {
		change, err := market.ParseDecimal(trigger.PercentChange)
		if err != nil || trigger.ReferenceCloseTime == nil || trigger.ReferenceCloseTime.IsZero() ||
			trigger.ReferenceCloseTime.After(trigger.TriggeredAt) || trigger.ReferenceProviderAssetID == "" {
			return errors.New("alert percentage trigger reference is invalid")
		}
		if _, err := positiveEventDecimal(trigger.ReferenceClose); err != nil || string(change) != trigger.PercentChange {
			return errors.New("alert percentage trigger value is invalid")
		}
		return nil
	}
	if trigger.PercentChange != "" || trigger.ReferenceClose != "" || trigger.ReferenceCloseTime != nil || trigger.ReferenceProviderAssetID != "" {
		return errors.New("price trigger contains percentage reference data")
	}
	return nil
}

func validateNotificationUpdate(update NotificationUpdate) error {
	if update.ID == uuid.Nil || update.TriggerID == uuid.Nil || update.AlertRuleID == uuid.Nil ||
		update.OwnerID == uuid.Nil || update.Revision < 1 ||
		update.UpdatedAt.IsZero() || update.Attempts < 0 {
		return errors.New("notification delivery update is invalid")
	}
	switch update.Status {
	case NotificationNotConfigured, NotificationPending, NotificationRetrying, NotificationDelivered,
		NotificationFailed, NotificationDeadLetter:
	default:
		return errors.New("notification delivery status is invalid")
	}
	switch update.LastErrorCode {
	case "", NotificationProviderNotConfigured, NotificationProviderTimeout, NotificationProviderUnavailable,
		NotificationProviderRejected, NotificationInvalidRecipient, NotificationAttemptsExhausted:
	default:
		return errors.New("notification delivery error code is invalid")
	}
	if update.LastAttemptAt != nil && update.LastAttemptAt.IsZero() {
		return errors.New("notification delivery attempt timestamp is invalid")
	}
	return nil
}

func newWorkerOutboxEvent(eventID uuid.UUID, eventType string, occurredAt time.Time, correlationID string, payload any) (WorkerOutboxEvent, error) {
	if eventID == uuid.Nil || occurredAt.IsZero() || !validCorrelationID(correlationID) {
		return WorkerOutboxEvent{}, errors.New("Alert Worker outbox event metadata is invalid")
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
		OccurredAt: occurredAt.UTC(), Producer: AlertWorkerProducer, CorrelationID: correlationID, Payload: payload,
	})
	if err != nil {
		return WorkerOutboxEvent{}, fmt.Errorf("marshal Alert Worker event: %w", err)
	}
	event := WorkerOutboxEvent{ID: eventID, EventType: eventType, OccurredAt: occurredAt.UTC(), Body: body}
	if err := event.Validate(); err != nil {
		return WorkerOutboxEvent{}, err
	}
	return event, nil
}

func positiveEventDecimal(value string) (market.Decimal, error) {
	decimal, err := market.ParseDecimal(value)
	if err != nil {
		return "", err
	}
	parsed, ok := new(big.Rat).SetString(string(decimal))
	if !ok || parsed.Sign() <= 0 || len(decimal) > 128 {
		return "", errors.New("event decimal is invalid")
	}
	return decimal, nil
}

func stringPointer(value string) *string {
	return &value
}

func cloneTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	cloned := value.UTC()
	return &cloned
}
