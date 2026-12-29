package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	realtimeapp "github.com/goodaarzii/Chirypto/internal/app/realtime"
	"github.com/goodaarzii/Chirypto/internal/platform/authjwt"
	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
	"github.com/goodaarzii/Chirypto/internal/platform/logging"
	apprealtime "github.com/goodaarzii/Chirypto/internal/realtime"
)

const (
	maxClientMessageBytes          = 64 << 10
	maxRequestIDLength             = 128
	inboundMessageRatePerSecond    = 10
	inboundMessageBurst            = 100
	handshakeRateLimitAttempts     = 20
	ipHandshakeRateLimitAttempts   = 60
	maxRealtimeConnectionsPerUser  = 5
	maxAssetsPerConnection         = 100
	maxAssetsPerUser               = 100
	maxSubscriptionsPerConnection  = 100
	assetValidationTimeout         = 5 * time.Second
	assetReservationTimeout        = 3 * time.Second
	assetReservationCleanupTimeout = 2 * time.Second
	handshakeRateLimitTimeout      = 2 * time.Second
	connectionAdmissionTimeout     = 2 * time.Second
	inboundMessageLimitTimeout     = 2 * time.Second
	handshakeRateLimitWindow       = time.Minute
	assetReservationLeaseGrace     = time.Minute
	websocketHeartbeatInterval     = 30 * time.Second
	websocketHeartbeatTimeout      = 10 * time.Second
	websocketWriteTimeout          = 5 * time.Second
)

type pingMessage struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
}

type pongMessage struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
}

type subscribeMessage struct {
	Type          string   `json:"type"`
	RequestID     string   `json:"request_id"`
	AssetIDs      []string `json:"asset_ids"`
	QuoteCurrency string   `json:"quote_currency"`
}

type unsubscribeMessage struct {
	Type           string `json:"type"`
	RequestID      string `json:"request_id"`
	SubscriptionID string `json:"subscription_id"`
}

type subscribedMessage struct {
	Type           string   `json:"type"`
	RequestID      string   `json:"request_id"`
	SubscriptionID string   `json:"subscription_id"`
	AssetIDs       []string `json:"asset_ids"`
	QuoteCurrency  string   `json:"quote_currency"`
}

type unsubscribedMessage struct {
	Type           string `json:"type"`
	RequestID      string `json:"request_id"`
	SubscriptionID string `json:"subscription_id"`
}

type errorMessage struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id,omitempty"`
	Code      string `json:"code"`
	Message   string `json:"message"`
}

type quoteUpdateMessage struct {
	Type          string    `json:"type"`
	AssetID       string    `json:"asset_id"`
	QuoteCurrency string    `json:"quote_currency"`
	Price         string    `json:"price"`
	ProviderID    string    `json:"provider_id"`
	EventTime     time.Time `json:"event_time"`
	ReceivedAt    time.Time `json:"received_at"`
	ProcessedAt   time.Time `json:"processed_at"`
	IsStale       bool      `json:"is_stale"`
}

type subscriptionState struct {
	subscriptions map[string][]string
	assetCounts   map[string]int
}

type inboundMessageLimiter struct {
	tokens        float64
	ratePerSecond float64
	burst         float64
	lastRefill    time.Time
	initialized   bool
}

func newInboundMessageLimiter(ratePerSecond, burst int) inboundMessageLimiter {
	return inboundMessageLimiter{
		ratePerSecond: float64(ratePerSecond),
		burst:         float64(burst),
	}
}

