package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/goodaarzii/Chirypto/internal/platform/messaging"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	adminURLEnvironment = "CHIRYPTO_NATS_ADMIN_URL"
	streamMaxAge        = 7 * 24 * time.Hour
	streamMaxBytes      = 1 << 30
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := run(ctx, os.Getenv(adminURLEnvironment)); err != nil {
		fmt.Fprintf(os.Stderr, "NATS stream provisioning failed: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, connectionURL string) error {
	connectionURL = strings.TrimSpace(connectionURL)
	parsedURL, err := url.Parse(connectionURL)
	if err != nil || parsedURL.Scheme != "nats" || parsedURL.Host == "" || parsedURL.User == nil {
		return fmt.Errorf("%s must be an authenticated NATS URL", adminURLEnvironment)
	}

	connection, err := nats.Connect(connectionURL,
		nats.Name("chirypto-nats-bootstrap"),
		nats.Timeout(5*time.Second),
		nats.MaxReconnects(0),
	)
	if err != nil {
		return fmt.Errorf("connect to NATS: %w", err)
	}
	defer connection.Close()

	client, err := jetstream.New(connection)
	if err != nil {
		return fmt.Errorf("initialize JetStream client: %w", err)
	}
	if _, err := client.Stream(ctx, messaging.AlertEventsStreamName); err == nil {
		return nil
	} else if !errors.Is(err, jetstream.ErrStreamNotFound) {
		return fmt.Errorf("check event stream: %w", err)
	}

	if _, err := client.CreateStream(ctx, eventStreamConfig()); err != nil {
		if errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
			if _, lookupErr := client.Stream(ctx, messaging.AlertEventsStreamName); lookupErr == nil {
				return nil
			}
		}
		return fmt.Errorf("create event stream: %w", err)
	}
	return nil
}

func eventStreamConfig() jetstream.StreamConfig {
	return jetstream.StreamConfig{
		Name:        messaging.AlertEventsStreamName,
		Description: "Local Chirypto event stream",
		Subjects: []string{
			messaging.MarketQuoteUpdatedSubject,
			"market.candle.closed.v1",
			"market.provider.status_changed.v1",
			messaging.AlertRuleUpsertedSubject,
			messaging.AlertRuleDeletedSubject,
			messaging.AlertTriggeredSubject,
			messaging.NotificationDeliverySubject,
		},
		Retention:  jetstream.LimitsPolicy,
		MaxAge:     streamMaxAge,
		MaxBytes:   streamMaxBytes,
		Storage:    jetstream.FileStorage,
		Replicas:   1,
		Discard:    jetstream.DiscardNew,
		DenyDelete: true,
		DenyPurge:  true,
	}
}
