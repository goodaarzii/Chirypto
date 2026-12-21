package messaging

import (
	"context"
	"errors"
	"fmt"
	"time"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	appalertworker "github.com/goodaarzii/Chirypto/internal/app/alertworker"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	MarketQuoteUpdatedSubject   = "market.quote.updated.v1"
	AlertRuleUpsertedSubject    = "app.alert_rule.upserted.v1"
	AlertRuleDeletedSubject     = "app.alert_rule.deleted.v1"
	AlertTriggeredSubject       = "alert.triggered.v1"
	NotificationDeliverySubject = "notification.delivery.updated.v1"
	AlertEventsStreamName       = "CHIRYPTO_EVENTS"
	AlertWorkerDurableName      = "chirypto-alertworker-v1"
	APIAlertHistoryDurableName  = "chirypto-api-alert-history-v1"
)

type Settings struct {
	ConnectTimeout time.Duration
	ReconnectWait  time.Duration
	MaxReconnects  int
}

func DefaultSettings() Settings {
	return Settings{
		ConnectTimeout: 3 * time.Second,
		ReconnectWait:  time.Second,
		MaxReconnects:  -1,
	}
}

type Client struct {
	connection *nats.Conn
}

func NewNATSClient(ctx context.Context, name, connectionURL string, settings Settings) (*Client, error) {
	if err := validateSettings(settings); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	connection, err := nats.Connect(connectionURL,
		nats.Name(name),
		nats.Timeout(settings.ConnectTimeout),
		nats.ReconnectWait(settings.ReconnectWait),
		nats.MaxReconnects(settings.MaxReconnects),
	)
	if err != nil {
		return nil, errors.New("NATS dependency is unavailable")
	}
	return &Client{connection: connection}, nil
}

func (c *Client) Check(ctx context.Context) error {
	if c == nil || c.connection == nil {
		return errors.New("NATS client is not initialized")
	}
	if !c.connection.IsConnected() {
		return errors.New("NATS dependency is unavailable")
	}
	if err := c.connection.FlushWithContext(ctx); err != nil {
		return errors.New("NATS dependency is unavailable")
	}
	return nil
}

func (c *Client) Publish(ctx context.Context, subject, messageID string, body []byte) error {
	if ctx == nil {
		return errors.New("NATS publish context is required")
	}
	if !supportedPublishSubject(subject) {
		return errors.New("NATS publish subject is unsupported")
	}
	id, err := uuid.Parse(messageID)
	if err != nil || id.String() != messageID {
		return errors.New("NATS publish message ID must be a canonical UUID")
	}
	if len(body) == 0 || len(body) > 64*1024 {
		return errors.New("NATS publish message body size is invalid")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c == nil || c.connection == nil {
		return errors.New("NATS client is not initialized")
	}
	jetStream, err := c.connection.JetStream()
	if err != nil {
		return errors.New("NATS JetStream is unavailable")
	}
	_, err = jetStream.PublishMsg(&nats.Msg{Subject: subject, Data: body}, nats.Context(ctx), nats.MsgId(id.String()))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("NATS JetStream publish failed")
	}
	return nil
}

func supportedPublishSubject(subject string) bool {
	switch subject {
	case MarketQuoteUpdatedSubject, AlertRuleUpsertedSubject, AlertRuleDeletedSubject,
		AlertTriggeredSubject, NotificationDeliverySubject:
		return true
	default:
		return false
	}
}

type AlertWorkerDelivery interface {
	Subject() string
	Data() []byte
	Ack(context.Context) error
	NakWithDelay(time.Duration) error
}

type AlertWorkerPullConsumer struct {
	consumer jetstream.Consumer
}

type AlertHistoryPullConsumer struct {
	consumer jetstream.Consumer
}

