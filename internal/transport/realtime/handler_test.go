package realtime

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	"github.com/goodaarzii/Chirypto/internal/platform/authjwt"
	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
	"github.com/goodaarzii/Chirypto/internal/platform/observability"
	apprealtime "github.com/goodaarzii/Chirypto/internal/realtime"
)

const testJWTKeyID = "realtime-test"

func TestHandshakeRejectsMissingInvalidAndExpiredTokens(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Minute)
	expiredToken := signTestToken(t, privateKey, issuedAt, issuedAt.Add(time.Minute))
	tests := []struct {
		name          string
		authorization []string
	}{
		{name: "missing"},
		{name: "invalid", authorization: []string{"Bearer not-a-jwt"}},
		{name: "wrong scheme", authorization: []string{"Basic not-a-jwt"}},
		{name: "duplicate headers", authorization: []string{"Bearer not-a-jwt", "Bearer not-a-jwt"}},
		{name: "expired", authorization: []string{"Bearer " + expiredToken}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/ws", nil)
			for _, authorization := range tt.authorization {
				request.Header.Add("Authorization", authorization)
			}
			response := httptest.NewRecorder()
			NewHandler(context.Background(), verifier).ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusUnauthorized)
			}
			if response.Header().Get("Upgrade") != "" {
				t.Fatal("rejected handshake included an upgrade response")
			}
		})
	}
}

func TestHandshakeRejectsQueryCredentialsAndOrigin(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	now := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, now, now.Add(5*time.Minute))
	tests := []struct {
		name    string
		url     string
		origins []string
		want    int
	}{
		{name: "query credential", url: "/ws?access_token=" + token, want: http.StatusBadRequest},
		{name: "origin header", url: "/ws", origins: []string{"https://client.example"}, want: http.StatusForbidden},
		{name: "multiple origin headers", url: "/ws", origins: []string{"", "https://client.example"}, want: http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, tt.url, nil)
			request.Header.Set("Authorization", "Bearer "+token)
			for _, origin := range tt.origins {
				request.Header.Add("Origin", origin)
			}
			response := httptest.NewRecorder()
			NewHandler(context.Background(), verifier).ServeHTTP(response, request)
			if response.Code != tt.want {
				t.Fatalf("status = %d, want %d", response.Code, tt.want)
			}
			if response.Header().Get("Upgrade") != "" {
				t.Fatal("rejected handshake included an upgrade response")
			}
		})
	}
}

func TestHandshakeUnavailableWithoutVerifier(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	response := httptest.NewRecorder()
	NewHandler(context.Background(), nil).ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
}

func TestPingReturnsPong(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	connection, ctx := dialTestRealtime(t, verifier, token)
	if err := connection.Write(ctx, websocket.MessageText, []byte(`{"type":"ping","request_id":"ping-1"}`)); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	messageType, payload, err := connection.Read(ctx)
	if err != nil {
		t.Fatalf("read pong: %v", err)
	}
	if messageType != websocket.MessageText || string(payload) != `{"type":"pong","request_id":"ping-1"}` {
		t.Fatalf("pong = (%v, %s), want matching text pong", messageType, payload)
	}
}

func TestWebSocketLifecycleLogsCarryRequestAndTraceCorrelation(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	traceID := trace.TraceID{1}
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     trace.SpanID{1},
		TraceFlags: trace.FlagsSampled,
	})
	requestHandler := httpmiddleware.Middleware(logger, NewHandler(context.Background(), verifier))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestContext := trace.ContextWithSpanContext(r.Context(), spanContext)
		requestHandler.ServeHTTP(w, r.WithContext(requestContext))
	})
	server := httptest.NewServer(handler)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	requestHeaders := make(http.Header)
	requestHeaders.Set("Authorization", "Bearer "+token)
	requestHeaders.Set("X-Correlation-ID", "ws-correlation-1")
	connection, _, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{HTTPHeader: requestHeaders})
	if err != nil {
		server.Close()
		t.Fatalf("dial realtime websocket: %v", err)
	}
	if err := connection.Close(websocket.StatusNormalClosure, "test complete"); err != nil {
		connection.CloseNow()
		server.Close()
		t.Fatalf("close realtime websocket: %v", err)
	}
	server.Close()

	traceIDText := traceID.String()
	for _, event := range []string{"realtime websocket connection opened", "realtime websocket connection closed"} {
		foundCorrelatedEvent := false
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, event) {
				foundCorrelatedEvent = strings.Contains(line, `"request_id":"`) &&
					strings.Contains(line, `"correlation_id":"ws-correlation-1"`) &&
					strings.Contains(line, `"trace_id":"`+traceIDText+`"`)
				break
			}
		}
		if !foundCorrelatedEvent {
			t.Errorf("no %q lifecycle log with request/correlation/trace IDs found in:\n%s", event, logs.String())
		}
	}
}

