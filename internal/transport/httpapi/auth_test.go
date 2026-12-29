package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/app/identity"
	apprealtime "github.com/goodaarzii/Chirypto/internal/app/realtime"
)

func TestRegisterReturnsNoStoreBearerTokenResponse(t *testing.T) {
	service := &fakeAuthService{registerPair: testTokenPair()}
	limiter := &fakeRateLimiter{allowed: true}
	response := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/register", `{"email":"person@example.com","password":"a sufficiently long password"}`, "application/json", nil)
	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusCreated, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("missing no-store JSON headers: %v", response.Header())
	}
	var body tokenResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if body.TokenType != "Bearer" || body.AccessToken == "" || body.RefreshToken == "" || body.ExpiresIn != 900 {
		t.Fatalf("unexpected token response: %+v", body)
	}
	if service.registerCalls != 1 {
		t.Fatalf("register calls = %d, want 1", service.registerCalls)
	}
}

func TestLoginIPBudgetUsesTrustedForwardedAddress(t *testing.T) {
	limiter := &fakeRateLimiter{allowed: true}
	mux := http.NewServeMux()
	NewAuthHandlerWithTrustedProxies(
		&fakeAuthService{loginPair: testTokenPair()}, limiter, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
	).RegisterRoutes(mux)

	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"person@example.com","password":"a sufficiently long password"}`))
	request.RemoteAddr = "10.0.0.8:8080"
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Forwarded-For", "203.0.113.7")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("login status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if len(limiter.keys) == 0 || limiter.keys[0] != rateLimitKey("login-ip", "203.0.113.7") {
		t.Fatalf("login IP rate-limit keys = %v, want first key for trusted client", limiter.keys)
	}
}

func TestRealtimeTicketRequiresActiveBearerAndReturnsNoStoreTicket(t *testing.T) {
	userID, sessionID := uuid.New(), uuid.New()
	claims := identity.AccessClaims{UserID: userID, SessionID: sessionID, ExpiresAt: time.Now().UTC().Add(10 * time.Minute)}
	service := &fakeAuthService{claims: claims}
	limiter := &fakeRateLimiter{allowed: true}
	ticketExpiry := time.Now().UTC().Add(20 * time.Second)
	issuer := &fakeBrowserTicketIssuer{ticket: "short-lived-secret", expiresAt: ticketExpiry}
	mux := newBrowserTicketTestMux(service, limiter, issuer, []string{"https://app.example.test"})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/me/realtime/ticket", nil)
	request.Header.Set("Authorization", "Bearer access-token")
	request.Header.Set("Origin", "https://app.example.test")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Access-Control-Allow-Origin") != "https://app.example.test" {
		t.Fatalf("ticket response headers = %v", response.Header())
	}
	var body browserTicketResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode ticket response: %v", err)
	}
	if body.Ticket != issuer.ticket || !body.ExpiresAt.Equal(ticketExpiry) {
		t.Fatalf("ticket response = %+v, want ticket %q expiring at %s", body, issuer.ticket, ticketExpiry)
	}
	wantClaims := apprealtime.BrowserTicketPrincipal{UserID: userID, SessionID: sessionID, AccessExpires: claims.ExpiresAt}
	if issuer.calls != 1 || issuer.claims != wantClaims || issuer.origin != "https://app.example.test" {
		t.Fatalf("issuer calls=%d claims=%+v origin=%q", issuer.calls, issuer.claims, issuer.origin)
	}
	if service.validatedToken != "access-token" || len(limiter.keys) != 1 {
		t.Fatalf("validated token=%q limiter keys=%v", service.validatedToken, limiter.keys)
	}
}

func TestRealtimeTicketOriginGateHandlesPreflightAndRejectsUntrustedRequests(t *testing.T) {
	issuer := &fakeBrowserTicketIssuer{ticket: "ticket", expiresAt: time.Now().UTC().Add(time.Second)}
	mux := newBrowserTicketTestMux(&fakeAuthService{}, &fakeRateLimiter{allowed: true}, issuer, []string{"https://app.example.test"})

	preflight := httptest.NewRequest(http.MethodOptions, "/api/v1/me/realtime/ticket", nil)
	preflight.Header.Set("Origin", "https://app.example.test")
	preflight.Header.Set("Access-Control-Request-Method", http.MethodPost)
	preflight.Header.Set("Access-Control-Request-Headers", "Authorization")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, preflight)
	if response.Code != http.StatusNoContent || response.Header().Get("Access-Control-Allow-Origin") != "https://app.example.test" {
		t.Fatalf("preflight status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
	if issuer.calls != 0 {
		t.Fatalf("preflight issued %d tickets", issuer.calls)
	}

	for _, tt := range []struct {
		name    string
		origin  string
		headers http.Header
	}{
		{name: "missing origin"},
		{name: "unlisted origin", origin: "https://attacker.example.test"},
		{name: "unapproved preflight header", origin: "https://app.example.test", headers: http.Header{
			"Access-Control-Request-Method":  []string{http.MethodPost},
			"Access-Control-Request-Headers": []string{"Authorization, X-Anything"},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			method := http.MethodPost
			if tt.headers != nil {
				method = http.MethodOptions
			}
			request := httptest.NewRequest(method, "/api/v1/me/realtime/ticket", nil)
			if tt.origin != "" {
				request.Header.Set("Origin", tt.origin)
			}
			for name, values := range tt.headers {
				for _, value := range values {
					request.Header.Add(name, value)
				}
			}
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusForbidden, response.Body.String())
			}
		})
	}
}

func TestRealtimeTicketFailsClosedWhenIssuerOrSessionIsUnavailable(t *testing.T) {
	origin := "https://app.example.test"
	for _, tt := range []struct {
		name         string
		service      *fakeAuthService
		issuer       *fakeBrowserTicketIssuer
		wantStatus   int
		wantIssuance int
	}{
		{
			name:       "inactive session",
			service:    &fakeAuthService{claims: identity.AccessClaims{UserID: uuid.New(), SessionID: uuid.New()}, validateErr: identity.ErrInvalidToken},
			issuer:     &fakeBrowserTicketIssuer{},
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:         "redis unavailable",
			service:      &fakeAuthService{claims: identity.AccessClaims{UserID: uuid.New(), SessionID: uuid.New(), ExpiresAt: time.Now().Add(time.Minute)}},
			issuer:       &fakeBrowserTicketIssuer{err: apprealtime.ErrBrowserTicketUnavailable},
			wantStatus:   http.StatusServiceUnavailable,
			wantIssuance: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mux := newBrowserTicketTestMux(tt.service, &fakeRateLimiter{allowed: true}, tt.issuer, []string{origin})
			request := httptest.NewRequest(http.MethodPost, "/api/v1/me/realtime/ticket", nil)
			request.Header.Set("Authorization", "Bearer access-token")
			request.Header.Set("Origin", origin)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
			if tt.name == "redis unavailable" && strings.Contains(response.Body.String(), "Redis") {
				t.Fatalf("service response exposed dependency details: %s", response.Body.String())
			}
			if tt.issuer.calls != tt.wantIssuance {
				t.Fatalf("issuer calls = %d, want %d", tt.issuer.calls, tt.wantIssuance)
			}
		})
	}
}

func TestRealtimeTicketRateLimitStopsIssuance(t *testing.T) {
	origin := "https://app.example.test"
	for _, tt := range []struct {
		name       string
		limiter    *fakeRateLimiter
		wantStatus int
	}{
		{name: "limit exceeded", limiter: &fakeRateLimiter{allowed: false}, wantStatus: http.StatusTooManyRequests},
		{name: "limiter unavailable", limiter: &fakeRateLimiter{err: identity.ErrUnavailable}, wantStatus: http.StatusServiceUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			service := &fakeAuthService{claims: identity.AccessClaims{UserID: uuid.New(), SessionID: uuid.New(), ExpiresAt: time.Now().Add(time.Minute)}}
			issuer := &fakeBrowserTicketIssuer{ticket: "unused", expiresAt: time.Now().Add(time.Second)}
			mux := newBrowserTicketTestMux(service, tt.limiter, issuer, []string{origin})
			request := httptest.NewRequest(http.MethodPost, "/api/v1/me/realtime/ticket", nil)
			request.Header.Set("Authorization", "Bearer access-token")
			request.Header.Set("Origin", origin)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
			if issuer.calls != 0 {
				t.Fatalf("ticket issuer calls = %d, want 0", issuer.calls)
			}
			if len(tt.limiter.keys) != 1 || !strings.Contains(tt.limiter.keys[0], "realtime-ticket-user") {
				t.Fatalf("ticket rate-limit keys = %v", tt.limiter.keys)
			}
		})
	}
}

func TestRequestValidationRejectsUnknownFieldsAndOversizedBodies(t *testing.T) {
	service := &fakeAuthService{}
	limiter := &fakeRateLimiter{allowed: true}
	unknownField := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/register", `{"email":"person@example.com","password":"a sufficiently long password","role":"admin"}`, "application/json", nil)
	if unknownField.Code != http.StatusBadRequest || service.registerCalls != 0 {
		t.Fatalf("unknown-field request status=%d calls=%d body=%s", unknownField.Code, service.registerCalls, unknownField.Body.String())
	}
	largeBody := `{"email":"` + strings.Repeat("x", maximumRequestBody) + `","password":"a sufficiently long password"}`
	large := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/register", largeBody, "application/json", nil)
	if large.Code != http.StatusRequestEntityTooLarge || strings.Contains(large.Body.String(), "xxxx") {
		t.Fatalf("oversized request status=%d body=%s", large.Code, large.Body.String())
	}
	wrongContentType := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/register", `{}`, "text/plain", nil)
	if wrongContentType.Code != http.StatusBadRequest {
		t.Fatalf("content-type status = %d, want %d", wrongContentType.Code, http.StatusBadRequest)
	}
}

func TestLoginUsesGenericUnauthorizedResponse(t *testing.T) {
	service := &fakeAuthService{loginErr: identity.ErrInvalidCredentials}
	limiter := &fakeRateLimiter{allowed: true}
	response := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/login", `{"email":"person@example.com","password":"wrong password value"}`, "application/json", nil)
	if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("login status=%d challenge=%q body=%s", response.Code, response.Header().Get("WWW-Authenticate"), response.Body.String())
	}
	for _, sensitive := range []string{"person@example.com", "wrong password value", "invalid email or password"} {
		if strings.Contains(response.Body.String(), sensitive) {
			t.Errorf("response exposed %q: %s", sensitive, response.Body.String())
		}
	}
	if !strings.Contains(response.Body.String(), `"code":"UNAUTHENTICATED"`) {
		t.Errorf("response does not use the stable error envelope: %s", response.Body.String())
	}
}

func TestRefreshRequiresUUIDv4IdempotencyKey(t *testing.T) {
	service := &fakeAuthService{refreshPair: testTokenPair()}
	limiter := &fakeRateLimiter{allowed: true}
	body := `{"refresh_token":"` + strings.Repeat("a", 43) + `"}`
	missing := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/refresh", body, "application/json", nil)
	if missing.Code != http.StatusBadRequest || service.refreshCalls != 0 {
		t.Fatalf("missing idempotency key status=%d calls=%d body=%s", missing.Code, service.refreshCalls, missing.Body.String())
	}
	key, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate idempotency key: %v", err)
	}
	valid := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/refresh", body, "application/json", http.Header{"Idempotency-Key": []string{key.String()}})
	if valid.Code != http.StatusOK || service.refreshCalls != 1 || service.refreshKey != key {
		t.Fatalf("refresh status=%d calls=%d key=%s body=%s", valid.Code, service.refreshCalls, service.refreshKey, valid.Body.String())
	}
	duplicate := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/refresh", body, "application/json", http.Header{
		"Idempotency-Key": []string{key.String(), key.String()},
	})
	if duplicate.Code != http.StatusBadRequest || service.refreshCalls != 1 {
		t.Fatalf("duplicate idempotency header status=%d calls=%d", duplicate.Code, service.refreshCalls)
	}
}

func TestRateLimiterFailsClosedAndDoesNotReceiveRawSubjects(t *testing.T) {
	service := &fakeAuthService{loginErr: identity.ErrInvalidCredentials}
	limiter := &fakeRateLimiter{allowed: true}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"Person@Example.com","password":"a sufficiently long password"}`))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "198.51.100.8:4567"
	response := httptest.NewRecorder()
	newTestMux(service, limiter).ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || len(limiter.keys) != 2 {
		t.Fatalf("status=%d rate-limit keys=%v", response.Code, limiter.keys)
	}
	for _, key := range limiter.keys {
		if strings.Contains(key, "Person@Example.com") || strings.Contains(key, "198.51.100.8") {
			t.Errorf("rate-limit key contains raw subject %q", key)
		}
	}
	limiter = &fakeRateLimiter{err: errors.New("redis password=secret")}
	response = serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/login", `{"email":"person@example.com","password":"a sufficiently long password"}`, "application/json", nil)
	if response.Code != http.StatusServiceUnavailable || service.loginCalls != 1 || strings.Contains(response.Body.String(), "secret") {
		t.Fatalf("rate-limit failure status=%d login calls=%d body=%s", response.Code, service.loginCalls, response.Body.String())
	}
	limiter = &fakeRateLimiter{allowed: false}
	response = serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/register", `{"email":"person@example.com","password":"a sufficiently long password"}`, "application/json", nil)
	if response.Code != http.StatusTooManyRequests || service.registerCalls != 0 {
		t.Fatalf("limited request status=%d register calls=%d", response.Code, service.registerCalls)
	}
}

