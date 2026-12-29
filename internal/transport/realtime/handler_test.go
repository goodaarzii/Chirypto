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

	realtimeapp "github.com/goodaarzii/Chirypto/internal/app/realtime"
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

func TestHandshakeEnforcesSharedActiveConnectionLimit(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestTokenForUser(t, privateKey, uuid.New(), issuedAt, issuedAt.Add(5*time.Minute))
	limiter := newTestUserAssetLimiter()
	limiter.connectionLimit = 2
	limiter.connectionReleaseAttempted = make(chan struct{})
	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{}, nil, limiter,
	))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dial := func() (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
		})
	}
	first, _, err := dial()
	if err != nil {
		t.Fatalf("dial first realtime websocket: %v", err)
	}
	defer first.CloseNow()
	second, _, err := dial()
	if err != nil {
		t.Fatalf("dial second realtime websocket: %v", err)
	}
	defer second.CloseNow()
	third, response, err := dial()
	if err == nil {
		_ = third.CloseNow()
		t.Fatal("third realtime websocket exceeded the per-user active connection limit")
	}
	if response == nil || response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third handshake response = %v, error %v; want HTTP %d", response, err, http.StatusTooManyRequests)
	}
	first.CloseNow()
	select {
	case <-limiter.connectionReleaseAttempted:
	case <-ctx.Done():
		t.Fatal("connection admission was not released after disconnect")
	}
	reconnected, _, err := dial()
	if err != nil {
		t.Fatalf("dial after an active connection closed: %v", err)
	}
	defer reconnected.CloseNow()
}

func TestServerShutdownClosesWebSocketWithGoingAway(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	serviceContext, cancelService := context.WithCancel(context.Background())
	defer cancelService()
	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		serviceContext, verifier, apprealtime.NewHub(), testAssetLookup{}, nil, newTestUserAssetLimiter(),
	))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("dial realtime websocket: %v", err)
	}
	defer connection.CloseNow()

	cancelService()
	_, _, err = connection.Read(ctx)
	var closeErr websocket.CloseError
	if !errors.As(err, &closeErr) || closeErr.Code != websocket.StatusGoingAway {
		t.Fatalf("shutdown close = %v, want WebSocket status %d", err, websocket.StatusGoingAway)
	}
}

func TestHandshakeFailsClosedWhenConnectionLimitUnavailable(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	limiter := newTestUserAssetLimiter()
	limiter.connectionErr = errors.New("private Redis error")
	handler := NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{}, nil, limiter,
	)
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if strings.Contains(response.Body.String(), "private Redis error") {
		t.Fatalf("response exposed Redis error: %s", response.Body.String())
	}
}

func TestHandshakeReleasesConnectionAdmissionWhenUpgradeFails(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	limiter := newTestUserAssetLimiter()
	handler := NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{}, nil, limiter,
	)
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code == http.StatusSwitchingProtocols {
		t.Fatal("handshake without WebSocket upgrade unexpectedly succeeded")
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	for _, connections := range limiter.connections {
		if len(connections) != 0 {
			t.Fatalf("failed WebSocket upgrade retained %d connection reservations", len(connections))
		}
	}
}