func (l *inboundMessageLimiter) Allow(now time.Time) bool {
	if !l.initialized {
		l.tokens = l.burst
		l.lastRefill = now
		l.initialized = true
	} else if now.After(l.lastRefill) {
		l.tokens += now.Sub(l.lastRefill).Seconds() * l.ratePerSecond
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.lastRefill = now
	}
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

type AssetLookup interface {
	AssetExists(context.Context, string) (bool, error)
}

type UserAssetLimiter interface {
	AllowRealtimeHandshake(context.Context, uuid.UUID, int64, time.Duration) (bool, error)
	AllowRealtimeIPHandshake(context.Context, string, int64, time.Duration) (bool, error)
	AllowRealtimeMessage(context.Context, uuid.UUID, int, int) (bool, error)
	ReserveRealtimeConnection(context.Context, uuid.UUID, uuid.UUID, int, time.Time) (bool, error)
	ReleaseRealtimeConnection(context.Context, uuid.UUID, uuid.UUID) error
	Reserve(context.Context, uuid.UUID, uuid.UUID, []string, int, time.Time) (bool, error)
	Release(context.Context, uuid.UUID, uuid.UUID, []string) error
	ReleaseConnection(context.Context, uuid.UUID, uuid.UUID) error
}

type BrowserTicketRedeemer interface {
	Redeem(context.Context, string, string) (realtimeapp.BrowserTicket, bool, error)
}

type MetricsObserver interface {
	RecordHandshake(string)
	ConnectionOpened()
	ConnectionClosed()
	RecordInboundMessage(string)
	RecordQuoteDelivery(string)
}

func NewHandler(ctx context.Context, verifier *authjwt.Verifier) http.Handler {
	return NewHandlerWithHub(ctx, verifier, apprealtime.NewHub())
}

func NewHandlerWithHub(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub) http.Handler {
	return NewHandlerWithHubAndAssetLookup(ctx, verifier, hub, nil)
}

func NewHandlerWithHubAndAssetLookup(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup) http.Handler {
	return NewHandlerWithHubAndAssetLookupAndMetrics(ctx, verifier, hub, assetLookup, nil)
}

func NewHandlerWithHubAndAssetLookupAndMetrics(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup, metrics MetricsObserver) http.Handler {
	return newHandlerWithMetricsAndHeartbeatPolicy(ctx, verifier, hub, assetLookup, websocketHeartbeatInterval, websocketHeartbeatTimeout, metrics)
}

func NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup, metrics MetricsObserver, userAssetLimiter UserAssetLimiter) http.Handler {
	return newHandlerWithDependencies(ctx, verifier, hub, assetLookup, websocketHeartbeatInterval, websocketHeartbeatTimeout, metrics, userAssetLimiter)
}

func NewHandlerWithBrowserTickets(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup, metrics MetricsObserver, userAssetLimiter UserAssetLimiter, ticketRedeemer BrowserTicketRedeemer, allowedOrigins []string) http.Handler {
	return NewHandlerWithBrowserTicketsAndTrustedProxies(ctx, verifier, hub, assetLookup, metrics, userAssetLimiter, ticketRedeemer, allowedOrigins, nil)
}

func NewHandlerWithBrowserTicketsAndTrustedProxies(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup, metrics MetricsObserver, userAssetLimiter UserAssetLimiter, ticketRedeemer BrowserTicketRedeemer, allowedOrigins []string, trustedProxyCIDRs []netip.Prefix) http.Handler {
	return newHandlerWithBrowserTicketPolicy(
		ctx, verifier, hub, assetLookup, websocketHeartbeatInterval, websocketHeartbeatTimeout,
		metrics, userAssetLimiter, ticketRedeemer, allowedOrigins, trustedProxyCIDRs, inboundMessageRatePerSecond, inboundMessageBurst,
	)
}

func newHandlerWithHeartbeatPolicy(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup, heartbeatInterval, heartbeatTimeout time.Duration) http.Handler {
	return newHandlerWithMetricsAndHeartbeatPolicy(ctx, verifier, hub, assetLookup, heartbeatInterval, heartbeatTimeout, nil)
}

func newHandlerWithMetricsAndHeartbeatPolicy(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup, heartbeatInterval, heartbeatTimeout time.Duration, metrics MetricsObserver) http.Handler {
	return newHandlerWithDependencies(ctx, verifier, hub, assetLookup, heartbeatInterval, heartbeatTimeout, metrics, nil)
}

func newHandlerWithDependencies(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup, heartbeatInterval, heartbeatTimeout time.Duration, metrics MetricsObserver, userAssetLimiter UserAssetLimiter) http.Handler {
	return newHandlerWithMessageRatePolicy(
		ctx, verifier, hub, assetLookup, heartbeatInterval, heartbeatTimeout, metrics, userAssetLimiter,
		inboundMessageRatePerSecond, inboundMessageBurst,
	)
}

func newHandlerWithMessageRatePolicy(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup, heartbeatInterval, heartbeatTimeout time.Duration, metrics MetricsObserver, userAssetLimiter UserAssetLimiter, messageRatePerSecond, messageBurst int) http.Handler {
	return newHandlerWithBrowserTicketPolicy(
		ctx, verifier, hub, assetLookup, heartbeatInterval, heartbeatTimeout, metrics, userAssetLimiter,
		nil, nil, nil, messageRatePerSecond, messageBurst,
	)
}