func TestLogoutRequiresBearerAndRevokesSession(t *testing.T) {
	service := &fakeAuthService{}
	limiter := &fakeRateLimiter{allowed: true}
	missing := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/logout", "", "", nil)
	if missing.Code != http.StatusUnauthorized || service.logoutCalls != 0 || missing.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("missing bearer status=%d logout calls=%d", missing.Code, service.logoutCalls)
	}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	response := serveAuthRequest(t, service, limiter, http.MethodPost, "/api/v1/auth/logout", "", "", headers)
	if response.Code != http.StatusNoContent || response.Body.Len() != 0 || service.logoutToken != "access-secret" {
		t.Fatalf("logout status=%d body=%q token=%q", response.Code, response.Body.String(), service.logoutToken)
	}
}

func TestRequireAuthenticationAddsPrincipalToContext(t *testing.T) {
	userID, sessionID := uuid.New(), uuid.New()
	service := &fakeAuthService{claims: identity.AccessClaims{UserID: userID, SessionID: sessionID}}
	handler := NewAuthHandler(service, &fakeRateLimiter{allowed: true}).RequireAuthentication(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := PrincipalFromContext(r.Context())
		if !ok || principal.UserID != userID || principal.SessionID != sessionID {
			t.Errorf("unexpected principal: %+v, present=%t", principal, ok)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "/protected", nil)
	request.Header.Set("Authorization", "Bearer access-secret")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || service.validatedToken != "access-secret" {
		t.Fatalf("authentication status=%d validated token=%q", response.Code, service.validatedToken)
	}
}

func TestProfileRouteRequiresAuthentication(t *testing.T) {
	userID := uuid.New()
	response := serveAuthRequest(t, &fakeAuthService{}, &fakeRateLimiter{allowed: true}, http.MethodGet,
		"/api/v1/users/"+userID.String()+"/profile", "", "", nil)
	if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("unauthenticated profile status=%d challenge=%q body=%s", response.Code, response.Header().Get("WWW-Authenticate"), response.Body.String())
	}
	response = serveAuthRequest(t, &fakeAuthService{}, &fakeRateLimiter{allowed: true}, http.MethodGet,
		"/api/v1/me/profile", "", "", nil)
	if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("unauthenticated self profile status=%d challenge=%q body=%s", response.Code, response.Header().Get("WWW-Authenticate"), response.Body.String())
	}
}