func TestBrowserTicketHandshakeRejectsInvalidOriginsAndCredentials(t *testing.T) {
	origin := "https://app.example.test"
	ticket := strings.Repeat("a", 43)
	redeemer := &fakeBrowserTicketRedeemer{
		ticket: ticket,
		origin: origin,
		value: realtimeapp.BrowserTicket{
			UserID: uuid.New(), SessionID: uuid.New(), Origin: origin,
			TicketExpiresAt: time.Now().UTC().Add(30 * time.Second), AccessExpires: time.Now().UTC().Add(5 * time.Minute),
		},
		found: true,
	}
	verifier, _ := newTestVerifier(t)
	tests := []struct {
		name       string
		origin     string
		protocols  []string
		redeemer   BrowserTicketRedeemer
		wantStatus int
	}{
		{name: "unlisted origin", origin: "https://attacker.example.test", protocols: []string{"chirypto.v1", "chirypto-ticket." + ticket}, redeemer: redeemer, wantStatus: http.StatusForbidden},
		{name: "missing ticket protocol", origin: origin, protocols: []string{"chirypto.v1"}, redeemer: redeemer, wantStatus: http.StatusUnauthorized},
		{name: "wrong ticket protocol", origin: origin, protocols: []string{"chirypto.v1", "chirypto-ticket." + ticket}, redeemer: &fakeBrowserTicketRedeemer{origin: origin}, wantStatus: http.StatusUnauthorized},
		{name: "Redis unavailable", origin: origin, protocols: []string{"chirypto.v1", "chirypto-ticket." + ticket}, redeemer: &fakeBrowserTicketRedeemer{err: errors.New("private Redis error")}, wantStatus: http.StatusServiceUnavailable},
		{name: "bearer and ticket mixed", origin: origin, protocols: []string{"chirypto.v1", "chirypto-ticket." + ticket}, redeemer: redeemer, wantStatus: http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/ws", nil)
			request.Header.Set("Origin", tt.origin)
			for _, protocol := range tt.protocols {
				request.Header.Add("Sec-WebSocket-Protocol", protocol)
			}
			if tt.name == "bearer and ticket mixed" {
				request.Header.Set("Authorization", "Bearer ignored")
			}
			caseHandler := NewHandlerWithBrowserTickets(context.Background(), verifier, apprealtime.NewHub(), nil, nil,
				newTestUserAssetLimiter(), tt.redeemer, []string{origin})
			response := httptest.NewRecorder()
			caseHandler.ServeHTTP(response, request)
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
			if response.Header().Get("Upgrade") != "" {
				t.Fatal("rejected browser handshake attempted an upgrade")
			}
		})
	}
}

func TestBrowserTicketHandshakeNegotiatesOnlyTheWebSocketProtocol(t *testing.T) {
	origin := "https://app.example.test"
	ticket := strings.Repeat("b", 43)
	userID, sessionID := uuid.New(), uuid.New()
	redeemer := &fakeBrowserTicketRedeemer{
		ticket: ticket,
		origin: origin,
		value: realtimeapp.BrowserTicket{
			UserID: userID, SessionID: sessionID, Origin: origin,
			TicketExpiresAt: time.Now().UTC().Add(30 * time.Second), AccessExpires: time.Now().UTC().Add(5 * time.Minute),
		},
		found: true,
	}
	handler := NewHandlerWithBrowserTickets(context.Background(), nil, apprealtime.NewHub(), nil, nil,
		newTestUserAssetLimiter(), redeemer, []string{origin})
	server := httptest.NewServer(handler)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	header := http.Header{"Origin": []string{origin}}
	connection, _, err := websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
		HTTPHeader:   header,
		Subprotocols: []string{"chirypto.v1", "chirypto-ticket." + ticket},
	})
	if err != nil {
		t.Fatalf("dial browser ticket WebSocket: %v", err)
	}
	if connection.Subprotocol() != "chirypto.v1" {
		t.Fatalf("negotiated subprotocol = %q, want chirypto.v1", connection.Subprotocol())
	}
	calls, seenTicket, seenOrigin := redeemer.details()
	if calls != 1 || seenTicket != ticket || seenOrigin != origin {
		t.Fatalf("redeemer calls=%d ticket=%q origin=%q", calls, seenTicket, seenOrigin)
	}
	if err := connection.Close(websocket.StatusNormalClosure, "test complete"); err != nil {
		t.Fatalf("close browser ticket socket: %v", err)
	}
}