func newHandlerWithBrowserTicketPolicy(ctx context.Context, verifier *authjwt.Verifier, hub *apprealtime.Hub, assetLookup AssetLookup, heartbeatInterval, heartbeatTimeout time.Duration, metrics MetricsObserver, userAssetLimiter UserAssetLimiter, ticketRedeemer BrowserTicketRedeemer, allowedOrigins []string, trustedProxyCIDRs []netip.Prefix, messageRatePerSecond, messageBurst int) http.Handler {
	if ctx == nil {
		ctx = context.Background()
	}
	if hub == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if metrics != nil {
				metrics.RecordHandshake("unavailable")
			}
			http.Error(w, "realtime service is not configured", http.StatusServiceUnavailable)
		})
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			if metrics != nil {
				metrics.RecordHandshake("query_rejected")
			}
			http.Error(w, "query parameters are not supported", http.StatusBadRequest)
			return
		}
		if userAssetLimiter != nil {
			clientIP, ok := httpmiddleware.ClientIP(r.RemoteAddr, r.Header.Values("X-Forwarded-For"), trustedProxyCIDRs)
			if !ok {
				if metrics != nil {
					metrics.RecordHandshake("rate_limit_unavailable")
				}
				http.Error(w, "realtime service is temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			limitContext, cancelLimit := context.WithTimeout(r.Context(), handshakeRateLimitTimeout)
			allowed, limitErr := userAssetLimiter.AllowRealtimeIPHandshake(
				limitContext, clientIP.String(), ipHandshakeRateLimitAttempts, handshakeRateLimitWindow,
			)
			cancelLimit()
			if limitErr != nil {
				if metrics != nil {
					metrics.RecordHandshake("rate_limit_unavailable")
				}
				http.Error(w, "realtime service is temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			if !allowed {
				if metrics != nil {
					metrics.RecordHandshake("rate_limited")
				}
				w.Header().Set("Retry-After", strconv.FormatInt(int64(handshakeRateLimitWindow/time.Second), 10))
				http.Error(w, "too many realtime connection attempts", http.StatusTooManyRequests)
				return
			}
		}
		var verified authjwt.VerifiedClaims
		originValues := r.Header.Values("Origin")
		if len(originValues) > 0 {
			origin, allowed := httpmiddleware.AllowedOrigin(originValues, allowedOrigins)
			if !allowed {
				if metrics != nil {
					metrics.RecordHandshake("origin_rejected")
				}
				http.Error(w, "origin is not allowed", http.StatusForbidden)
				return
			}
			rawTicket, validTicketProtocol := browserTicketFromSubprotocol(r.Header.Values("Sec-WebSocket-Protocol"))
			if len(r.Header.Values("Authorization")) > 0 || !validTicketProtocol {
				if metrics != nil {
					metrics.RecordHandshake("unauthorized")
				}
				writeUnauthorized(w)
				return
			}
			if ticketRedeemer == nil {
				if metrics != nil {
					metrics.RecordHandshake("ticket_unavailable")
				}
				http.Error(w, "realtime service is temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			ticketContext, cancelTicket := context.WithTimeout(r.Context(), handshakeRateLimitTimeout)
			ticket, found, ticketErr := ticketRedeemer.Redeem(ticketContext, rawTicket, origin)
			cancelTicket()
			if ticketErr != nil {
				if metrics != nil {
					metrics.RecordHandshake("ticket_unavailable")
				}
				http.Error(w, "realtime service is temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			if !found || ticket.UserID == uuid.Nil || ticket.SessionID == uuid.Nil || !ticket.AccessExpires.After(time.Now().UTC()) {
				if metrics != nil {
					metrics.RecordHandshake("unauthorized")
				}
				writeUnauthorized(w)
				return
			}
			verified = authjwt.VerifiedClaims{UserID: ticket.UserID, SessionID: ticket.SessionID, ExpiresAt: ticket.AccessExpires}
		} else {
			if hasBrowserTicketSubprotocol(r.Header.Values("Sec-WebSocket-Protocol")) {
				if metrics != nil {
					metrics.RecordHandshake("unauthorized")
				}
				writeUnauthorized(w)
				return
			}
			if verifier == nil {
				if metrics != nil {
					metrics.RecordHandshake("unavailable")
				}
				http.Error(w, "realtime service is not configured", http.StatusServiceUnavailable)
				return
			}
			rawToken, ok := bearerToken(r)
			if !ok {
				if metrics != nil {
					metrics.RecordHandshake("unauthorized")
				}
				writeUnauthorized(w)
				return
			}
			var err error
			verified, err = verifier.Verify(rawToken, time.Now().UTC())
			if err != nil {
				if metrics != nil {
					metrics.RecordHandshake("unauthorized")
				}
				writeUnauthorized(w)
				return
			}
		}
		if !verified.ExpiresAt.After(time.Now().UTC()) {
			if metrics != nil {
				metrics.RecordHandshake("unauthorized")
			}
			writeUnauthorized(w)
			return
		}
		if userAssetLimiter == nil {
			if metrics != nil {
				metrics.RecordHandshake("rate_limit_unavailable")
			}
			http.Error(w, "realtime service is temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		limitContext, cancelLimit := context.WithTimeout(r.Context(), handshakeRateLimitTimeout)
		allowed, limitErr := userAssetLimiter.AllowRealtimeHandshake(
			limitContext, verified.UserID, handshakeRateLimitAttempts, handshakeRateLimitWindow,
		)
		cancelLimit()
		if limitErr != nil {
			if metrics != nil {
				metrics.RecordHandshake("rate_limit_unavailable")
			}
			http.Error(w, "realtime service is temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		if !allowed {
			if metrics != nil {
				metrics.RecordHandshake("rate_limited")
			}
			w.Header().Set("Retry-After", strconv.FormatInt(int64(handshakeRateLimitWindow/time.Second), 10))
			http.Error(w, "too many realtime connection attempts", http.StatusTooManyRequests)
			return
		}
		connectionID := uuid.New()
		connectionLeaseExpiresAt := verified.ExpiresAt.Add(assetReservationLeaseGrace)
		connectionLogger := httpmiddleware.LoggerFromContext(r.Context(), nil)
		releaseConnectionLease := func() {
			cleanupContext, cancelCleanup := context.WithTimeout(context.Background(), assetReservationCleanupTimeout)
			if err := userAssetLimiter.ReleaseRealtimeConnection(cleanupContext, verified.UserID, connectionID); err != nil {
				connectionLogger.WarnContext(context.Background(), "release realtime connection admission failed", "error_category", logging.SafeErrorCategory(err))
			}
			cancelCleanup()
		}
		connectionLimitContext, cancelConnectionLimit := context.WithTimeout(r.Context(), connectionAdmissionTimeout)
		connectionAllowed, connectionLimitErr := userAssetLimiter.ReserveRealtimeConnection(
			connectionLimitContext, verified.UserID, connectionID, maxRealtimeConnectionsPerUser, connectionLeaseExpiresAt,
		)
		cancelConnectionLimit()
		if connectionLimitErr != nil {
			releaseConnectionLease()
			if metrics != nil {
				metrics.RecordHandshake("connection_limit_unavailable")
			}
			http.Error(w, "realtime service is temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		if !connectionAllowed {
			if metrics != nil {
				metrics.RecordHandshake("connection_limited")
			}
			w.Header().Set("Retry-After", strconv.FormatInt(int64(handshakeRateLimitWindow/time.Second), 10))
			http.Error(w, "too many active realtime connections", http.StatusTooManyRequests)
			return
		}
		defer releaseConnectionLease()

		connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OriginPatterns: allowedOrigins,
			Subprotocols:   []string{"chirypto.v1"},
		})
		if err != nil {
			if metrics != nil {
				metrics.RecordHandshake("upgrade_failed")
			}
			return
		}
		if metrics != nil {
			metrics.RecordHandshake("accepted")
		}
		connectionLogger.Info("realtime websocket connection opened")

		connection.SetReadLimit(maxClientMessageBytes)
		connectionContext, cancel := context.WithDeadline(ctx, verified.ExpiresAt)
		defer cancel()
		handlerDone := make(chan struct{})
		shutdownDone := make(chan struct{})
		go func() {
			defer close(shutdownDone)
			select {
			case <-connectionContext.Done():
			case <-handlerDone:
			}
			if ctx.Err() != nil {
				_ = connection.Close(websocket.StatusGoingAway, "server shutting down")
			} else if connectionContext.Err() != nil {
				_ = connection.Close(websocket.StatusPolicyViolation, "session expired")
			}
		}()
		client := hub.Register()
		if metrics != nil {
			metrics.ConnectionOpened()
		}
		writerContext, cancelWriter := context.WithCancel(connectionContext)
		writerDone := make(chan struct{})
		reservationsAttempted := false
		go func() {
			defer close(writerDone)
			writeMessages(writerContext, connection, client, heartbeatInterval, heartbeatTimeout, metrics)
		}()
		defer func() {
			close(handlerDone)
			<-shutdownDone
			cancelWriter()
			client.Close()
			<-writerDone
			_ = connection.CloseNow()
			if userAssetLimiter != nil && reservationsAttempted {
				cleanupContext, cancelCleanup := context.WithTimeout(context.Background(), assetReservationCleanupTimeout)
				if err := userAssetLimiter.ReleaseConnection(cleanupContext, verified.UserID, connectionID); err != nil {
					connectionLogger.WarnContext(connectionContext, "release realtime user asset reservations failed", "error_category", logging.SafeErrorCategory(err))
				}
				cancelCleanup()
			}
			if metrics != nil {
				metrics.ConnectionClosed()
			}
			connectionLogger.Info("realtime websocket connection closed")
		}()
		subscriptions := subscriptionState{
			subscriptions: make(map[string][]string),
			assetCounts:   make(map[string]int),
		}
		inboundMessages := newInboundMessageLimiter(messageRatePerSecond, messageBurst)
		for {
			frameType, payload, err := connection.Read(context.Background())
			if err != nil {
				return
			}
			if frameType != websocket.MessageText {
				_ = connection.Close(websocket.StatusPolicyViolation, "invalid or unsupported message")
				return
			}
			if !inboundMessages.Allow(time.Now()) {
				_ = connection.Close(websocket.StatusPolicyViolation, "message rate exceeded")
				return
			}
			messageLimitContext, cancelMessageLimit := context.WithTimeout(connectionContext, inboundMessageLimitTimeout)
			allowed, messageLimitErr := userAssetLimiter.AllowRealtimeMessage(
				messageLimitContext, verified.UserID, messageRatePerSecond, messageBurst,
			)
			cancelMessageLimit()
			if messageLimitErr != nil {
				_ = connection.Close(websocket.StatusTryAgainLater, "message rate limit unavailable")
				return
			}
			if !allowed {
				_ = connection.Close(websocket.StatusPolicyViolation, "message rate exceeded")
				return
			}

			messageType, ok := clientMessageType(payload)
			if !ok {
				if metrics != nil {
					metrics.RecordInboundMessage("invalid")
				}
				_ = connection.Close(websocket.StatusPolicyViolation, "invalid or unsupported message")
				return
			}
			if metrics != nil {
				metrics.RecordInboundMessage(messageType)
			}

			switch messageType {
			case "ping":
				var request pingMessage
				if !decodeMessage(payload, &request) || !validRequestID(request.RequestID) {
					_ = connection.Close(websocket.StatusPolicyViolation, "invalid or unsupported message")
					return
				}
				if !queueMessage(client, pongMessage{Type: "pong", RequestID: request.RequestID}) {
					return
				}
			case "subscribe":
				var request subscribeMessage
				if !decodeMessage(payload, &request) {
					if !queueMessage(client, errorMessage{
						Type: "error", Code: "INVALID_MESSAGE", Message: "invalid subscription request",
					}) {
						return
					}
					continue
				}
				response, code, message := subscriptions.prepareSubscribe(request)
				if code != "" {
					requestID := request.RequestID
					if !validRequestID(requestID) {
						requestID = ""
					}
					if !queueMessage(client, errorMessage{
						Type: "error", RequestID: requestID, Code: code, Message: message,
					}) {
						return
					}
					continue
				}
				if code, message := validateSubscriptionAssets(connectionContext, assetLookup, response.AssetIDs); code != "" {
					requestID := request.RequestID
					if !validRequestID(requestID) {
						requestID = ""
					}
					if !queueMessage(client, errorMessage{
						Type: "error", RequestID: requestID, Code: code, Message: message,
					}) {
						return
					}
					continue
				}
				assetsToReserve := subscriptions.newAssets(response.AssetIDs)
				if len(assetsToReserve) > 0 {
					if userAssetLimiter == nil {
						if !queueMessage(client, errorMessage{
							Type: "error", RequestID: request.RequestID, Code: "RATE_LIMIT_UNAVAILABLE",
							Message: "subscription limit is temporarily unavailable",
						}) {
							return
						}
						continue
					}
					reservationsAttempted = true
					reservationContext, cancelReservation := context.WithTimeout(connectionContext, assetReservationTimeout)
					allowed, reserveErr := userAssetLimiter.Reserve(
						reservationContext, verified.UserID, connectionID, assetsToReserve,
						maxAssetsPerUser, verified.ExpiresAt.Add(assetReservationLeaseGrace),
					)
					cancelReservation()
					if reserveErr != nil {
						if !queueMessage(client, errorMessage{
							Type: "error", RequestID: request.RequestID, Code: "RATE_LIMIT_UNAVAILABLE",
							Message: "subscription limit is temporarily unavailable",
						}) {
							return
						}
						continue
					}
					if !allowed {
						if !queueMessage(client, errorMessage{
							Type: "error", RequestID: request.RequestID, Code: "RATE_LIMITED",
							Message: "user subscription limit exceeded",
						}) {
							return
						}
						continue
					}
				}
				responsePayload, err := json.Marshal(response)
				if err != nil || !client.SubscribeAndSend(response.SubscriptionID, response.AssetIDs, response.QuoteCurrency, responsePayload) {
					return
				}
				subscriptions.commitSubscribe(response)
			case "unsubscribe":
				var request unsubscribeMessage
				if !decodeMessage(payload, &request) {
					if !queueMessage(client, errorMessage{
						Type: "error", Code: "INVALID_MESSAGE", Message: "invalid unsubscribe request",
					}) {
						return
					}
					continue
				}
				response, code, message := subscriptions.prepareUnsubscribe(request)
				if code != "" {
					requestID := request.RequestID
					if !validRequestID(requestID) {
						requestID = ""
					}
					if !queueMessage(client, errorMessage{
						Type: "error", RequestID: requestID, Code: code, Message: message,
					}) {
						return
					}
					continue
				}
				assetsToRelease := subscriptions.assetsToRelease(response.SubscriptionID)
				responsePayload, err := json.Marshal(response)
				if err != nil || !client.UnsubscribeAndSend(response.SubscriptionID, responsePayload) {
					return
				}
				subscriptions.commitUnsubscribe(response)
				if userAssetLimiter != nil && len(assetsToRelease) > 0 {
					releaseContext, cancelRelease := context.WithTimeout(connectionContext, assetReservationTimeout)
					if err := userAssetLimiter.Release(releaseContext, verified.UserID, connectionID, assetsToRelease); err != nil {
						connectionLogger.WarnContext(connectionContext, "release realtime user asset reservations failed", "error_category", logging.SafeErrorCategory(err))
					}
					cancelRelease()
				}
			default:
				_ = connection.Close(websocket.StatusPolicyViolation, "invalid or unsupported message")
				return
			}
		}
	})
}

func queueMessage(client *apprealtime.Client, message any) bool {
	payload, err := json.Marshal(message)
	if err != nil {
		client.Close()
		return false
	}
	return client.Send(payload)
}

func validateSubscriptionAssets(ctx context.Context, lookup AssetLookup, assetIDs []string) (string, string) {
	if lookup == nil {
		return "MARKET_DATA_UNAVAILABLE", "asset catalog is temporarily unavailable"
	}
	validationContext, cancel := context.WithTimeout(ctx, assetValidationTimeout)
	defer cancel()
	for _, assetID := range assetIDs {
		exists, err := lookup.AssetExists(validationContext, assetID)
		if err != nil {
			return "MARKET_DATA_UNAVAILABLE", "asset catalog is temporarily unavailable"
		}
		if !exists {
			return "ASSET_NOT_FOUND", "one or more assets are not registered"
		}
	}
	return "", ""
}

func writeMessages(ctx context.Context, connection *websocket.Conn, client *apprealtime.Client, heartbeatInterval, heartbeatTimeout time.Duration, metrics MetricsObserver) {
	heartbeatTicker := time.NewTicker(heartbeatInterval)
	defer heartbeatTicker.Stop()
	for {
		select {
		case <-client.Done():
			status := websocket.StatusNormalClosure
			reason := ""
			if client.IsSlow() {
				status = websocket.StatusTryAgainLater
				reason = "client is too slow"
			}
			_ = connection.Close(status, reason)
			return
		default:
		}
		select {
		case <-ctx.Done():
			return
		case <-client.Done():
			continue
		case <-heartbeatTicker.C:
			heartbeatContext, cancel := context.WithTimeout(ctx, heartbeatTimeout)
			err := connection.Ping(heartbeatContext)
			cancel()
			if err != nil {
				client.Close()
				if ctx.Err() == nil {
					_ = connection.CloseNow()
				}
				return
			}
		case delivery := <-client.Deliveries():
			var err error
			if delivery.Quote != nil {
				quote := delivery.Quote
				err = writeMessage(ctx, connection, quoteUpdateMessage{
					Type:          "quote_update",
					AssetID:       quote.AssetID,
					QuoteCurrency: quote.QuoteCurrency,
					Price:         quote.Price,
					ProviderID:    quote.ProviderID,
					EventTime:     quote.EventTime,
					ReceivedAt:    quote.ReceivedAt,
					ProcessedAt:   quote.ProcessedAt,
					IsStale:       quote.Freshness == "stale",
				})
				if metrics != nil {
					outcome := "sent"
					if err != nil {
						outcome = "failed"
					}
					metrics.RecordQuoteDelivery(outcome)
				}
			} else {
				err = writePayload(ctx, connection, delivery.Payload)
			}
			if err != nil {
				client.Close()
				if ctx.Err() == nil {
					_ = connection.CloseNow()
				}
				return
			}
		}
	}
}

func clientMessageType(payload []byte) (string, bool) {
	if !utf8.Valid(payload) {
		return "", false
	}
	var message struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(payload, &message); err != nil || message.Type == "" {
		return "", false
	}
	return message.Type, true
}

func decodeMessage(payload []byte, target any) bool {
	if !utf8.Valid(payload) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return false
	}
	return decoder.Decode(new(any)) == io.EOF
}

func validRequestID(requestID string) bool {
	length := utf8.RuneCountInString(requestID)
	return length > 0 && length <= maxRequestIDLength
}

func (s *subscriptionState) subscribe(request subscribeMessage) (subscribedMessage, string, string) {
	response, code, message := s.prepareSubscribe(request)
	if code == "" {
		s.commitSubscribe(response)
	}
	return response, code, message
}

func (s *subscriptionState) prepareSubscribe(request subscribeMessage) (subscribedMessage, string, string) {
	if request.Type != "subscribe" || !validRequestID(request.RequestID) || len(request.AssetIDs) == 0 ||
		len(request.AssetIDs) > maxAssetsPerConnection || request.QuoteCurrency != "USD" {
		return subscribedMessage{}, "INVALID_MESSAGE", "invalid subscription request"
	}
	seen := make(map[string]struct{}, len(request.AssetIDs))
	newAssetCount := 0
	for _, assetID := range request.AssetIDs {
		id, err := uuid.Parse(assetID)
		if err != nil || id == uuid.Nil || id.String() != assetID {
			return subscribedMessage{}, "INVALID_MESSAGE", "invalid subscription request"
		}
		if _, ok := seen[assetID]; ok {
			return subscribedMessage{}, "INVALID_MESSAGE", "invalid subscription request"
		}
		seen[assetID] = struct{}{}
		if s.assetCounts[assetID] == 0 {
			newAssetCount++
		}
	}
	if len(s.subscriptions) >= maxSubscriptionsPerConnection {
		return subscribedMessage{}, "RATE_LIMITED", "subscription limit exceeded"
	}
	if len(s.assetCounts)+newAssetCount > maxAssetsPerConnection {
		return subscribedMessage{}, "RATE_LIMITED", "subscription limit exceeded"
	}

	id, err := uuid.NewRandom()
	if err != nil {
		return subscribedMessage{}, "INTERNAL_ERROR", "subscription could not be created"
	}
	subscriptionID := id.String()
	if _, exists := s.subscriptions[subscriptionID]; exists {
		return subscribedMessage{}, "INTERNAL_ERROR", "subscription could not be created"
	}
	return subscribedMessage{
		Type:           "subscribed",
		RequestID:      request.RequestID,
		SubscriptionID: subscriptionID,
		AssetIDs:       append([]string(nil), request.AssetIDs...),
		QuoteCurrency:  request.QuoteCurrency,
	}, "", ""
}

func (s *subscriptionState) commitSubscribe(response subscribedMessage) {
	s.subscriptions[response.SubscriptionID] = append([]string(nil), response.AssetIDs...)
	for _, assetID := range response.AssetIDs {
		s.assetCounts[assetID]++
	}
}

func (s *subscriptionState) unsubscribe(request unsubscribeMessage) (unsubscribedMessage, string, string) {
	response, code, message := s.prepareUnsubscribe(request)
	if code == "" {
		s.commitUnsubscribe(response)
	}
	return response, code, message
}

func (s *subscriptionState) prepareUnsubscribe(request unsubscribeMessage) (unsubscribedMessage, string, string) {
	if request.Type != "unsubscribe" || !validRequestID(request.RequestID) || !validRequestID(request.SubscriptionID) {
		return unsubscribedMessage{}, "INVALID_MESSAGE", "invalid unsubscribe request"
	}
	if _, ok := s.subscriptions[request.SubscriptionID]; !ok {
		return unsubscribedMessage{}, "INVALID_MESSAGE", "subscription was not found"
	}
	return unsubscribedMessage{
		Type:           "unsubscribed",
		RequestID:      request.RequestID,
		SubscriptionID: request.SubscriptionID,
	}, "", ""
}

func (s *subscriptionState) commitUnsubscribe(response unsubscribedMessage) {
	assetIDs := s.subscriptions[response.SubscriptionID]
	delete(s.subscriptions, response.SubscriptionID)
	for _, assetID := range assetIDs {
		if s.assetCounts[assetID] <= 1 {
			delete(s.assetCounts, assetID)
		} else {
			s.assetCounts[assetID]--
		}
	}
}

func (s *subscriptionState) newAssets(assetIDs []string) []string {
	newAssets := make([]string, 0, len(assetIDs))
	for _, assetID := range assetIDs {
		if s.assetCounts[assetID] == 0 {
			newAssets = append(newAssets, assetID)
		}
	}
	return newAssets
}

func (s *subscriptionState) assetsToRelease(subscriptionID string) []string {
	assetIDs := s.subscriptions[subscriptionID]
	assetsToRelease := make([]string, 0, len(assetIDs))
	for _, assetID := range assetIDs {
		if s.assetCounts[assetID] <= 1 {
			assetsToRelease = append(assetsToRelease, assetID)
		}
	}
	return assetsToRelease
}

func writeMessage(ctx context.Context, connection *websocket.Conn, message any) error {
	payload, err := json.Marshal(message)
	if err != nil {
		_ = connection.Close(websocket.StatusInternalError, "failed to encode response")
		return err
	}
	return writePayload(ctx, connection, payload)
}

func writePayload(ctx context.Context, connection *websocket.Conn, payload []byte) error {
	writeContext, cancelWrite := context.WithTimeout(ctx, websocketWriteTimeout)
	defer cancelWrite()
	return connection.Write(writeContext, websocket.MessageText, payload)
}

func bearerToken(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	parts := strings.Fields(values[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || len(parts[1]) > 4096 {
		return "", false
	}
	return parts[1], true
}

func browserTicketFromSubprotocol(values []string) (string, bool) {
	if len(values) == 0 || len(values) > 2 {
		return "", false
	}
	var ticket string
	protocolSeen := false
	ticketSeen := false
	totalLength := 0
	for _, headerValue := range values {
		totalLength += len(headerValue)
		if totalLength > 1024 {
			return "", false
		}
		for _, raw := range strings.Split(headerValue, ",") {
			value := strings.TrimSpace(raw)
			switch {
			case value == "chirypto.v1" && !protocolSeen:
				protocolSeen = true
			case strings.HasPrefix(value, "chirypto-ticket.") && !ticketSeen:
				ticket = strings.TrimPrefix(value, "chirypto-ticket.")
				ticketSeen = true
			default:
				return "", false
			}
		}
	}
	if !protocolSeen || !ticketSeen || len(ticket) != 43 {
		return "", false
	}
	return ticket, true
}

func hasBrowserTicketSubprotocol(values []string) bool {
	for _, value := range values {
		for _, raw := range strings.Split(value, ",") {
			if strings.HasPrefix(strings.TrimSpace(raw), "chirypto-ticket.") {
				return true
			}
		}
	}
	return false
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="realtime"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}