func (c *Client) NewAlertWorkerPullConsumer(ctx context.Context, batchSize int) (*AlertWorkerPullConsumer, error) {
	if ctx == nil || batchSize < 1 || batchSize > 100 {
		return nil, errors.New("alert worker consumer configuration is invalid")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c == nil || c.connection == nil {
		return nil, errors.New("NATS client is not initialized")
	}
	client, err := jetstream.New(c.connection)
	if err != nil {
		return nil, errors.New("NATS JetStream is unavailable")
	}
	setupCtx, cancelSetup := context.WithTimeout(ctx, 10*time.Second)
	defer cancelSetup()
	consumer, err := client.CreateOrUpdateConsumer(setupCtx, AlertEventsStreamName, jetstream.ConsumerConfig{
		Durable:     AlertWorkerDurableName,
		Description: "Durable alert evaluation consumer",
		FilterSubjects: []string{
			MarketQuoteUpdatedSubject, AlertRuleUpsertedSubject, AlertRuleDeletedSubject,
		},
		DeliverPolicy: jetstream.DeliverAllPolicy, AckPolicy: jetstream.AckExplicitPolicy,
		AckWait: 30 * time.Second, MaxDeliver: -1, MaxAckPending: batchSize,
		MaxRequestBatch: batchSize, MaxRequestExpires: 30 * time.Second,
		ReplayPolicy: jetstream.ReplayInstantPolicy,
	})
	if err != nil {
		return nil, fmt.Errorf("create alert worker durable consumer: %w", err)
	}
	return &AlertWorkerPullConsumer{consumer: consumer}, nil
}

func (c *Client) NewAlertHistoryPullConsumer(ctx context.Context, batchSize int) (*AlertHistoryPullConsumer, error) {
	if ctx == nil || batchSize < 1 || batchSize > 100 {
		return nil, errors.New("alert history consumer configuration is invalid")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c == nil || c.connection == nil {
		return nil, errors.New("NATS client is not initialized")
	}
	client, err := jetstream.New(c.connection)
	if err != nil {
		return nil, errors.New("NATS JetStream is unavailable")
	}
	setupCtx, cancelSetup := context.WithTimeout(ctx, 10*time.Second)
	defer cancelSetup()
	consumer, err := client.CreateOrUpdateConsumer(setupCtx, AlertEventsStreamName, jetstream.ConsumerConfig{
		Durable:        APIAlertHistoryDurableName,
		Description:    "Durable Public API alert history projection consumer",
		FilterSubjects: []string{AlertTriggeredSubject, NotificationDeliverySubject},
		DeliverPolicy:  jetstream.DeliverAllPolicy, AckPolicy: jetstream.AckExplicitPolicy,
		AckWait: 30 * time.Second, MaxDeliver: -1, MaxAckPending: batchSize,
		MaxRequestBatch: batchSize, MaxRequestExpires: 30 * time.Second,
		ReplayPolicy: jetstream.ReplayInstantPolicy,
	})
	if err != nil {
		return nil, fmt.Errorf("create API alert history durable consumer: %w", err)
	}
	return &AlertHistoryPullConsumer{consumer: consumer}, nil
}

func (c *AlertWorkerPullConsumer) Fetch(ctx context.Context, batchSize int, wait time.Duration) ([]appalertworker.Delivery, error) {
	if c == nil || c.consumer == nil || ctx == nil || batchSize < 1 || batchSize > 100 || wait <= 0 || wait > 30*time.Second {
		return nil, errors.New("alert worker fetch request is invalid")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	batch, err := c.consumer.Fetch(batchSize,
		jetstream.FetchMaxWait(wait), jetstream.FetchMaxBytes(batchSize*64*1024),
	)
	if err != nil {
		return nil, errors.New("NATS JetStream alert fetch failed")
	}
	deliveries := make([]appalertworker.Delivery, 0, batchSize)
	for message := range batch.Messages() {
		deliveries = append(deliveries, alertWorkerNATSDelivery{message: message})
	}
	if err := batch.Error(); err != nil {
		return deliveries, errors.New("NATS JetStream alert fetch batch failed")
	}
	return deliveries, nil
}

func (c *AlertHistoryPullConsumer) Fetch(ctx context.Context, batchSize int, wait time.Duration) ([]appalert.HistoryDelivery, error) {
	if c == nil || c.consumer == nil || ctx == nil || batchSize < 1 || batchSize > 100 || wait <= 0 || wait > 30*time.Second {
		return nil, errors.New("alert history fetch request is invalid")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	batch, err := c.consumer.Fetch(batchSize,
		jetstream.FetchMaxWait(wait), jetstream.FetchMaxBytes(batchSize*64*1024),
	)
	if err != nil {
		return nil, errors.New("NATS JetStream alert history fetch failed")
	}
	deliveries := make([]appalert.HistoryDelivery, 0, batchSize)
	for message := range batch.Messages() {
		deliveries = append(deliveries, alertWorkerNATSDelivery{message: message})
	}
	if err := batch.Error(); err != nil {
		return deliveries, errors.New("NATS JetStream alert history fetch batch failed")
	}
	return deliveries, nil
}

type alertWorkerNATSDelivery struct {
	message jetstream.Msg
}

func (d alertWorkerNATSDelivery) Subject() string {
	return d.message.Subject()
}

func (d alertWorkerNATSDelivery) Data() []byte {
	return d.message.Data()
}

func (d alertWorkerNATSDelivery) DeliveryCount() uint64 {
	metadata, err := d.message.Metadata()
	if err != nil {
		return 0
	}
	return metadata.NumDelivered
}

func (d alertWorkerNATSDelivery) Ack(ctx context.Context) error {
	if d.message == nil || ctx == nil {
		return errors.New("alert worker acknowledgement is invalid")
	}
	return d.message.DoubleAck(ctx)
}

func (d alertWorkerNATSDelivery) NakWithDelay(delay time.Duration) error {
	if d.message == nil || delay <= 0 {
		return errors.New("alert worker negative acknowledgement is invalid")
	}
	return d.message.NakWithDelay(delay)
}

func (d alertWorkerNATSDelivery) Term() error {
	if d.message == nil {
		return errors.New("alert worker termination request is invalid")
	}
	return d.message.Term()
}

// Subscribe registers an independent Core NATS subscription for one gateway replica.
// Quote delivery is best-effort; clients recover missed updates through the REST snapshot API.
func (c *Client) Subscribe(ctx context.Context, subject string, handler func([]byte)) (func() error, error) {
	if ctx == nil {
		return nil, errors.New("NATS subscription context is required")
	}
	if subject != MarketQuoteUpdatedSubject || handler == nil {
		return nil, errors.New("NATS subscription request is invalid")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c == nil || c.connection == nil {
		return nil, errors.New("NATS client is not initialized")
	}
	subscription, err := c.connection.Subscribe(subject, func(message *nats.Msg) {
		handler(append([]byte(nil), message.Data...))
	})
	if err != nil {
		return nil, errors.New("NATS quote subscription failed")
	}
	if err := subscription.SetPendingLimits(256, 1<<20); err != nil {
		_ = subscription.Unsubscribe()
		return nil, errors.New("NATS quote subscription limits could not be configured")
	}
	if err := c.connection.FlushWithContext(ctx); err != nil {
		_ = subscription.Unsubscribe()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("NATS quote subscription could not be activated")
	}
	return subscription.Unsubscribe, nil
}

func (c *Client) Close() error {
	if c != nil && c.connection != nil {
		c.connection.Close()
	}
	return nil
}

func validateSettings(settings Settings) error {
	if settings.ConnectTimeout <= 0 || settings.ReconnectWait <= 0 || settings.MaxReconnects < -1 {
		return errors.New("invalid NATS client settings")
	}
	return nil
}
