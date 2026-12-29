package messaging

import (
	"context"
	"errors"
	"fmt"
	"time"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	appalertworker "github.com/goodaarzii/Chirypto/internal/app/alertworker"
	"github.com/goodaarzii/Chirypto/internal/platform/telemetry"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	MarketQuoteUpdatedSubject     = "market.quote.updated.v1"
	AlertRuleUpsertedSubject      = "app.alert_rule.upserted.v1"
	AlertRuleDeletedSubject       = "app.alert_rule.deleted.v1"
	AlertTriggeredSubject         = "alert.triggered.v1"
	NotificationDeliverySubject   = "notification.delivery.updated.v1"
	AlertEventsStreamName         = "CHIRYPTO_EVENTS"
	AlertWorkerDurableName        = "chirypto-alertworker-v1"
	APIAlertHistoryDurableName    = "chirypto-api-alert-history-v1"
	subscriptionActivationTimeout = 3 * time.Second
)

type Settings struct {
	ConnectTimeout time.Duration
	ReconnectWait  time.Duration
	MaxReconnects  int
}

type NATSObserver interface {
	ObserveNATS(string, string, time.Duration)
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
	observer   NATSObserver
}

func NewNATSClient(ctx context.Context, name, connectionURL string, settings Settings, observers ...NATSObserver) (*Client, error) {
	if err := validateSettings(settings); err != nil {
		return nil, err
	}
	if len(observers) > 1 {
		return nil, errors.New("only one NATS metrics observer may be configured")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var observer NATSObserver
	if len(observers) == 1 {
		observer = observers[0]
	}
	started := time.Now()
	connection, err := nats.Connect(connectionURL,
		nats.Name(name),
		nats.Timeout(settings.ConnectTimeout),
		nats.ReconnectWait(settings.ReconnectWait),
		nats.MaxReconnects(settings.MaxReconnects),
	)
	if err != nil {
		recordNATSOperation(observer, "connect", err, ctx, time.Since(started))
		return nil, errors.New("NATS dependency is unavailable")
	}
	recordNATSOperation(observer, "connect", nil, ctx, time.Since(started))
	return &Client{connection: connection, observer: observer}, nil
}

func (c *Client) Check(ctx context.Context) (resultErr error) {
	started := time.Now()
	defer func() {
		c.observe("health_check", resultErr, ctx, time.Since(started))
	}()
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

func (c *Client) Publish(ctx context.Context, subject, messageID string, body []byte) (resultErr error) {
	return c.PublishWithTraceParent(ctx, subject, messageID, body, "")
}

func (c *Client) PublishWithTraceParent(ctx context.Context, subject, messageID string, body []byte, traceParent string) (resultErr error) {
	started := time.Now()
	defer func() {
		c.observe("publish", resultErr, ctx, time.Since(started))
	}()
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
	spanCtx, span := startNATSMessageSpan(ctx, traceParent, subject, trace.SpanKindProducer, "publish")
	defer func() {
		if resultErr != nil {
			span.SetStatus(codes.Error, "publish failed")
		}
		span.End()
	}()
	jetStream, err := c.connection.JetStream()
	if err != nil {
		return errors.New("NATS JetStream is unavailable")
	}
	headers := nats.Header{}
	propagation.TraceContext{}.Inject(spanCtx, natsHeaderCarrier{header: headers})
	_, err = jetStream.PublishMsg(&nats.Msg{Subject: subject, Header: headers, Data: body}, nats.Context(spanCtx), nats.MsgId(id.String()))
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
	observer NATSObserver
}

type AlertHistoryPullConsumer struct {
	consumer jetstream.Consumer
	observer NATSObserver
}

func (c *Client) NewAlertWorkerPullConsumer(ctx context.Context, batchSize int) (result *AlertWorkerPullConsumer, resultErr error) {
	started := time.Now()
	defer func() {
		c.observe("consumer_setup", resultErr, ctx, time.Since(started))
	}()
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
	return &AlertWorkerPullConsumer{consumer: consumer, observer: c.observer}, nil
}

func (c *Client) NewAlertHistoryPullConsumer(ctx context.Context, batchSize int) (result *AlertHistoryPullConsumer, resultErr error) {
	started := time.Now()
	defer func() {
		c.observe("consumer_setup", resultErr, ctx, time.Since(started))
	}()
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
	return &AlertHistoryPullConsumer{consumer: consumer, observer: c.observer}, nil
}

func (c *AlertWorkerPullConsumer) Fetch(ctx context.Context, batchSize int, wait time.Duration) (result []appalertworker.Delivery, resultErr error) {
	started := time.Now()
	defer func() {
		recordNATSOperation(c.observer, "fetch", resultErr, ctx, time.Since(started))
	}()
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
		deliveries = append(deliveries, newAlertWorkerNATSDelivery(ctx, message, c.observer))
	}
	if err := batch.Error(); err != nil {
		for _, delivery := range deliveries {
			finishNATSDeliveryTrace(delivery, err)
		}
		return deliveries, errors.New("NATS JetStream alert fetch batch failed")
	}
	return deliveries, nil
}

func (c *AlertHistoryPullConsumer) Fetch(ctx context.Context, batchSize int, wait time.Duration) (result []appalert.HistoryDelivery, resultErr error) {
	started := time.Now()
	defer func() {
		recordNATSOperation(c.observer, "fetch", resultErr, ctx, time.Since(started))
	}()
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
		deliveries = append(deliveries, newAlertWorkerNATSDelivery(ctx, message, c.observer))
	}
	if err := batch.Error(); err != nil {
		for _, delivery := range deliveries {
			finishNATSDeliveryTrace(delivery, err)
		}
		return deliveries, errors.New("NATS JetStream alert history fetch batch failed")
	}
	return deliveries, nil
}

