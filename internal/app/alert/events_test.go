package alert

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNewRuleUpsertedEventProducesVersionedSafeEnvelope(t *testing.T) {
	rule := validEventRule()
	eventID := uuid.New()
	event, err := NewRuleUpsertedEvent(eventID, rule)
	if err != nil {
		t.Fatal(err)
	}
	if err := event.Validate(); err != nil {
		t.Fatalf("validate event: %v", err)
	}
	var envelope map[string]any
	if err := json.Unmarshal(event.Body, &envelope); err != nil {
		t.Fatalf("decode event body: %v", err)
	}
	if envelope["event_id"] != eventID.String() || envelope["event_type"] != RuleUpsertedEventType ||
		envelope["producer"] != PublicAPIProducer || envelope["correlation_id"] != rule.ID.String() {
		t.Fatalf("event envelope=%v", envelope)
	}
	if len(envelope) != 7 {
		t.Fatalf("event envelope contains unexpected fields: %v", envelope)
	}
	payload, ok := envelope["payload"].(map[string]any)
	if !ok || payload["owner_id"] != rule.OwnerID.String() || payload["threshold"] != rule.Threshold ||
		payload["asset_id"] != rule.AssetID.String() {
		t.Fatalf("event payload=%v", envelope["payload"])
	}
	for _, sensitive := range []string{"password", "email", "token", "api_key"} {
		if _, present := payload[sensitive]; present {
			t.Fatalf("event payload unexpectedly includes %q", sensitive)
		}
	}
}

func TestNewRuleDeletedEventUsesThePersistedTombstoneRevision(t *testing.T) {
	rule := validEventRule()
	rule.Revision = 2
	deletedAt := rule.UpdatedAt.Add(time.Minute)
	rule.UpdatedAt = deletedAt
	event, err := NewRuleDeletedEvent(uuid.New(), rule, deletedAt)
	if err != nil {
		t.Fatal(err)
	}
	if err := event.Validate(); err != nil {
		t.Fatalf("validate deletion event: %v", err)
	}
}

func TestAlertRuleEventsRejectInvalidDataAndTampering(t *testing.T) {
	rule := validEventRule()
	if _, err := NewRuleUpsertedEvent(uuid.Nil, rule); err == nil {
		t.Fatal("expected nil event ID to be rejected")
	}
	badRule := rule
	badRule.Threshold = "1e3"
	if _, err := NewRuleUpsertedEvent(uuid.New(), badRule); err == nil {
		t.Fatal("expected invalid decimal threshold to be rejected")
	}
	badRule = rule
	badRule.QuoteCurrency = "EUR"
	if _, err := NewRuleUpsertedEvent(uuid.New(), badRule); err == nil {
		t.Fatal("expected unsupported currency to be rejected")
	}
	event, err := NewRuleUpsertedEvent(uuid.New(), rule)
	if err != nil {
		t.Fatal(err)
	}
	event.Body = append(event.Body, []byte(` {}`)...)
	if err := event.Validate(); err == nil {
		t.Fatal("expected trailing JSON value to be rejected")
	}
}

func validEventRule() Rule {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	return Rule{
		ID: uuid.New(), OwnerID: uuid.New(), AssetID: uuid.New(), Type: PercentUp, Threshold: "5.00",
		QuoteCurrency: "USD", CooldownSeconds: DefaultCooldownSeconds, Revision: 1,
		CreatedAt: now, UpdatedAt: now,
	}
}