func TestRealtimeMetricsObserveAuthenticatedConnectionAndMessage(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	metrics, metricsHandler, err := observability.NewRealtime()
	if err != nil {
		t.Fatalf("create realtime metrics: %v", err)
	}
	t.Cleanup(func() {
		if err := metrics.Shutdown(t.Context()); err != nil {
			t.Errorf("shutdown realtime metrics: %v", err)
		}
	})
	assetID := uuid.NewString()
	hub := apprealtime.NewHub()
	assetLookup := testAssetLookup{existing: map[string]bool{assetID: true}}
	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetrics(
		context.Background(), verifier, hub, assetLookup, metrics,
	))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	requestHeaders := make(http.Header)
	requestHeaders.Set("Authorization", "Bearer "+token)
	connection, _, err := websocket.Dial(ctx, server.URL, &websocket.DialOptions{HTTPHeader: requestHeaders})
	if err != nil {
		t.Fatalf("dial realtime websocket: %v", err)
	}
	defer connection.CloseNow()
	if err := connection.Write(ctx, websocket.MessageText, []byte(`{"type":"ping","request_id":"metrics-test"}`)); err != nil {
		t.Fatalf("write application ping: %v", err)
	}
	if _, _, err := connection.Read(ctx); err != nil {
		t.Fatalf("read application pong: %v", err)
	}
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "metrics-subscribe", AssetIDs: []string{assetID}, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "subscribed" {
		t.Fatalf("subscribe response = %+v, want subscribed", response)
	}
	processedAt := time.Now().UTC().Truncate(time.Second)
	if err := hub.Publish(apprealtime.QuoteUpdate{
		EventID: uuid.NewString(), AssetID: assetID, QuoteCurrency: "USD", Price: "1.25",
		ProviderID: "test", EventTime: processedAt, ReceivedAt: processedAt, ProcessedAt: processedAt, Freshness: "fresh",
	}); err != nil {
		t.Fatalf("publish quote update: %v", err)
	}
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "quote_update" {
		t.Fatalf("quote delivery = %+v, want quote_update", response)
	}
	if err := connection.Close(websocket.StatusNormalClosure, "test complete"); err != nil {
		t.Fatalf("close realtime websocket: %v", err)
	}

	response := httptest.NewRecorder()
	metricsHandler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	text := response.Body.String()
	for _, sample := range []struct {
		name   string
		value  string
		labels []string
	}{
		{name: "realtime_websocket_handshakes_total", value: "1", labels: []string{`outcome="accepted"`}},
		{name: "realtime_websocket_connections_active", value: "0"},
		{name: "realtime_websocket_messages_total", value: "1", labels: []string{`type="ping"`}},
		{name: "realtime_websocket_quote_deliveries_total", value: "1", labels: []string{`outcome="sent"`}},
	} {
		if !hasRealtimeMetricSample(text, sample.name, sample.value, sample.labels...) {
			t.Errorf("metrics output missing %s sample with value %s and labels %v:\n%s", sample.name, sample.value, sample.labels, text)
		}
	}
}

func hasRealtimeMetricSample(metricsText, name, value string, labels ...string) bool {
	for _, line := range strings.Split(metricsText, "\n") {
		if !strings.HasPrefix(line, name+"{") || !strings.HasSuffix(line, "} "+value) {
			continue
		}
		matchesLabels := true
		for _, label := range labels {
			if !strings.Contains(line, label) {
				matchesLabels = false
				break
			}
		}
		if matchesLabels {
			return true
		}
	}
	return false
}

func TestHeartbeatKeepsResponsiveConnectionOpen(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	heartbeatInterval := 10 * time.Millisecond
	connection, ctx := dialTestRealtimeWithHeartbeat(t, verifier, token, heartbeatInterval, 40*time.Millisecond)

	type readResult struct {
		payload []byte
		err     error
	}
	reads := make(chan readResult, 1)
	go func() {
		_, payload, err := connection.Read(ctx)
		reads <- readResult{payload: payload, err: err}
	}()
	time.Sleep(100 * time.Millisecond)
	if err := connection.Write(ctx, websocket.MessageText, []byte(`{"type":"ping","request_id":"after-heartbeat"}`)); err != nil {
		t.Fatalf("write ping after server heartbeats: %v", err)
	}
	select {
	case result := <-reads:
		if result.err != nil || string(result.payload) != `{"type":"pong","request_id":"after-heartbeat"}` {
			t.Fatalf("response after server heartbeats = (%s, %v), want matching pong", result.payload, result.err)
		}
	case <-ctx.Done():
		t.Fatal("responsive connection did not receive application pong")
	}
}