func TestBrowserTicketServiceAuthenticatesWebSocketHandshakeOnlyOnce(t *testing.T) {
	origin := "https://app.example.test"
	userID, sessionID := uuid.New(), uuid.New()
	store := &testBrowserTicketStore{tickets: make(map[string]realtimeapp.BrowserTicket)}
	ticketService, err := realtimeapp.NewBrowserTicketService(store, time.Now)
	if err != nil {
		t.Fatalf("create browser ticket service: %v", err)
	}
	ticket, _, err := ticketService.Issue(context.Background(), realtimeapp.BrowserTicketPrincipal{
		UserID: userID, SessionID: sessionID, AccessExpires: time.Now().UTC().Add(5 * time.Minute),
	}, origin)
	if err != nil {
		t.Fatalf("issue browser ticket: %v", err)
	}

	handler := NewHandlerWithBrowserTickets(context.Background(), nil, apprealtime.NewHub(), nil, nil,
		newTestUserAssetLimiter(), ticketService, []string{origin})
	server := httptest.NewServer(handler)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	dial := func() (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
			HTTPHeader:   http.Header{"Origin": []string{origin}},
			Subprotocols: []string{"chirypto.v1", "chirypto-ticket." + ticket},
		})
	}

	connection, _, err := dial()
	if err != nil {
		t.Fatalf("dial with issued browser ticket: %v", err)
	}
	if connection.Subprotocol() != "chirypto.v1" {
		t.Fatalf("negotiated subprotocol = %q, want chirypto.v1", connection.Subprotocol())
	}
	if err := connection.Close(websocket.StatusNormalClosure, "test complete"); err != nil {
		t.Fatalf("close browser ticket socket: %v", err)
	}

	replayedConnection, response, err := dial()
	if err == nil {
		if replayedConnection != nil {
			_ = replayedConnection.Close(websocket.StatusNormalClosure, "unexpected replay")
		}
		t.Fatal("replayed browser ticket established a WebSocket connection")
	}
	if response == nil || response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed handshake response = %v, error = %v; want HTTP %d", response, err, http.StatusUnauthorized)
	}
}

func TestBrowserTicketOriginMismatchDoesNotConsumeTicket(t *testing.T) {
	origin := "https://app.example.test"
	otherOrigin := "https://other.example.test"
	store := &testBrowserTicketStore{tickets: make(map[string]realtimeapp.BrowserTicket)}
	ticketService, err := realtimeapp.NewBrowserTicketService(store, time.Now)
	if err != nil {
		t.Fatalf("create browser ticket service: %v", err)
	}
	ticket, _, err := ticketService.Issue(context.Background(), realtimeapp.BrowserTicketPrincipal{
		UserID: uuid.New(), SessionID: uuid.New(), AccessExpires: time.Now().UTC().Add(5 * time.Minute),
	}, origin)
	if err != nil {
		t.Fatalf("issue browser ticket: %v", err)
	}

	handler := NewHandlerWithBrowserTickets(context.Background(), nil, apprealtime.NewHub(), nil, nil,
		newTestUserAssetLimiter(), ticketService, []string{origin, otherOrigin})
	server := httptest.NewServer(handler)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	dial := func(requestOrigin string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(context.Background(), wsURL, &websocket.DialOptions{
			HTTPHeader:   http.Header{"Origin": []string{requestOrigin}},
			Subprotocols: []string{"chirypto.v1", "chirypto-ticket." + ticket},
		})
	}

	connection, response, err := dial(otherOrigin)
	if err == nil {
		if connection != nil {
			_ = connection.Close(websocket.StatusNormalClosure, "unexpected origin")
		}
		t.Fatal("browser ticket authenticated from a different allowed Origin")
	}
	if response == nil || response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("mismatched-Origin handshake response = %v, error = %v; want HTTP %d", response, err, http.StatusUnauthorized)
	}

	connection, _, err = dial(origin)
	if err != nil {
		t.Fatalf("ticket was consumed by mismatched-Origin handshake: %v", err)
	}
	if err := connection.Close(websocket.StatusNormalClosure, "test complete"); err != nil {
		t.Fatalf("close browser ticket socket: %v", err)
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

func TestHandshakeRateLimitRejectsExcessAttempts(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	limiter := newTestUserAssetLimiter()
	limiter.handshakeDenied = true
	handler := NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{}, nil, limiter,
	)
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("handshake status = %d, want %d", response.Code, http.StatusTooManyRequests)
	}
	if response.Header().Get("Retry-After") != "60" {
		t.Fatalf("Retry-After = %q, want 60", response.Header().Get("Retry-After"))
	}
}

func TestHandshakeIPBudgetRejectsUnauthenticatedAttemptsBeforeAuth(t *testing.T) {
	limiter := newTestUserAssetLimiter()
	limiter.ipHandshakeDenied = true
	handler := NewHandlerWithBrowserTicketsAndTrustedProxies(
		context.Background(), nil, apprealtime.NewHub(), nil, nil, limiter, nil, nil, nil,
	)
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	request.RemoteAddr = "198.51.100.8:4000"
	request.Header.Set("X-Forwarded-For", "203.0.113.9")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") != "60" {
		t.Fatalf("unauthenticated handshake status=%d Retry-After=%q, want 429 and 60", response.Code, response.Header().Get("Retry-After"))
	}
	if limiter.ipHandshakeAddress != "198.51.100.8" || limiter.ipHandshakeAttempts != 1 {
		t.Fatalf("IP handshake limiter saw address=%q attempts=%d", limiter.ipHandshakeAddress, limiter.ipHandshakeAttempts)
	}
	if len(limiter.handshakeAttempts) != 0 {
		t.Fatalf("IP-limited request reached authenticated limiter: %v", limiter.handshakeAttempts)
	}
}

