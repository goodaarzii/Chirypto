package alert

import (
	"bytes"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestTriggerOutboxEventPreservesRuleAndProviderData(t *testing.T) {
	trigger := validTriggerEvent()
	event, err := NewTriggerOutboxEvent(uuid.New(), trigger)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeAlertWorkerEvent(event.Body)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.EventID != event.ID || decoded.EventType != TriggerEventType || decoded.Trigger == nil ||
		decoded.Trigger.ID != trigger.ID || decoded.Trigger.NotificationID != trigger.NotificationID ||
		decoded.Trigger.ProviderID != trigger.ProviderID || decoded.Trigger.PercentChange != trigger.PercentChange ||
		decoded.Trigger.ReferenceProviderAssetID != trigger.ReferenceProviderAssetID {
		t.Fatalf("decoded alert worker event=%+v", decoded)
	}
	if err := event.Validate(); err != nil {
		t.Fatalf("validate event: %v", err)
	}
}

func TestNotificationDeliveryEventCarriesOnlyStableStatusCode(t *testing.T) {
	update := NotificationUpdate{
		ID: uuid.New(), TriggerID: uuid.New(), AlertRuleID: uuid.New(), OwnerID: uuid.New(), Status: NotificationNotConfigured,
		Revision: 1, Attempts: 0, LastErrorCode: NotificationProviderNotConfigured,
		UpdatedAt: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
	}
	event, err := NewNotificationUpdateOutboxEvent(uuid.New(), update)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeAlertWorkerEvent(event.Body)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Notification == nil || decoded.Notification.ID != update.ID || decoded.Notification.Status != NotificationNotConfigured ||
		decoded.Notification.LastErrorCode != NotificationProviderNotConfigured {
		t.Fatalf("decoded notification event=%+v", decoded)
	}
	for _, sensitive := range []string{"password", "email", "token", "api_key", "private_key"} {
		if bytes.Contains(event.Body, []byte(sensitive)) {
			t.Fatalf("notification event unexpectedly includes %q", sensitive)
		}
	}
}

func TestAlertWorkerEventsRejectInvalidPayloadsAndUnknownFields(t *testing.T) {
	trigger := validTriggerEvent()
	trigger.ReferenceCloseTime = nil
	if _, err := NewTriggerOutboxEvent(uuid.New(), trigger); err == nil {
		t.Fatal("expected missing percentage reference to be rejected")
	}
	update := NotificationUpdate{
		ID: uuid.New(), TriggerID: uuid.New(), AlertRuleID: uuid.New(), OwnerID: uuid.New(), Status: NotificationStatus("provider_error"),
		Revision:  1,
		UpdatedAt: time.Now().UTC(),
	}
	if _, err := NewNotificationUpdateOutboxEvent(uuid.New(), update); err == nil {
		t.Fatal("expected unsupported notification status to be rejected")
	}
	event, err := NewTriggerOutboxEvent(uuid.New(), validTriggerEvent())
	if err != nil {
		t.Fatal(err)
	}
	event.Body = append(event.Body, []byte(` {}`)...)
	if err := event.Validate(); err == nil {
		t.Fatal("expected trailing JSON value to be rejected")
	}
}

func validTriggerEvent() Trigger {
	triggeredAt := time.Date(2026, 12, 21, 6, 0, 0, 0, time.UTC)
	referenceCloseTime := triggeredAt.Add(-6 * time.Hour)
	quoteEventID := uuid.New()
	return Trigger{
		ID: uuid.New(), NotificationID: uuid.New(), AlertRuleID: uuid.New(), OwnerID: uuid.New(), AssetID: uuid.New(),
		RuleType: PercentUp, RuleRevision: 2, QuoteCurrency: "USD", ProviderID: "coinlore",
		QuoteEventID: quoteEventID, ConditionWindowEventID: quoteEventID, Threshold: "5", Price: "105.5",
		PercentChange: "5.50000000", ReferenceClose: "100", ReferenceCloseTime: &referenceCloseTime,
		ReferenceProviderAssetID: "coinlore-asset-17", TriggeredAt: triggeredAt,
		DetectedAt: triggeredAt.Add(time.Minute),
	}
}
