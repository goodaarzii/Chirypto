package main

import (
	"testing"
	"time"

	"github.com/goodaarzii/Chirypto/internal/platform/messaging"
	"github.com/nats-io/nats.go/jetstream"
)

func TestEventStreamConfig(t *testing.T) {
	config := eventStreamConfig()
	wantSubjects := []string{
		messaging.MarketQuoteUpdatedSubject,
		"market.candle.closed.v1",
		"market.provider.status_changed.v1",
		messaging.AlertRuleUpsertedSubject,
		messaging.AlertRuleDeletedSubject,
		messaging.AlertTriggeredSubject,
		messaging.NotificationDeliverySubject,
	}

	if config.Name != messaging.AlertEventsStreamName {
		t.Errorf("stream name = %q, want %q", config.Name, messaging.AlertEventsStreamName)
	}
	if len(config.Subjects) != len(wantSubjects) {
		t.Fatalf("stream subject count = %d, want %d", len(config.Subjects), len(wantSubjects))
	}
	for index, want := range wantSubjects {
		if config.Subjects[index] != want {
			t.Errorf("stream subject %d = %q, want %q", index, config.Subjects[index], want)
		}
	}
	if config.Storage != jetstream.FileStorage || config.Retention != jetstream.LimitsPolicy ||
		config.Discard != jetstream.DiscardNew || config.MaxAge != 7*24*time.Hour || config.MaxBytes != 1<<30 {
		t.Errorf("stream retention settings = %+v, want file-backed bounded limits with discard-new policy", config)
	}
	if !config.DenyDelete || !config.DenyPurge {
		t.Error("stream must deny message deletion and purge operations")
	}
}