func TestHandshakeIPBudgetFailsClosedWhenRedisIsUnavailable(t *testing.T) {
	limiter := newTestUserAssetLimiter()
	limiter.ipHandshakeErr = errors.New("private Redis error")
	handler := NewHandlerWithBrowserTicketsAndTrustedProxies(
		context.Background(), nil, apprealtime.NewHub(), nil, nil, limiter, nil, nil, nil,
	)
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	request.RemoteAddr = "198.51.100.8:4000"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "private Redis error") {
		t.Fatalf("IP limiter failure status=%d body=%q", response.Code, response.Body.String())
	}
}

func TestHandshakeRateLimitFailsClosedWhenRedisIsUnavailable(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	limiter := newTestUserAssetLimiter()
	limiter.handshakeErr = errors.New("Redis unavailable")
	handler := NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{}, nil, limiter,
	)
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("handshake status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if strings.Contains(response.Body.String(), "Redis unavailable") {
		t.Fatal("handshake response exposed the Redis error")
	}
}

func TestHandshakeRateLimitFailsClosedWithoutLimiter(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	request := httptest.NewRequest(http.MethodGet, "/ws", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	NewHandler(context.Background(), verifier).ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("handshake status = %d, want %d", response.Code, http.StatusServiceUnavailable)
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

func TestInboundMessageRateLimitClosesConnection(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	server := httptest.NewServer(newHandlerWithMessageRatePolicy(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{},
		websocketHeartbeatInterval, websocketHeartbeatTimeout, nil, newTestUserAssetLimiter(), 0, 2,
	))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("dial realtime endpoint: %v", err)
	}
	t.Cleanup(func() { _ = connection.CloseNow() })
	payload := []byte(`{"type":"ping","request_id":"rate-limit"}`)
	for index := 0; index < 2; index++ {
		if err := connection.Write(ctx, websocket.MessageText, payload); err != nil {
			t.Fatalf("write ping %d within burst: %v", index+1, err)
		}
		if response := readRealtimeMessage(t, connection, ctx); response.Type != "pong" {
			t.Fatalf("ping response = %+v, want pong", response)
		}
	}
	if err := connection.Write(ctx, websocket.MessageText, payload); err != nil {
		t.Fatalf("write over-limit ping: %v", err)
	}

	readContext, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for {
		_, _, err := connection.Read(readContext)
		if err == nil {
			continue
		}
		if status := websocket.CloseStatus(err); status != websocket.StatusPolicyViolation {
			t.Fatalf("close status = %v, want policy violation (1008): %v", status, err)
		}
		return
	}
}

func TestInboundMessageLimiterEnforcesBurstAndRefill(t *testing.T) {
	limiter := newInboundMessageLimiter(inboundMessageRatePerSecond, inboundMessageBurst)
	now := time.Date(2026, time.December, 19, 0, 0, 0, 0, time.UTC)
	for index := 0; index < inboundMessageBurst; index++ {
		if !limiter.Allow(now) {
			t.Fatalf("message %d within burst was rejected", index+1)
		}
	}
	if limiter.Allow(now) {
		t.Fatal("message above burst was allowed without refill")
	}
	if !limiter.Allow(now.Add(150 * time.Millisecond)) {
		t.Fatal("message was rejected after sufficient refill time")
	}
	if limiter.Allow(now.Add(150 * time.Millisecond)) {
		t.Fatal("second message was allowed without an additional refill")
	}
}

func TestUserMessageRateLimitIsSharedAcrossConnections(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	userID := uuid.New()
	token := signTestTokenForUser(t, privateKey, userID, issuedAt, issuedAt.Add(5*time.Minute))
	limiter := newTestUserAssetLimiter()
	limiter.messageLimit = 1
	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{}, nil, limiter,
	))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	dial := func() *websocket.Conn {
		connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
		})
		if err != nil {
			t.Fatalf("dial realtime websocket: %v", err)
		}
		t.Cleanup(func() { _ = connection.CloseNow() })
		return connection
	}

	firstConnection := dial()
	secondConnection := dial()
	payload := []byte(`{"type":"ping","request_id":"shared-budget"}`)
	if err := firstConnection.Write(ctx, websocket.MessageText, payload); err != nil {
		t.Fatalf("write first connection ping: %v", err)
	}
	if response := readRealtimeMessage(t, firstConnection, ctx); response.Type != "pong" {
		t.Fatalf("first connection response = %+v, want pong", response)
	}
	if err := secondConnection.Write(ctx, websocket.MessageText, payload); err != nil {
		t.Fatalf("write second connection ping: %v", err)
	}
	if _, _, err := secondConnection.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("second connection close status = %v, want policy violation (error %v)", websocket.CloseStatus(err), err)
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if limiter.messageAttempts[userID] != 2 {
		t.Fatalf("shared user message attempts = %d, want 2", limiter.messageAttempts[userID])
	}
}