func TestHeartbeatClosesConnectionWithoutPong(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	heartbeatInterval := 20 * time.Millisecond
	heartbeatTimeout := 40 * time.Millisecond
	connection, ctx := dialTestRealtimeWithHeartbeat(t, verifier, token, heartbeatInterval, heartbeatTimeout)

	time.Sleep(heartbeatInterval + heartbeatTimeout + 50*time.Millisecond)
	if _, _, err := connection.Read(ctx); err == nil {
		t.Fatal("connection remained open without replying to server heartbeat")
	}
}

func TestSubscribeAndUnsubscribe(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	connection, ctx := dialTestRealtime(t, verifier, token)
	assetIDs := []string{uuid.NewString(), uuid.NewString()}
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:          "subscribe",
		RequestID:     "subscribe-1",
		AssetIDs:      assetIDs,
		QuoteCurrency: "USD",
	})
	subscribed := readRealtimeMessage(t, connection, ctx)
	if subscribed.Type != "subscribed" || subscribed.RequestID != "subscribe-1" ||
		subscribed.QuoteCurrency != "USD" || subscribed.SubscriptionID == "" {
		t.Fatalf("subscribe response = %+v, want subscribed acknowledgement", subscribed)
	}
	if !equalStrings(subscribed.AssetIDs, assetIDs) {
		t.Fatalf("subscribed asset IDs = %v, want %v", subscribed.AssetIDs, assetIDs)
	}
	if id, err := uuid.Parse(subscribed.SubscriptionID); err != nil || id.String() != subscribed.SubscriptionID {
		t.Fatalf("subscription ID = %q, want canonical UUID (error %v)", subscribed.SubscriptionID, err)
	}

	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:           "unsubscribe",
		RequestID:      "unsubscribe-1",
		SubscriptionID: subscribed.SubscriptionID,
	})
	unsubscribed := readRealtimeMessage(t, connection, ctx)
	if unsubscribed.Type != "unsubscribed" || unsubscribed.RequestID != "unsubscribe-1" ||
		unsubscribed.SubscriptionID != subscribed.SubscriptionID {
		t.Fatalf("unsubscribe response = %+v, want matching unsubscribed acknowledgement", unsubscribed)
	}
}

func TestQuoteUpdateIsDeliveredToSubscribedWebSocket(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	hub := apprealtime.NewHub()
	connection, ctx := dialTestRealtimeWithHub(t, verifier, token, hub)
	assetID := uuid.NewString()
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:          "subscribe",
		RequestID:     "subscribe-quote",
		AssetIDs:      []string{assetID},
		QuoteCurrency: "USD",
	})
	subscribed := readRealtimeMessage(t, connection, ctx)
	if subscribed.Type != "subscribed" {
		t.Fatalf("subscribe response = %+v, want subscribed", subscribed)
	}
	processedAt := time.Now().UTC().Truncate(time.Second)
	quote := apprealtime.QuoteUpdate{
		EventID:       uuid.NewString(),
		AssetID:       assetID,
		QuoteCurrency: "USD",
		Price:         "456.789",
		ProviderID:    "coinlore",
		EventTime:     processedAt.Add(-time.Second),
		ReceivedAt:    processedAt.Add(-time.Second / 2),
		ProcessedAt:   processedAt,
		Freshness:     "stale",
	}
	if err := hub.Publish(quote); err != nil {
		t.Fatalf("publish quote to hub: %v", err)
	}
	update := readRealtimeMessage(t, connection, ctx)
	if update.Type != "quote_update" || update.AssetID != assetID || update.QuoteCurrency != "USD" ||
		update.Price != quote.Price || update.ProviderID != quote.ProviderID || !update.IsStale ||
		update.EventTime != quote.EventTime.Format(time.RFC3339Nano) ||
		update.ReceivedAt != quote.ReceivedAt.Format(time.RFC3339Nano) ||
		update.ProcessedAt != quote.ProcessedAt.Format(time.RFC3339Nano) {
		t.Fatalf("quote update = %+v, want source quote fields and stale flag", update)
	}
}