type alertWorkerNATSDelivery struct {
	message  jetstream.Msg
	observer NATSObserver
	ctx      context.Context
	span     trace.Span
}

func newAlertWorkerNATSDelivery(parent context.Context, message jetstream.Msg, observer NATSObserver) alertWorkerNATSDelivery {
	ctx := parent
	var span trace.Span
	if message != nil {
		ctx = propagation.TraceContext{}.Extract(parent, natsHeaderCarrier{header: message.Headers()})
		ctx, span = startNATSMessageSpan(ctx, "", message.Subject(), trace.SpanKindConsumer, "process")
	}
	return alertWorkerNATSDelivery{message: message, observer: observer, ctx: ctx, span: span}
}

func (d alertWorkerNATSDelivery) TraceContext() context.Context {
	if d.ctx != nil {
		return d.ctx
	}
	return context.Background()
}

func (d alertWorkerNATSDelivery) FinishTrace(err error) {
	if d.span == nil {
		return
	}
	if err != nil {
		d.span.SetStatus(codes.Error, "message processing failed")
	}
	d.span.End()
}

func finishNATSDeliveryTrace(delivery any, err error) {
	if traced, ok := delivery.(interface{ FinishTrace(error) }); ok {
		traced.FinishTrace(err)
	}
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

func (d alertWorkerNATSDelivery) Ack(ctx context.Context) (resultErr error) {
	started := time.Now()
	defer func() {
		recordNATSOperation(d.observer, "ack", resultErr, ctx, time.Since(started))
	}()
	if d.message == nil || ctx == nil {
		return errors.New("alert worker acknowledgement is invalid")
	}
	return d.message.DoubleAck(ctx)
}

func (d alertWorkerNATSDelivery) NakWithDelay(delay time.Duration) (resultErr error) {
	started := time.Now()
	defer func() {
		recordNATSOperation(d.observer, "nak", resultErr, nil, time.Since(started))
	}()
	if d.message == nil || delay <= 0 {
		return errors.New("alert worker negative acknowledgement is invalid")
	}
	return d.message.NakWithDelay(delay)
}

func (d alertWorkerNATSDelivery) Term() (resultErr error) {
	started := time.Now()
	defer func() {
		recordNATSOperation(d.observer, "term", resultErr, nil, time.Since(started))
	}()
	if d.message == nil {
		return errors.New("alert worker termination request is invalid")
	}
	return d.message.Term()
}

// Subscribe registers an independent Core NATS subscription for one gateway replica.
// Quote delivery is best-effort; clients recover missed updates through the REST snapshot API.
func (c *Client) Subscribe(ctx context.Context, subject string, handler func(context.Context, []byte)) (unsubscribe func() error, resultErr error) {
	started := time.Now()
	defer func() {
		c.observe("subscribe", resultErr, ctx, time.Since(started))
	}()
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
		messageCtx := propagation.TraceContext{}.Extract(ctx, natsHeaderCarrier{header: message.Header})
		messageCtx, span := startNATSMessageSpan(messageCtx, "", message.Subject, trace.SpanKindConsumer, "process")
		defer span.End()
		handler(messageCtx, append([]byte(nil), message.Data...))
	})
	if err != nil {
		return nil, errors.New("NATS quote subscription failed")
	}
	if err := subscription.SetPendingLimits(256, 1<<20); err != nil {
		_ = subscription.Unsubscribe()
		return nil, errors.New("NATS quote subscription limits could not be configured")
	}
	flushCtx, cancelFlush := context.WithTimeout(ctx, subscriptionActivationTimeout)
	defer cancelFlush()
	if err := c.connection.FlushWithContext(flushCtx); err != nil {
		_ = subscription.Unsubscribe()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("NATS quote subscription could not be activated: %w", err)
	}
	return subscription.Unsubscribe, nil
}