func TestUserMessageRateLimitFailureClosesConnectionTemporarily(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	limiter := newTestUserAssetLimiter()
	limiter.messageErr = errors.New("Redis unavailable")
	connection, ctx := dialTestRealtimeWithUserAssetLimiter(t, verifier, token, limiter)
	writeRealtimeMessage(t, connection, ctx, testClientMessage{Type: "ping", RequestID: "redis-failure"})
	if _, _, err := connection.Read(ctx); websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatalf("Redis failure close status = %v, want try again later (1013; error %v)", websocket.CloseStatus(err), err)
	}
}

func TestWebSocketLifecycleLogsCarryRequestAndTraceCorrelation(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	var logs synchronizedLogBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	traceID := trace.TraceID{1}
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     trace.SpanID{1},
		TraceFlags: trace.FlagsSampled,
	})
	requestHandler := httpmiddleware.Middleware(logger, NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{}, nil, newTestUserAssetLimiter(),
	))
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
	closeLogDeadline := time.Now().Add(time.Second)
	for !strings.Contains(logs.String(), `"msg":"realtime websocket connection closed"`) && time.Now().Before(closeLogDeadline) {
		time.Sleep(time.Millisecond)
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

type synchronizedLogBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedLogBuffer) Write(value []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(value)
}

func (b *synchronizedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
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
	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, hub, assetLookup, metrics, newTestUserAssetLimiter(),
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

func TestUserAssetSubscriptionBudgetSpansConnections(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	userID := uuid.New()
	token := signTestTokenForUser(t, privateKey, userID, issuedAt, issuedAt.Add(5*time.Minute))
	hub := apprealtime.NewHub()
	userAssetLimiter := newTestUserAssetLimiter()
	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, hub, testAssetLookup{}, nil, userAssetLimiter,
	))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dial := func() *websocket.Conn {
		connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
			HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
		})
		if err != nil {
			t.Fatalf("dial realtime endpoint: %v", err)
		}
		t.Cleanup(func() { _ = connection.CloseNow() })
		return connection
	}

	firstConnection := dial()
	firstAssetIDs := make([]string, 60)
	for index := range firstAssetIDs {
		firstAssetIDs[index] = uuid.NewString()
	}
	writeRealtimeMessage(t, firstConnection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "first-user-budget", AssetIDs: firstAssetIDs, QuoteCurrency: "USD",
	})
	firstSubscription := readRealtimeMessage(t, firstConnection, ctx)
	if firstSubscription.Type != "subscribed" {
		t.Fatalf("first connection subscribe response = %+v, want subscribed", firstSubscription)
	}
	writeRealtimeMessage(t, firstConnection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "overlapping-user-budget", AssetIDs: firstAssetIDs, QuoteCurrency: "USD",
	})
	overlappingSubscription := readRealtimeMessage(t, firstConnection, ctx)
	if overlappingSubscription.Type != "subscribed" {
		t.Fatalf("overlapping subscribe response = %+v, want subscribed", overlappingSubscription)
	}

	secondConnection := dial()
	secondAssetIDs := make([]string, 41)
	for index := range secondAssetIDs {
		secondAssetIDs[index] = uuid.NewString()
	}
	writeRealtimeMessage(t, secondConnection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "over-user-budget", AssetIDs: secondAssetIDs, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, secondConnection, ctx); response.Type != "error" || response.Code != "RATE_LIMITED" {
		t.Fatalf("over-budget subscribe response = %+v, want RATE_LIMITED", response)
	}

	writeRealtimeMessage(t, firstConnection, ctx, testClientMessage{
		Type: "unsubscribe", RequestID: "release-first-overlap", SubscriptionID: firstSubscription.SubscriptionID,
	})
	if response := readRealtimeMessage(t, firstConnection, ctx); response.Type != "unsubscribed" {
		t.Fatalf("first overlapping unsubscribe response = %+v, want unsubscribed", response)
	}
	writeRealtimeMessage(t, secondConnection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "still-over-user-budget", AssetIDs: secondAssetIDs, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, secondConnection, ctx); response.Type != "error" || response.Code != "RATE_LIMITED" {
		t.Fatalf("subscribe while overlapping asset remains = %+v, want RATE_LIMITED", response)
	}
	writeRealtimeMessage(t, firstConnection, ctx, testClientMessage{
		Type: "unsubscribe", RequestID: "release-user-budget", SubscriptionID: overlappingSubscription.SubscriptionID,
	})
	if response := readRealtimeMessage(t, firstConnection, ctx); response.Type != "unsubscribed" {
		t.Fatalf("last overlapping unsubscribe response = %+v, want unsubscribed", response)
	}

	writeRealtimeMessage(t, secondConnection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "within-user-budget", AssetIDs: secondAssetIDs, QuoteCurrency: "USD",
	})
	if response := readRealtimeMessage(t, secondConnection, ctx); response.Type != "subscribed" {
		t.Fatalf("subscribe after release response = %+v, want subscribed", response)
	}
}