func TestSlowWebSocketClientClosesWithTryAgainLater(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	hub := apprealtime.NewHub()
	metrics := &blockingQuoteMetrics{
		quoteWritten: make(chan struct{}),
		resumeWriter: make(chan struct{}),
	}
	var resumeWriterOnce sync.Once
	resumeWriter := func() {
		resumeWriterOnce.Do(func() { close(metrics.resumeWriter) })
	}
	t.Cleanup(resumeWriter)

	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetrics(
		context.Background(), verifier, hub, testAssetLookup{}, metrics,
	))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("dial realtime endpoint: %v", err)
	}
	defer connection.CloseNow()

	assetID := uuid.NewString()
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "subscribe-slow-client", AssetIDs: []string{assetID}, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "subscribed" {
		t.Fatalf("subscribe response = %+v, want subscribed", response)
	}
	publishQuote := func() {
		t.Helper()
		processedAt := time.Now().UTC().Truncate(time.Second)
		if err := hub.Publish(apprealtime.QuoteUpdate{
			EventID: uuid.NewString(), AssetID: assetID, QuoteCurrency: "USD", Price: "12.34",
			ProviderID: "test", EventTime: processedAt, ReceivedAt: processedAt,
			ProcessedAt: processedAt, Freshness: "fresh",
		}); err != nil {
			t.Fatalf("publish quote: %v", err)
		}
	}

	publishQuote()
	select {
	case <-metrics.quoteWritten:
	case <-ctx.Done():
		t.Fatalf("writer did not reach quote delivery: %v", ctx.Err())
	}
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "quote_update" || response.AssetID != assetID {
		t.Fatalf("first quote response = %+v, want quote update for asset %q", response, assetID)
	}

	for range apprealtime.QuoteQueueCapacity {
		publishQuote()
	}
	publishQuote()
	resumeWriter()

	if _, _, err := connection.Read(ctx); websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatalf("close status = %v, want try again later (1013), read error: %v", websocket.CloseStatus(err), err)
	}
}

func TestDuplicateQuoteEventIsSuppressedBeforeWebSocketDelivery(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	hub := apprealtime.NewHub()
	connection, ctx := dialTestRealtimeWithHub(t, verifier, token, hub)
	assetID := uuid.NewString()
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "subscribe-duplicate", AssetIDs: []string{assetID}, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "subscribed" {
		t.Fatalf("subscribe response = %+v, want subscribed", response)
	}

	processedAt := time.Now().UTC().Truncate(time.Second)
	quote := apprealtime.QuoteUpdate{
		EventID: uuid.NewString(), AssetID: assetID, QuoteCurrency: "USD", Price: "123.45",
		ProviderID: "test", EventTime: processedAt, ReceivedAt: processedAt, ProcessedAt: processedAt, Freshness: "fresh",
	}
	if err := hub.Publish(quote); err != nil {
		t.Fatalf("publish quote: %v", err)
	}
	if err := hub.Publish(quote); err != nil {
		t.Fatalf("publish duplicate quote: %v", err)
	}
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "quote_update" ||
		response.AssetID != assetID || response.Price != quote.Price {
		t.Fatalf("first quote response = %+v, want quote update for asset %q", response, assetID)
	}

	writeRealtimeMessage(t, connection, ctx, testClientMessage{Type: "ping", RequestID: "after-duplicate"})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "pong" || response.RequestID != "after-duplicate" {
		t.Fatalf("message after duplicate quote = %+v, want pong with no duplicate quote", response)
	}
}

func TestSubscribeRejectsUnregisteredAssetBeforeCommittingAnyState(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	knownAssetID := uuid.NewString()
	unknownAssetID := uuid.NewString()
	hub := apprealtime.NewHub()
	lookup := testAssetLookup{existing: map[string]bool{knownAssetID: true}}
	connection, ctx := dialTestRealtimeWithHubAndAssetLookup(t, verifier, token, hub, lookup)

	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "subscribe-mixed-assets",
		AssetIDs: []string{knownAssetID, unknownAssetID}, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "error" ||
		response.Code != "ASSET_NOT_FOUND" || response.RequestID != "subscribe-mixed-assets" {
		t.Fatalf("unknown-asset response = %+v, want ASSET_NOT_FOUND", response)
	}

	processedAt := time.Now().UTC().Truncate(time.Second)
	if err := hub.Publish(apprealtime.QuoteUpdate{
		EventID: uuid.NewString(), AssetID: knownAssetID, QuoteCurrency: "USD", Price: "1",
		ProviderID: "coinlore", EventTime: processedAt, ReceivedAt: processedAt, ProcessedAt: processedAt, Freshness: "fresh",
	}); err != nil {
		t.Fatalf("publish quote after rejected subscription: %v", err)
	}
	writeRealtimeMessage(t, connection, ctx, testClientMessage{Type: "ping", RequestID: "ping-after-rejection"})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "pong" || response.RequestID != "ping-after-rejection" {
		t.Fatalf("message after rejected subscription = %+v, want pong and no quote delivery", response)
	}

	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "subscribe-known-asset",
		AssetIDs: []string{knownAssetID}, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "subscribed" {
		t.Fatalf("known-asset response = %+v, want subscribed", response)
	}
}