func startNATSMessageSpan(ctx context.Context, traceParent, subject string, kind trace.SpanKind, operation string) (context.Context, trace.Span) {
	parent := telemetry.ContextWithTraceParent(ctx, traceParent)
	return otel.Tracer("github.com/goodaarzii/Chirypto/internal/platform/messaging").Start(parent, "nats "+operation,
		trace.WithSpanKind(kind),
		trace.WithAttributes(natsSpanAttributes(subject, operation)...),
	)
}

func natsSpanAttributes(subject, operation string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("messaging.system", "nats"),
		attribute.String("messaging.destination.name", boundedNATSSubject(subject)),
		attribute.String("messaging.operation.type", operation),
	}
}

func boundedNATSSubject(subject string) string {
	switch subject {
	case MarketQuoteUpdatedSubject, AlertRuleUpsertedSubject, AlertRuleDeletedSubject, AlertTriggeredSubject, NotificationDeliverySubject:
		return subject
	default:
		return "other"
	}
}

type natsHeaderCarrier struct {
	header nats.Header
}

func (c natsHeaderCarrier) Get(key string) string {
	return c.header.Get(key)
}

func (c natsHeaderCarrier) Set(key, value string) {
	c.header.Set(key, value)
}

func (c natsHeaderCarrier) Keys() []string {
	keys := make([]string, 0, len(c.header))
	for key := range c.header {
		keys = append(keys, key)
	}
	return keys
}

func (c *Client) observe(operation string, err error, ctx context.Context, duration time.Duration) {
	if c != nil {
		recordNATSOperation(c.observer, operation, err, ctx, duration)
	}
}

func recordNATSOperation(observer NATSObserver, operation string, err error, ctx context.Context, duration time.Duration) {
	if observer == nil {
		return
	}
	outcome := "success"
	if err != nil {
		outcome = "failure"
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || (ctx != nil && ctx.Err() != nil) {
			outcome = "canceled"
		}
	}
	observer.ObserveNATS(operation, outcome, duration)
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