func TestSubscriptionFailsClosedWhenUserAssetLimitIsUnavailable(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	limiter := newTestUserAssetLimiter()
	limiter.setReserveError(errors.New("redis unavailable"))
	connection, ctx := dialTestRealtimeWithUserAssetLimiter(t, verifier, token, limiter)
	assetID := uuid.NewString()
	request := testClientMessage{Type: "subscribe", RequestID: "limit-backend-down", AssetIDs: []string{assetID}, QuoteCurrency: "USD"}
	writeRealtimeMessage(t, connection, ctx, request)
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "error" || response.Code != "RATE_LIMIT_UNAVAILABLE" {
		t.Fatalf("subscribe with unavailable limiter = %+v, want RATE_LIMIT_UNAVAILABLE", response)
	}
	limiter.setReserveError(nil)
	request.RequestID = "limit-backend-restored"
	writeRealtimeMessage(t, connection, ctx, request)
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "subscribed" {
		t.Fatalf("subscribe after limiter recovery = %+v, want subscribed", response)
	}
}

func TestUnsubscribeCompletesWhenRedisReleaseFails(t *testing.T) {
	verifier, privateKey := newTestVerifier(t)
	issuedAt := time.Now().UTC().Truncate(time.Second)
	token := signTestToken(t, privateKey, issuedAt, issuedAt.Add(5*time.Minute))
	limiter := newTestUserAssetLimiter()
	limiter.releaseAttempted = make(chan struct{})
	connection, ctx := dialTestRealtimeWithUserAssetLimiter(t, verifier, token, limiter)
	assetID := uuid.NewString()
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type: "subscribe", RequestID: "subscribe-before-release-error", AssetIDs: []string{assetID}, QuoteCurrency: "USD",
	})
	subscription := readRealtimeMessage(t, connection, ctx)
	if subscription.Type != "subscribed" {
		t.Fatalf("subscribe response = %+v, want subscribed", subscription)
	}
	limiter.setReleaseError(errors.New("redis unavailable"))
	writeRealtimeMessage(t, connection, ctx, testClientMessage{
		Type: "unsubscribe", RequestID: "unsubscribe-during-redis-outage", SubscriptionID: subscription.SubscriptionID,
	})
	if response := readRealtimeMessage(t, connection, ctx); response.Type != "unsubscribed" {
		t.Fatalf("unsubscribe response = %+v, want unsubscribed", response)
	}
	select {
	case <-limiter.releaseAttempted:
	case <-ctx.Done():
		t.Fatalf("Redis release was not attempted: %v", ctx.Err())
	}
	limiter.setReleaseError(nil)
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

	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, hub, testAssetLookup{}, metrics, newTestUserAssetLimiter(),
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
	time.Sleep(2 * time.Second / time.Duration(inboundMessageRatePerSecond))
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
	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{}, nil, newTestUserAssetLimiter(),
	))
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
		server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
			gatewayContext, verifier, hub, testAssetLookup{}, nil, newTestUserAssetLimiter(),
		))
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
	server := httptest.NewServer(newHandlerWithDependencies(
		context.Background(), verifier, hub, lookup, heartbeatInterval, heartbeatTimeout, nil, newTestUserAssetLimiter(),
	))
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