func TestSubscribeFailsSafelyWhenMarketDataIsUnavailable(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	connection, ctx := dialTestRealtimeWithAssetLookup(t, verifier, token, testAssetLookup{err: errors.New("private dependency detail")})

	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "subscribe-unavailable",
		AssetIDs: []string{uuid.NewString()}, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "error" ||
		response.Code != "MARKET_DATA_UNAVAILABLE" || strings.Contains(response.Message, "private dependency detail") {
		t.Fatalf("dependency-failure response = %+v, want safe MARKET_DATA_UNAVAILABLE error", response)
	}
	writeRealtimeMessage(t, connection, ctx, testClientMessage{Type: "ping", RequestID: "ping-after-failure"})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "pong" {
		t.Fatalf("message after dependency failure = %+v, want pong", response)
	}
}

func TestSubscriptionAssetLimitIsAggregateAndReleasedOnUnsubscribe(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	connection, ctx := dialTestRealtime(t, verifier, token)
	assetIDs := make([]string, 100)
	for i := range assetIDs {
		assetIDs[i] = uuid.NewString()
	}
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:          "subscribe",
		RequestID:     "subscribe-full",
		AssetIDs:      assetIDs,
		QuoteCurrency: "USD",
	})
	subscribed := readRealtimeMessage(t, connection, ctx)
	if subscribed.Type != "subscribed" {
		t.Fatalf("initial subscribe response = %+v, want subscribed", subscribed)
	}

	extraAssetID := uuid.NewString()
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:          "subscribe",
		RequestID:     "subscribe-over-limit",
		AssetIDs:      []string{extraAssetID},
		QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "error" || response.Code != "RATE_LIMITED" {
		t.Fatalf("over-limit response = %+v, want RATE_LIMITED error", response)
	}

	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:           "unsubscribe",
		RequestID:      "unsubscribe-full",
		SubscriptionID: subscribed.SubscriptionID,
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "unsubscribed" {
		t.Fatalf("unsubscribe response = %+v, want unsubscribed", response)
	}

	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:          "subscribe",
		RequestID:     "subscribe-after-unsubscribe",
		AssetIDs:      []string{extraAssetID},
		QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "subscribed" {
		t.Fatalf("subscribe after unsubscribe response = %+v, want subscribed", response)
	}
}

func TestUnsubscribeKeepsOverlappingAssetSubscribed(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	connection, ctx := dialTestRealtime(t, verifier, token)
	assetID := uuid.NewString()
	var subscriptionIDs []string
	for i := 0; i < 2; i++ {
		writeRealtimeMessage(t, connection, ctx, testClientMessage{
			Type:          "subscribe",
			RequestID:     "subscribe-overlap-" + uuid.NewString(),
			AssetIDs:      []string{assetID},
			QuoteCurrency: "USD",
		})
		response := readRealtimeMessage(t, connection, ctx)
		if response.Type != "subscribed" {
			t.Fatalf("overlapping subscription response = %+v, want subscribed", response)
		}
		subscriptionIDs = append(subscriptionIDs, response.SubscriptionID)
	}

	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:           "unsubscribe",
		RequestID:      "unsubscribe-overlap-1",
		SubscriptionID: subscriptionIDs[0],
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "unsubscribed" {
		t.Fatalf("unsubscribe response = %+v, want unsubscribed", response)
	}

	newAssetIDs := make([]string, 100)
	for i := range newAssetIDs {
		newAssetIDs[i] = uuid.NewString()
	}
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:          "subscribe",
		RequestID:     "subscribe-overlapping-capacity",
		AssetIDs:      newAssetIDs,
		QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "error" || response.Code != "RATE_LIMITED" {
		t.Fatalf("capacity response = %+v, want RATE_LIMITED while overlapping subscription remains", response)
	}
}