func TestProfileRouteEnforcesOwnerAndReturnsCurrentProfile(t *testing.T) {
	ownerID, otherID, sessionID := uuid.New(), uuid.New(), uuid.New()
	createdAt := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	service := &fakeAuthService{
		claims:        identity.AccessClaims{UserID: ownerID, SessionID: sessionID},
		profileResult: identity.Profile{ID: ownerID, Email: "owner@example.com", CreatedAt: createdAt},
	}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	path := "/api/v1/users/" + ownerID.String() + "/profile"
	response := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet, path, "", "", headers)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("profile status=%d cache-control=%q body=%s", response.Code, response.Header().Get("Cache-Control"), response.Body.String())
	}
	var body profileResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode profile response: %v", err)
	}
	if body.UserID != ownerID.String() || body.Email != "owner@example.com" || !body.CreatedAt.Equal(createdAt) {
		t.Fatalf("unexpected profile response: %+v", body)
	}
	if service.profileOwnerID != ownerID || service.profileTargetID != ownerID {
		t.Fatalf("profile owner/target = %s/%s, want authenticated user %s", service.profileOwnerID, service.profileTargetID, ownerID)
	}
	selfProfile := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet,
		"/api/v1/me/profile", "", "", headers)
	if selfProfile.Code != http.StatusOK || selfProfile.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("self profile status=%d cache-control=%q body=%s", selfProfile.Code, selfProfile.Header().Get("Cache-Control"), selfProfile.Body.String())
	}
	if service.profileOwnerID != ownerID || service.profileTargetID != ownerID {
		t.Fatalf("self profile owner/target = %s/%s, want authenticated user %s", service.profileOwnerID, service.profileTargetID, ownerID)
	}

	crossUser := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet,
		"/api/v1/users/"+otherID.String()+"/profile", "", "", headers)
	if crossUser.Code != http.StatusNotFound || strings.Contains(crossUser.Body.String(), "owner@example.com") {
		t.Fatalf("cross-user profile status=%d body=%s", crossUser.Code, crossUser.Body.String())
	}
	if service.profileOwnerID != ownerID || service.profileTargetID != otherID {
		t.Fatalf("cross-user profile owner/target = %s/%s, want %s/%s", service.profileOwnerID, service.profileTargetID, ownerID, otherID)
	}
}