func dialTestRealtimeWithUserAssetLimiter(t *testing.T, verifier *authjwt.Verifier, token string, limiter *testUserAssetLimiter) (*websocket.Conn, context.Context) {
	t.Helper()
	server := httptest.NewServer(NewHandlerWithHubAndAssetLookupAndMetricsAndUserAssetLimiter(
		context.Background(), verifier, apprealtime.NewHub(), testAssetLookup{}, nil, limiter,
	))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	connection, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatalf("dial realtime endpoint: %v", err)
	}
	t.Cleanup(func() { _ = connection.CloseNow() })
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

type fakeBrowserTicketRedeemer struct {
	mu         sync.Mutex
	ticket     string
	origin     string
	value      realtimeapp.BrowserTicket
	found      bool
	err        error
	calls      int
	seenTicket string
	seenOrigin string
}

type testBrowserTicketStore struct {
	mu      sync.Mutex
	tickets map[string]realtimeapp.BrowserTicket
}

func (s *testBrowserTicketStore) StoreBrowserTicket(_ context.Context, digest string, ticket realtimeapp.BrowserTicket, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tickets[digest] = ticket
	return nil
}

func (s *testBrowserTicketStore) ConsumeBrowserTicket(_ context.Context, digest, origin string) (realtimeapp.BrowserTicket, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ticket, found := s.tickets[digest]
	if !found || ticket.Origin != origin {
		return realtimeapp.BrowserTicket{}, false, nil
	}
	delete(s.tickets, digest)
	return ticket, true, nil
}

func (r *fakeBrowserTicketRedeemer) Redeem(_ context.Context, ticket, origin string) (realtimeapp.BrowserTicket, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.seenTicket = ticket
	r.seenOrigin = origin
	if r.err != nil {
		return realtimeapp.BrowserTicket{}, false, r.err
	}
	if ticket != r.ticket || origin != r.origin {
		return realtimeapp.BrowserTicket{}, false, nil
	}
	return r.value, r.found, nil
}

func (r *fakeBrowserTicketRedeemer) details() (int, string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls, r.seenTicket, r.seenOrigin
}

type testUserAssetLimiter struct {
	mu                         sync.Mutex
	assets                     map[uuid.UUID]map[uuid.UUID]map[string]struct{}
	connections                map[uuid.UUID]map[uuid.UUID]time.Time
	connectionLimit            int
	connectionErr              error
	connectionReleaseAttempted chan struct{}
	connectionReleaseOnce      sync.Once
	handshakeDenied            bool
	handshakeErr               error
	ipHandshakeDenied          bool
	ipHandshakeErr             error
	ipHandshakeAddress         string
	ipHandshakeAttempts        int
	handshakeAttempts          map[uuid.UUID]int
	messageAttempts            map[uuid.UUID]int
	messageLimit               int
	messageErr                 error
	reserveErr                 error
	releaseErr                 error
	releaseAttempted           chan struct{}
	releaseOnce                sync.Once
}

func newTestUserAssetLimiter() *testUserAssetLimiter {
	return &testUserAssetLimiter{
		assets:            make(map[uuid.UUID]map[uuid.UUID]map[string]struct{}),
		connections:       make(map[uuid.UUID]map[uuid.UUID]time.Time),
		handshakeAttempts: make(map[uuid.UUID]int),
		messageAttempts:   make(map[uuid.UUID]int),
	}
}

func (l *testUserAssetLimiter) AllowRealtimeHandshake(ctx context.Context, userID uuid.UUID, _ int64, _ time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.handshakeAttempts[userID]++
	if l.handshakeErr != nil {
		return false, l.handshakeErr
	}
	return !l.handshakeDenied, nil
}