func TestSubscriptionCountIsBounded(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	connection, ctx := dialTestRealtime(t, verifier, token)
	assetID := uuid.NewString()
	for i := 0; i < 100; i++ {
		writeRealtimeMessage(t, connection, ctx, testClientMessage{
			Type:          "subscribe",
			RequestID:     "subscribe-" + uuid.NewString(),
			AssetIDs:      []string{assetID},
			QuoteCurrency: "USD",
		})
		if response := readRealtimeMessage(t, connection, ctx); response.Type != "subscribed" {
			t.Fatalf("subscription %d response = %+v, want subscribed", i+1, response)
		}
	}
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type:          "subscribe",
		RequestID:     "subscribe-over-count-limit",
		AssetIDs:      []string{assetID},
		QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "error" || response.Code != "RATE_LIMITED" {
		t.Fatalf("over-count response = %+v, want RATE_LIMITED error", response)
	}
}

func TestSubscribeRejectsInvalidAssetAndQuoteCurrency(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	tests := []struct {
		name          string
		assetIDs      []string
		quoteCurrency string
	}{
		{name: "non-UUID asset ID", assetIDs: []string{"btc"}, quoteCurrency: "USD"},
		{name: "unsupported quote currency", assetIDs: []string{uuid.NewString()}, quoteCurrency: "EUR"},
		{name: "duplicate asset ID", assetIDs: func() []string { id := uuid.NewString(); return []string{id, id} }(), quoteCurrency: "USD"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			connection, ctx := dialTestRealtime(t, verifier, token)
			writeRealtimeMessage(t, connection, ctx, testClientMessage{
				Type:          "subscribe",
				RequestID:     "invalid-subscribe",
				AssetIDs:      tt.assetIDs,
				QuoteCurrency: tt.quoteCurrency,
			})
			if response := readRealtimeMessage(t, connection, ctx); response.Type != "error" || response.Code != "INVALID_MESSAGE" {
				t.Fatalf("invalid subscribe response = %+v, want INVALID_MESSAGE error", response)
			}
		})
	}
}