func TestProfileRouteHidesRepositoryFailures(t *testing.T) {
	userID := uuid.New()
	service := &fakeAuthService{
		claims:     identity.AccessClaims{UserID: userID, SessionID: uuid.New()},
		profileErr: identity.ErrUnavailable,
	}
	response := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet,
		"/api/v1/users/"+userID.String()+"/profile", "", "", http.Header{"Authorization": []string{"Bearer access-secret"}})
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"SERVICE_UNAVAILABLE"`) || strings.Contains(response.Body.String(), "database") {
		t.Fatalf("profile dependency failure status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestPreferencesRoutesRequireAuthentication(t *testing.T) {
	userID := uuid.New()
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		response := serveAuthRequest(t, &fakeAuthService{}, &fakeRateLimiter{allowed: true}, method,
			"/api/v1/users/"+userID.String()+"/preferences", `{"default_quote_currency":"EUR"}`, "application/json", nil)
		if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("unauthenticated preferences %s status=%d challenge=%q", method, response.Code, response.Header().Get("WWW-Authenticate"))
		}
		response = serveAuthRequest(t, &fakeAuthService{}, &fakeRateLimiter{allowed: true}, method,
			"/api/v1/me/preferences", `{"default_quote_currency":"EUR"}`, "application/json", nil)
		if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("unauthenticated self preferences %s status=%d challenge=%q", method, response.Code, response.Header().Get("WWW-Authenticate"))
		}
	}
}

func TestPreferencesRoutesReadAndUpdateOnlyOwnPreferences(t *testing.T) {
	ownerID, otherID := uuid.New(), uuid.New()
	updatedAt := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	service := &fakeAuthService{
		claims: identity.AccessClaims{UserID: ownerID, SessionID: uuid.New()},
		preferencesResult: identity.Preferences{
			UserID:                ownerID,
			DefaultQuoteCurrency:  identity.DefaultQuoteCurrency,
			Theme:                 identity.DefaultDisplayTheme,
			CompactMode:           identity.DefaultCompactMode,
			NotificationsEnabled:  identity.DefaultNotificationsEnabled,
			NotificationFrequency: identity.DefaultNotificationFrequency,
			UpdatedAt:             updatedAt,
		},
	}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	path := "/api/v1/users/" + ownerID.String() + "/preferences"
	read := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet, path, "", "", headers)
	if read.Code != http.StatusOK || read.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("preferences GET status=%d cache-control=%q body=%s", read.Code, read.Header().Get("Cache-Control"), read.Body.String())
	}
	var readBody preferencesResponse
	if err := json.Unmarshal(read.Body.Bytes(), &readBody); err != nil {
		t.Fatalf("decode preferences response: %v", err)
	}
	if readBody.UserID != ownerID.String() || readBody.DefaultQuoteCurrency != identity.DefaultQuoteCurrency ||
		readBody.Theme != identity.DefaultDisplayTheme || readBody.CompactMode || readBody.NotificationsEnabled ||
		readBody.NotificationFrequency != identity.DefaultNotificationFrequency || !readBody.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("unexpected preferences response: %+v", readBody)
	}
	if service.preferencesOwnerID != ownerID || service.preferencesTargetID != ownerID {
		t.Fatalf("preferences GET owner/target = %s/%s, want %s/%s", service.preferencesOwnerID, service.preferencesTargetID, ownerID, ownerID)
	}

	write := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodPut, path,
		`{"default_quote_currency":"EUR"}`, "application/json", headers)
	if write.Code != http.StatusOK || write.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("preferences PUT status=%d cache-control=%q body=%s", write.Code, write.Header().Get("Cache-Control"), write.Body.String())
	}
	var writeBody preferencesResponse
	if err := json.Unmarshal(write.Body.Bytes(), &writeBody); err != nil {
		t.Fatalf("decode updated preferences response: %v", err)
	}
	if writeBody.DefaultQuoteCurrency != "EUR" || writeBody.Theme != identity.DefaultDisplayTheme || writeBody.CompactMode ||
		writeBody.NotificationsEnabled || writeBody.NotificationFrequency != identity.DefaultNotificationFrequency ||
		service.updatedCurrency != "EUR" || service.updatePreferencesCalls != 1 {
		t.Fatalf("unexpected updated preferences=%+v currency=%q calls=%d", writeBody, service.updatedCurrency, service.updatePreferencesCalls)
	}

	crossUser := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodPut,
		"/api/v1/users/"+otherID.String()+"/preferences", `{"default_quote_currency":"EUR"}`, "application/json", headers)
	if crossUser.Code != http.StatusNotFound || service.preferencesOwnerID != ownerID || service.preferencesTargetID != otherID {
		t.Fatalf("cross-user preferences status=%d owner/target=%s/%s body=%s", crossUser.Code, service.preferencesOwnerID, service.preferencesTargetID, crossUser.Body.String())
	}
}

func TestSelfPreferencesRouteUsesPrincipalAndPersistsTypedSettings(t *testing.T) {
	userID := uuid.New()
	updatedAt := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	service := &fakeAuthService{
		claims: identity.AccessClaims{UserID: userID, SessionID: uuid.New()},
		preferencesResult: identity.Preferences{
			UserID: userID, DefaultQuoteCurrency: identity.DefaultQuoteCurrency,
			Theme: identity.DefaultDisplayTheme, NotificationFrequency: identity.DefaultNotificationFrequency,
			UpdatedAt: updatedAt,
		},
	}
	limiter := &fakeRateLimiter{allowed: true}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	read := serveAuthRequest(t, service, limiter, http.MethodGet, "/api/v1/me/preferences", "", "", headers)
	if read.Code != http.StatusOK || read.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("self preferences GET status=%d cache-control=%q body=%s", read.Code, read.Header().Get("Cache-Control"), read.Body.String())
	}
	var readBody preferencesResponse
	if err := json.Unmarshal(read.Body.Bytes(), &readBody); err != nil {
		t.Fatalf("decode self preferences: %v", err)
	}
	if readBody.UserID != userID.String() || readBody.DefaultQuoteCurrency != identity.DefaultQuoteCurrency ||
		readBody.Theme != identity.DefaultDisplayTheme || readBody.CompactMode || readBody.NotificationsEnabled ||
		readBody.NotificationFrequency != identity.DefaultNotificationFrequency {
		t.Fatalf("unexpected self preference defaults: %+v", readBody)
	}
	if service.preferencesOwnerID != userID || service.preferencesTargetID != userID {
		t.Fatalf("self preference read owner/target=%s/%s, want principal %s", service.preferencesOwnerID, service.preferencesTargetID, userID)
	}

	body := `{"default_quote_currency":" eur ","theme":"dark","compact_mode":true,"notifications_enabled":true,"notification_frequency":"daily"}`
	write := serveAuthRequest(t, service, limiter, http.MethodPut, "/api/v1/me/preferences", body, "application/json", headers)
	if write.Code != http.StatusOK || write.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("self preferences PUT status=%d cache-control=%q body=%s", write.Code, write.Header().Get("Cache-Control"), write.Body.String())
	}
	var writeBody preferencesResponse
	if err := json.Unmarshal(write.Body.Bytes(), &writeBody); err != nil {
		t.Fatalf("decode updated self preferences: %v", err)
	}
	if writeBody.DefaultQuoteCurrency != "EUR" || writeBody.Theme != identity.DisplayThemeDark || !writeBody.CompactMode ||
		!writeBody.NotificationsEnabled || writeBody.NotificationFrequency != identity.NotificationFrequencyDaily {
		t.Fatalf("unexpected updated self preferences: %+v", writeBody)
	}
	wantSettings := identity.PreferenceSettings{
		DefaultQuoteCurrency: " eur ", Theme: identity.DisplayThemeDark, CompactMode: true,
		NotificationsEnabled: true, NotificationFrequency: identity.NotificationFrequencyDaily,
	}
	if service.updatePreferenceSettingsCalls != 1 || service.updatedSettings != wantSettings ||
		service.preferencesOwnerID != userID || service.preferencesTargetID != userID {
		t.Fatalf("settings calls=%d settings=%+v owner/target=%s/%s", service.updatePreferenceSettingsCalls, service.updatedSettings, service.preferencesOwnerID, service.preferencesTargetID)
	}
	if len(limiter.keys) != 2 || strings.Contains(limiter.keys[0], userID.String()) {
		t.Fatalf("self preference rate-limit keys=%v", limiter.keys)
	}
}

func TestSelfPreferencesRejectsIncompleteInvalidAndClientOwnedUpdates(t *testing.T) {
	userID := uuid.New()
	service := &fakeAuthService{
		claims:                      identity.AccessClaims{UserID: userID, SessionID: uuid.New()},
		updatePreferenceSettingsErr: identity.ErrInvalidInput,
	}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	path := "/api/v1/me/preferences"
	for _, body := range []string{
		`{"default_quote_currency":"USD","theme":"system","compact_mode":false,"notification_frequency":"immediate"}`,
		`{"default_quote_currency":"USD","theme":"sepia","compact_mode":false,"notifications_enabled":false,"notification_frequency":"immediate"}`,
		`{"user_id":"` + uuid.NewString() + `","default_quote_currency":"USD","theme":"system","compact_mode":false,"notifications_enabled":false,"notification_frequency":"immediate"}`,
	} {
		response := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodPut, path, body, "application/json", headers)
		if response.Code != http.StatusBadRequest {
			t.Errorf("invalid self preference body status=%d body=%s", response.Code, response.Body.String())
		}
	}
	if service.updatePreferenceSettingsCalls != 1 {
		t.Fatalf("settings update calls=%d, want only complete typed request to reach service", service.updatePreferenceSettingsCalls)
	}
}

func TestPreferencesUpdateRejectsInvalidAndUnknownFields(t *testing.T) {
	userID := uuid.New()
	service := &fakeAuthService{
		claims:               identity.AccessClaims{UserID: userID, SessionID: uuid.New()},
		updatePreferencesErr: identity.ErrInvalidInput,
	}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	path := "/api/v1/users/" + userID.String() + "/preferences"
	for _, body := range []string{`{"default_quote_currency":"US"}`, `{"default_quote_currency":"USD","admin":true}`} {
		response := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodPut, path, body, "application/json", headers)
		if response.Code != http.StatusBadRequest {
			t.Errorf("invalid preferences request status=%d body=%s", response.Code, response.Body.String())
		}
	}
	if service.updatePreferencesCalls != 1 {
		t.Fatalf("preference update calls = %d, want only the format-valid request to reach service", service.updatePreferencesCalls)
	}
}

func TestSessionRoutesRequireAuthentication(t *testing.T) {
	userID, sessionID := uuid.New(), uuid.New()
	for _, test := range []struct {
		method string
		path   string
	}{{method: http.MethodGet, path: "/api/v1/users/" + userID.String() + "/sessions"},
		{method: http.MethodDelete, path: "/api/v1/users/" + userID.String() + "/sessions/" + sessionID.String()}} {
		response := serveAuthRequest(t, &fakeAuthService{}, &fakeRateLimiter{allowed: true}, test.method, test.path, "", "", nil)
		if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s %s status=%d challenge=%q", test.method, test.path, response.Code, response.Header().Get("WWW-Authenticate"))
		}
	}
	for _, test := range []struct {
		method string
		path   string
	}{{method: http.MethodGet, path: "/api/v1/me/sessions"},
		{method: http.MethodDelete, path: "/api/v1/me/sessions/" + sessionID.String()}} {
		response := serveAuthRequest(t, &fakeAuthService{}, &fakeRateLimiter{allowed: true}, test.method, test.path, "", "", nil)
		if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s %s status=%d challenge=%q", test.method, test.path, response.Code, response.Header().Get("WWW-Authenticate"))
		}
	}
}

func TestSelfSessionRoutesDeriveOwnerFromAuthenticatedPrincipal(t *testing.T) {
	ownerID, currentID, revokedID := uuid.New(), uuid.New(), uuid.New()
	service := &fakeAuthService{
		claims: identity.AccessClaims{UserID: ownerID, SessionID: currentID},
		sessionPage: identity.SessionPage{
			Sessions: []identity.Session{{ID: currentID, CreatedAt: time.Now().UTC(), LastUsedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(identity.SessionLifetime).UTC()}},
			Limit:    identity.DefaultSessionPageSize,
			Offset:   0,
		},
	}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	listed := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet, "/api/v1/me/sessions?limit=25&offset=0", "", "", headers)
	if listed.Code != http.StatusOK || listed.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("self session list status=%d cache-control=%q body=%s", listed.Code, listed.Header().Get("Cache-Control"), listed.Body.String())
	}
	if service.sessionOwnerID != ownerID || service.sessionTargetID != ownerID || service.sessionLimit != 25 || service.sessionOffset != 0 {
		t.Fatalf("self session list owner/target/page = %s/%s/%d/%d", service.sessionOwnerID, service.sessionTargetID, service.sessionLimit, service.sessionOffset)
	}

	revoked := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodDelete,
		"/api/v1/me/sessions/"+revokedID.String(), "", "", headers)
	if revoked.Code != http.StatusNoContent {
		t.Fatalf("self session revoke status=%d body=%s", revoked.Code, revoked.Body.String())
	}
	if service.revokeOwnerID != ownerID || service.revokeTargetID != ownerID || service.revokeSessionID != revokedID {
		t.Fatalf("self session revoke owner/target/session = %s/%s/%s", service.revokeOwnerID, service.revokeTargetID, service.revokeSessionID)
	}
}

func TestSessionListReturnsOwnerScopedPageAndCurrentMarker(t *testing.T) {
	ownerID, currentID, otherSessionID := uuid.New(), uuid.New(), uuid.New()
	createdAt := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	service := &fakeAuthService{
		claims: identity.AccessClaims{UserID: ownerID, SessionID: currentID},
		sessionPage: identity.SessionPage{
			Sessions: []identity.Session{
				{ID: currentID, CreatedAt: createdAt, LastUsedAt: createdAt.Add(time.Minute), ExpiresAt: createdAt.Add(identity.SessionLifetime)},
				{ID: otherSessionID, CreatedAt: createdAt.Add(-time.Hour), LastUsedAt: createdAt, ExpiresAt: createdAt.Add(identity.SessionLifetime)},
			},
			Limit:   2,
			Offset:  3,
			HasMore: true,
		},
	}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	path := "/api/v1/users/" + ownerID.String() + "/sessions?limit=2&offset=3"
	response := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet, path, "", "", headers)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("session list status=%d cache-control=%q body=%s", response.Code, response.Header().Get("Cache-Control"), response.Body.String())
	}
	var body sessionPageResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode session page: %v", err)
	}
	if len(body.Sessions) != 2 || !body.Sessions[0].Current || body.Sessions[1].Current || body.Limit != 2 || body.Offset != 3 || !body.HasMore {
		t.Fatalf("unexpected session page: %+v", body)
	}
	if service.sessionOwnerID != ownerID || service.sessionTargetID != ownerID || service.sessionLimit != 2 || service.sessionOffset != 3 {
		t.Fatalf("list owner/target/limit/offset = %s/%s/%d/%d", service.sessionOwnerID, service.sessionTargetID, service.sessionLimit, service.sessionOffset)
	}

	otherUserID := uuid.New()
	crossUser := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet,
		"/api/v1/users/"+otherUserID.String()+"/sessions", "", "", headers)
	if crossUser.Code != http.StatusNotFound || strings.Contains(crossUser.Body.String(), currentID.String()) {
		t.Fatalf("cross-user session list status=%d body=%s", crossUser.Code, crossUser.Body.String())
	}
}

func TestSessionListRejectsInvalidPaginationAndHidesDependencyDetails(t *testing.T) {
	userID := uuid.New()
	service := &fakeAuthService{claims: identity.AccessClaims{UserID: userID, SessionID: uuid.New()}}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	for _, query := range []string{"?limit=0", "?limit=101", "?offset=-1", "?offset=10001", "?limit=1&limit=2", "?limit=invalid"} {
		response := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet,
			"/api/v1/users/"+userID.String()+"/sessions"+query, "", "", headers)
		if response.Code != http.StatusBadRequest {
			t.Errorf("query %q status=%d body=%s, want 400", query, response.Code, response.Body.String())
		}
	}
	if service.listSessionCalls != 0 {
		t.Fatalf("invalid pagination reached service %d times", service.listSessionCalls)
	}

	service.listSessionsErr = identity.ErrUnavailable
	response := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodGet,
		"/api/v1/users/"+userID.String()+"/sessions", "", "", headers)
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "database") {
		t.Fatalf("dependency failure status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestSelectedSessionRevocationIsIdempotentAndOwnerScoped(t *testing.T) {
	ownerID, sessionID := uuid.New(), uuid.New()
	service := &fakeAuthService{claims: identity.AccessClaims{UserID: ownerID, SessionID: uuid.New()}}
	headers := http.Header{"Authorization": []string{"Bearer access-secret"}}
	path := "/api/v1/users/" + ownerID.String() + "/sessions/" + sessionID.String()
	response := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodDelete, path, "", "", headers)
	if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
		t.Fatalf("session revoke status=%d body=%q", response.Code, response.Body.String())
	}
	if service.revokeOwnerID != ownerID || service.revokeTargetID != ownerID || service.revokeSessionID != sessionID {
		t.Fatalf("revoke owner/target/session = %s/%s/%s", service.revokeOwnerID, service.revokeTargetID, service.revokeSessionID)
	}

	otherUserID := uuid.New()
	crossUser := serveAuthRequest(t, service, &fakeRateLimiter{allowed: true}, http.MethodDelete,
		"/api/v1/users/"+otherUserID.String()+"/sessions/"+sessionID.String(), "", "", headers)
	if crossUser.Code != http.StatusNotFound {
		t.Fatalf("cross-user revoke status=%d body=%s", crossUser.Code, crossUser.Body.String())
	}
}

func TestUnsupportedMethodUsesStableError(t *testing.T) {
	response := serveAuthRequest(t, &fakeAuthService{}, &fakeRateLimiter{allowed: true}, http.MethodGet, "/api/v1/auth/register", "", "", nil)
	if response.Code != http.StatusMethodNotAllowed || !strings.Contains(response.Body.String(), `"code":"METHOD_NOT_ALLOWED"`) {
		t.Fatalf("method response status=%d body=%s", response.Code, response.Body.String())
	}
}

type fakeAuthService struct {
	registerPair                  identity.TokenPair
	registerErr                   error
	registerCalls                 int
	loginPair                     identity.TokenPair
	loginErr                      error
	loginCalls                    int
	refreshPair                   identity.TokenPair
	refreshErr                    error
	refreshCalls                  int
	refreshKey                    uuid.UUID
	logoutErr                     error
	logoutCalls                   int
	logoutToken                   string
	claims                        identity.AccessClaims
	validateErr                   error
	validatedToken                string
	profileResult                 identity.Profile
	profileErr                    error
	profileOwnerID                uuid.UUID
	profileTargetID               uuid.UUID
	preferencesResult             identity.Preferences
	preferencesErr                error
	preferencesOwnerID            uuid.UUID
	preferencesTargetID           uuid.UUID
	getPreferencesCalls           int
	updatedCurrency               string
	updatePreferencesErr          error
	updatePreferencesCalls        int
	updatedSettings               identity.PreferenceSettings
	updatePreferenceSettingsErr   error
	updatePreferenceSettingsCalls int
	sessionPage                   identity.SessionPage
	listSessionsErr               error
	listSessionCalls              int
	sessionOwnerID                uuid.UUID
	sessionTargetID               uuid.UUID
	sessionLimit                  int
	sessionOffset                 int
	revokeSessionsErr             error
	revokeSessionCalls            int
	revokeOwnerID                 uuid.UUID
	revokeTargetID                uuid.UUID
	revokeSessionID               uuid.UUID
}

func (s *fakeAuthService) Register(_ context.Context, _, _ string) (identity.TokenPair, error) {
	s.registerCalls++
	return s.registerPair, s.registerErr
}

func (s *fakeAuthService) Login(_ context.Context, _, _ string) (identity.TokenPair, error) {
	s.loginCalls++
	return s.loginPair, s.loginErr
}

func (s *fakeAuthService) Refresh(_ context.Context, _ string, key uuid.UUID) (identity.TokenPair, error) {
	s.refreshCalls++
	s.refreshKey = key
	return s.refreshPair, s.refreshErr
}

func (s *fakeAuthService) Logout(_ context.Context, token string) error {
	s.logoutCalls++
	s.logoutToken = token
	return s.logoutErr
}

func (s *fakeAuthService) ValidateAccess(_ context.Context, token string) (identity.AccessClaims, error) {
	s.validatedToken = token
	return s.claims, s.validateErr
}

func (s *fakeAuthService) GetProfile(_ context.Context, ownerID, targetID uuid.UUID) (identity.Profile, error) {
	s.profileOwnerID = ownerID
	s.profileTargetID = targetID
	if s.profileErr != nil {
		return identity.Profile{}, s.profileErr
	}
	if ownerID != targetID || s.profileResult.ID != targetID {
		return identity.Profile{}, identity.ErrNotFound
	}
	return s.profileResult, nil
}

func (s *fakeAuthService) GetPreferences(_ context.Context, ownerID, targetID uuid.UUID) (identity.Preferences, error) {
	s.getPreferencesCalls++
	s.preferencesOwnerID = ownerID
	s.preferencesTargetID = targetID
	if s.preferencesErr != nil {
		return identity.Preferences{}, s.preferencesErr
	}
	if ownerID != targetID || s.preferencesResult.UserID != targetID {
		return identity.Preferences{}, identity.ErrNotFound
	}
	return s.preferencesResult, nil
}

func (s *fakeAuthService) UpdatePreferences(_ context.Context, ownerID, targetID uuid.UUID, currency string) (identity.Preferences, error) {
	s.updatePreferencesCalls++
	s.preferencesOwnerID = ownerID
	s.preferencesTargetID = targetID
	s.updatedCurrency = currency
	if s.updatePreferencesErr != nil {
		return identity.Preferences{}, s.updatePreferencesErr
	}
	if ownerID != targetID {
		return identity.Preferences{}, identity.ErrNotFound
	}
	s.preferencesResult.UserID = targetID
	s.preferencesResult.DefaultQuoteCurrency = strings.ToUpper(strings.TrimSpace(currency))
	return s.preferencesResult, nil
}

func (s *fakeAuthService) UpdatePreferenceSettings(_ context.Context, ownerID uuid.UUID, settings identity.PreferenceSettings) (identity.Preferences, error) {
	s.updatePreferenceSettingsCalls++
	s.preferencesOwnerID = ownerID
	s.preferencesTargetID = ownerID
	s.updatedSettings = settings
	if s.updatePreferenceSettingsErr != nil {
		return identity.Preferences{}, s.updatePreferenceSettingsErr
	}
	s.preferencesResult.UserID = ownerID
	s.preferencesResult.DefaultQuoteCurrency = strings.ToUpper(strings.TrimSpace(settings.DefaultQuoteCurrency))
	s.preferencesResult.Theme = settings.Theme
	s.preferencesResult.CompactMode = settings.CompactMode
	s.preferencesResult.NotificationsEnabled = settings.NotificationsEnabled
	s.preferencesResult.NotificationFrequency = settings.NotificationFrequency
	return s.preferencesResult, nil
}

func (s *fakeAuthService) ListSessions(_ context.Context, ownerID, targetID uuid.UUID, limit, offset int) (identity.SessionPage, error) {
	s.listSessionCalls++
	s.sessionOwnerID = ownerID
	s.sessionTargetID = targetID
	s.sessionLimit = limit
	s.sessionOffset = offset
	if s.listSessionsErr != nil {
		return identity.SessionPage{}, s.listSessionsErr
	}
	if ownerID != targetID {
		return identity.SessionPage{}, identity.ErrNotFound
	}
	return s.sessionPage, nil
}

func (s *fakeAuthService) RevokeUserSession(_ context.Context, ownerID, targetID, sessionID uuid.UUID) error {
	s.revokeSessionCalls++
	s.revokeOwnerID = ownerID
	s.revokeTargetID = targetID
	s.revokeSessionID = sessionID
	if s.revokeSessionsErr != nil {
		return s.revokeSessionsErr
	}
	if ownerID != targetID {
		return identity.ErrNotFound
	}
	return nil
}

type fakeRateLimiter struct {
	allowed bool
	err     error
	keys    []string
}

type fakeBrowserTicketIssuer struct {
	ticket    string
	expiresAt time.Time
	claims    apprealtime.BrowserTicketPrincipal
	origin    string
	calls     int
	err       error
}

func (i *fakeBrowserTicketIssuer) Issue(_ context.Context, claims apprealtime.BrowserTicketPrincipal, origin string) (string, time.Time, error) {
	i.calls++
	i.claims = claims
	i.origin = origin
	return i.ticket, i.expiresAt, i.err
}

func (l *fakeRateLimiter) Allow(_ context.Context, key string, _ int64, _ time.Duration) (bool, error) {
	l.keys = append(l.keys, key)
	return l.allowed, l.err
}

func serveAuthRequest(t *testing.T, service AuthService, limiter RateLimiter, method, path, body, contentType string, headers http.Header) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	request.RemoteAddr = "192.0.2.10:12345"
	response := httptest.NewRecorder()
	newTestMux(service, limiter).ServeHTTP(response, request)
	return response
}

func newTestMux(service AuthService, limiter RateLimiter) http.Handler {
	mux := http.NewServeMux()
	NewAuthHandler(service, limiter).RegisterRoutes(mux)
	return mux
}

func newBrowserTicketTestMux(service AuthService, limiter RateLimiter, issuer BrowserTicketIssuer, allowedOrigins []string) http.Handler {
	mux := http.NewServeMux()
	NewAuthHandlerWithBrowserTickets(service, limiter, issuer, allowedOrigins).RegisterRoutes(mux)
	return mux
}

func testTokenPair() identity.TokenPair {
	return identity.TokenPair{
		UserID:       uuid.New(),
		Email:        "person@example.com",
		AccessToken:  "signed-access-token",
		RefreshToken: strings.Repeat("r", 43),
		ExpiresIn:    900,
	}
}