func (l *testUserAssetLimiter) AllowRealtimeIPHandshake(ctx context.Context, address string, _ int64, _ time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ipHandshakeAddress = address
	l.ipHandshakeAttempts++
	if l.ipHandshakeErr != nil {
		return false, l.ipHandshakeErr
	}
	return !l.ipHandshakeDenied, nil
}

func (l *testUserAssetLimiter) AllowRealtimeMessage(ctx context.Context, userID uuid.UUID, _, _ int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.messageAttempts[userID]++
	if l.messageErr != nil {
		return false, l.messageErr
	}
	return l.messageLimit == 0 || l.messageAttempts[userID] <= l.messageLimit, nil
}

func (l *testUserAssetLimiter) ReserveRealtimeConnection(ctx context.Context, userID, connectionID uuid.UUID, limit int, leaseExpiresAt time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.connectionErr != nil {
		return false, l.connectionErr
	}
	if l.connectionLimit > 0 {
		limit = l.connectionLimit
	}
	connections := l.connections[userID]
	if connections == nil {
		connections = make(map[uuid.UUID]time.Time)
		l.connections[userID] = connections
	}
	now := time.Now()
	for activeID, expiresAt := range connections {
		if !expiresAt.After(now) {
			delete(connections, activeID)
		}
	}
	if _, exists := connections[connectionID]; !exists && len(connections) >= limit {
		return false, nil
	}
	connections[connectionID] = leaseExpiresAt
	return true, nil
}

func (l *testUserAssetLimiter) ReleaseRealtimeConnection(ctx context.Context, userID, connectionID uuid.UUID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.connectionReleaseAttempted != nil {
		l.connectionReleaseOnce.Do(func() { close(l.connectionReleaseAttempted) })
	}
	delete(l.connections[userID], connectionID)
	if len(l.connections[userID]) == 0 {
		delete(l.connections, userID)
	}
	return nil
}

func (l *testUserAssetLimiter) Reserve(ctx context.Context, userID, connectionID uuid.UUID, assetIDs []string, limit int, _ time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.reserveErr != nil {
		return false, l.reserveErr
	}
	userAssets := l.assets[userID]
	connectionAssets := userAssets[connectionID]
	activeCount := 0
	for _, assets := range userAssets {
		activeCount += len(assets)
	}
	newAssetCount := 0
	for _, assetID := range assetIDs {
		if _, exists := connectionAssets[assetID]; !exists {
			newAssetCount++
		}
	}
	if activeCount+newAssetCount > limit {
		return false, nil
	}
	if userAssets == nil {
		userAssets = make(map[uuid.UUID]map[string]struct{})
		l.assets[userID] = userAssets
	}
	if connectionAssets == nil {
		connectionAssets = make(map[string]struct{})
		userAssets[connectionID] = connectionAssets
	}
	for _, assetID := range assetIDs {
		connectionAssets[assetID] = struct{}{}
	}
	return true, nil
}

func (l *testUserAssetLimiter) Release(ctx context.Context, userID, connectionID uuid.UUID, assetIDs []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.releaseAttempted != nil {
		l.releaseOnce.Do(func() { close(l.releaseAttempted) })
	}
	if l.releaseErr != nil {
		return l.releaseErr
	}
	connectionAssets := l.assets[userID][connectionID]
	for _, assetID := range assetIDs {
		delete(connectionAssets, assetID)
	}
	if len(connectionAssets) == 0 {
		delete(l.assets[userID], connectionID)
	}
	if len(l.assets[userID]) == 0 {
		delete(l.assets, userID)
	}
	return nil
}

func (l *testUserAssetLimiter) ReleaseConnection(ctx context.Context, userID, connectionID uuid.UUID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.releaseErr != nil {
		return l.releaseErr
	}
	delete(l.assets[userID], connectionID)
	if len(l.assets[userID]) == 0 {
		delete(l.assets, userID)
	}
	return nil
}

func (l *testUserAssetLimiter) setReserveError(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reserveErr = err
}

func (l *testUserAssetLimiter) setReleaseError(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.releaseErr = err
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
	return signTestTokenForUser(t, privateKey, uuid.New(), issuedAt, expiresAt)
}

func signTestTokenForUser(t *testing.T, privateKey ed25519.PrivateKey, userID uuid.UUID, issuedAt, expiresAt time.Time) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, testClaims{
		SessionID: uuid.NewString(),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "chirypto-api",
			Subject:   userID.String(),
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