func TestPingRejectsMalformedRequests(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	tests := []struct {
		name    string
		payload string
	}{
		{name: "missing request ID", payload: `{"type":"ping"}`},
		{name: "empty request ID", payload: `{"type":"ping","request_id":""}`},
		{name: "unknown field", payload: `{"type":"ping","request_id":"ping-1","extra":true}`},
		{name: "trailing JSON", payload: `{"type":"ping","request_id":"ping-1"}{}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			connection, ctx := dialTestRealtime(t, verifier, token)
			if err := connection.Write(ctx, websocket.MessageText, []byte(tt.payload)); err != nil {
				t.Fatalf("write malformed ping: %v", err)
			}
			if _, _, err := connection.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Fatalf("close status = %v, want policy violation (error %v)", websocket.CloseStatus(err), err)
			}
		})
	}
}

func TestWebSocketRejectsOversizedMessage(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	connection, ctx := dialTestRealtime(t, verifier, token)
	payload := `{"type":"ping","request_id":"` + strings.Repeat("x", maxClientMessageBytes) + `"}`
	if err := connection.Write(ctx, websocket.MessageText, []byte(payload)); err != nil {
		t.Fatalf("write oversized message: %v", err)
	}
	if _, _, err := connection.Read(ctx); websocket.CloseStatus(err) != websocket.StatusMessageTooBig {
		t.Fatalf("close status = %v, want message too big (error %v)", websocket.CloseStatus(err), err)
	}
}

func TestHandshakeClosesConnectionAtTokenExpiry(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	expiresAt := issuedAt.Add(2 * time.Second)
	token := signTestToken(t, privateKey, issuedAt, expiresAt)
	server := httptest.NewServer(NewHandler(context.Background(), verifier))
	defer server.Close()

	dialContext, cancelDial := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancelDial()
	connection, response, err := websocket.Dial(dialContext, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("dial realtime endpoint: %v", err)
	}
	defer connection.CloseNow()
	if response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("handshake status = %d, want %d", response.StatusCode, http.StatusSwitchingProtocols)
	}

	readContext, cancelRead := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancelRead()
	started := time.Now()
	if _, _, err := connection.Read(readContext); err == nil {
		t.Fatal("connection remained open after token expiry")
	}
	elapsed := time.Since(started)
	if elapsed < 500*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("connection lifetime after handshake = %s, expected closure at token expiry", elapsed)
	}
}

func TestGatewayShutdownRequiresReconnectAndResubscription(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	assetID := uuid.NewString()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	startGateway := func() (context.CancelFunc, *apprealtime.Hub, *httptest.Server) {
		gatewayContext, stopGateway := context.WithCancel(context.Background())
		hub := apprealtime.NewHub()
		server := httptest.NewServer(NewHandlerWithHubAndAssetLookup(gatewayContext, verifier, hub, testAssetLookup{}))
		t.Cleanup(func() {
			stopGateway()
			server.Close()
		})
		return stopGateway, hub, server
	}
	dial := func(server *httptest.Server) *websocket.Conn {
		connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
		})
		if err != nil {
			t.Fatalf("dial realtime endpoint: %v", err)
		}
		return connection
	}

	stopFirstGateway, _, firstServer := startGateway()
	firstConnection := dial(firstServer)
	t.Cleanup(func() { _ = firstConnection.CloseNow() })
	writeRealtimeMessage(t, firstConnection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "before-restart", AssetIDs: []string{assetID}, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, firstConnection, ctx); response.Type != "subscribed" {
		t.Fatalf("first gateway subscription response = %+v, want subscribed", response)
	}

	stopFirstGateway()
	readContext, cancelRead := context.WithTimeout(ctx, time.Second)
	defer cancelRead()
	if _, _, err := firstConnection.Read(readContext); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("connection remained open after gateway shutdown")
	}
	_ = firstConnection.CloseNow()
	firstServer.Close()

	stopSecondGateway, secondHub, secondServer := startGateway()
	defer stopSecondGateway()
	defer secondServer.Close()
	secondConnection := dial(secondServer)
	defer secondConnection.CloseNow()
	writeRealtimeMessage(t, secondConnection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "after-restart", AssetIDs: []string{assetID}, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, secondConnection, ctx); response.Type != "subscribed" {
		t.Fatalf("reconnected gateway subscription response = %+v, want subscribed", response)
	}

	processedAt := time.Now().UTC().Truncate(time.Second)
	quote := apprealtime.QuoteUpdate{
		EventID: uuid.NewString(), AssetID: assetID, QuoteCurrency: "USD", Price: "12.34",
		ProviderID: "test", EventTime: processedAt, ReceivedAt: processedAt, ProcessedAt: processedAt, Freshness: "fresh",
	}
	if err := secondHub.Publish(quote); err != nil {
		t.Fatalf("publish quote after reconnect: %v", err)
	}
	if response := readRealtimeMessage(t, secondConnection, ctx); response.Type != "quote_update" ||
		response.AssetID != assetID || response.Price != quote.Price {
		t.Fatalf("quote after reconnect = %+v, want update for asset %q", response, assetID)
	}
}

func dialTestRealtime(t *testing.T, verifier *authjwt.Verifier, token string) (*websocket.Conn, context.Context) {
	return dialTestRealtimeWithHub(t, verifier, token, apprealtime.NewHub())
}

func dialTestRealtimeWithHub(t *testing.T, verifier *authjwt.Verifier, token string, hub *apprealtime.Hub) (*websocket.Conn, context.Context) {
	return dialTestRealtimeWithHubAndAssetLookup(t, verifier, token, hub, testAssetLookup{})
}

func dialTestRealtimeWithAssetLookup(t *testing.T, verifier *authjwt.Verifier, token string, lookup testAssetLookup) (*websocket.Conn, context.Context) {
	return dialTestRealtimeWithHubAndAssetLookup(t, verifier, token, apprealtime.NewHub(), lookup)
}

func dialTestRealtimeWithHubAndAssetLookup(t *testing.T, verifier *authjwt.Verifier, token string, hub *apprealtime.Hub, lookup testAssetLookup) (*websocket.Conn, context.Context) {
	return dialTestRealtimeWithHeartbeatAndDependencies(t, verifier, token, hub, lookup, websocketHeartbeatInterval, websocketHeartbeatTimeout)
}

func dialTestRealtimeWithHeartbeat(t *testing.T, verifier *authjwt.Verifier, token string, heartbeatInterval, heartbeatTimeout time.Duration) (*websocket.Conn, context.Context) {
	return dialTestRealtimeWithHeartbeatAndDependencies(t, verifier, token, apprealtime.NewHub(), testAssetLookup{}, heartbeatInterval, heartbeatTimeout)
}

func dialTestRealtimeWithHeartbeatAndDependencies(t *testing.T, verifier *authjwt.Verifier, token string, hub *apprealtime.Hub, lookup testAssetLookup, heartbeatInterval, heartbeatTimeout time.Duration) (*websocket.Conn, context.Context) {
	t.Helper()
	server := httptest.NewServer(newHandlerWithHeartbeatPolicy(context.Background(), verifier, hub, lookup, heartbeatInterval, heartbeatTimeout))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("dial realtime endpoint: %v", err)
	}
	t.Cleanup(func() {
		_ = connection.CloseNow()
	})
	return connection, ctx
}

type blockingQuoteMetrics struct {
	quoteWritten chan struct{}
	resumeWriter chan struct{}
	firstQuote   sync.Once
}

func (*blockingQuoteMetrics) RecordHandshake(string) {}

func (*blockingQuoteMetrics) ConnectionOpened() {}

func (*blockingQuoteMetrics) ConnectionClosed() {}

func (*blockingQuoteMetrics) RecordInboundMessage(string) {}

func (m *blockingQuoteMetrics) RecordQuoteDelivery(outcome string) {
	if outcome == "sent" {
		m.firstQuote.Do(func() {
			close(m.quoteWritten)
			<-m.resumeWriter
		})
	}
}

type testAssetLookup struct {
	existing map[string]bool
	err      error
}

func (l testAssetLookup) AssetExists(_ context.Context, assetID string) (bool, error) {
	if l.err != nil {
		return false, l.err
	}
	if l.existing == nil {
		return true, nil
	}
	return l.existing[assetID], nil
}

func writeRealtimeMessage(t *testing.T, connection *websocket.Conn, ctx context.Context, message testClientMessage) {
	t.Helper()
	payload, err := json.Marshal(message)
	if err != nil {
		t.Fatalf("encode client message: %v", err)
	}
	if err := connection.Write(ctx, websocket.MessageText, payload); err != nil {
		t.Fatalf("write client message: %v", err)
	}
}

func readRealtimeMessage(t *testing.T, connection *websocket.Conn, ctx context.Context) testServerMessage {
	t.Helper()
	messageType, payload, err := connection.Read(ctx)
	if err != nil {
		t.Fatalf("read server message: %v", err)
	}
	if messageType != websocket.MessageText {
		t.Fatalf("server message type = %v, want text", messageType)
	}
	var message testServerMessage
	if err := json.Unmarshal(payload, &message); err != nil {
		t.Fatalf("decode server message %q: %v", payload, err)
	}
	return message
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

type testClientMessage struct {
	Type           string   `json:"type"`
	RequestID      string   `json:"request_id"`
	AssetIDs       []string `json:"asset_ids,omitempty"`
	QuoteCurrency  string   `json:"quote_currency,omitempty"`
	SubscriptionID string   `json:"subscription_id,omitempty"`
}

type testServerMessage struct {
	Type           string   `json:"type"`
	RequestID      string   `json:"request_id"`
	SubscriptionID string   `json:"subscription_id"`
	AssetIDs       []string `json:"asset_ids"`
	QuoteCurrency  string   `json:"quote_currency"`
	Code           string   `json:"code"`
	Message        string   `json:"message"`
	AssetID        string   `json:"asset_id"`
	Price          string   `json:"price"`
	ProviderID     string   `json:"provider_id"`
	EventTime      string   `json:"event_time"`
	ReceivedAt     string   `json:"received_at"`
	ProcessedAt    string   `json:"processed_at"`
	IsStale        bool     `json:"is_stale"`
}

func newTestVerifier(t *testing.T) (*authjwt.Verifier, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate Ed25519 key: %v", err)
	}
	verifier, err := authjwt.NewVerifier(map[string]ed25519.PublicKey{testJWTKeyID: publicKey})
	if err != nil {
		t.Fatalf("create JWT verifier: %v", err)
	}
	return verifier, privateKey
}

func signTestToken(t *testing.T, privateKey ed25519.PrivateKey, issuedAt, expiresAt time.Time) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, testClaims{
		SessionID: uuid.NewString(),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "chirypto-api",
			Subject:   uuid.NewString(),
			Audience:  jwt.ClaimStrings{"chirypto-client"},
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			ID:        uuid.NewString(),
		},
	})
	token.Header["kid"] = testJWTKeyID
	signed, err := token.SignedString(privateKey)
	if err != nil {
		t.Fatalf("sign test access token: %v", err)
	}
	return signed
}

type testClaims struct {
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}
