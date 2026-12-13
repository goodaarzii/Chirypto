package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/app/identity"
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

func TestUnsupportedMethodUsesStableError(t *testing.T) {
	response := serveAuthRequest(t, &fakeAuthService{}, &fakeRateLimiter{allowed: true}, http.MethodGet, "/api/v1/auth/register", "", "", nil)
	if response.Code != http.StatusMethodNotAllowed || !strings.Contains(response.Body.String(), `"code":"METHOD_NOT_ALLOWED"`) {
		t.Fatalf("method response status=%d body=%s", response.Code, response.Body.String())
	}
}

type fakeAuthService struct {
	registerPair    identity.TokenPair
	registerErr     error
	registerCalls   int
	loginPair       identity.TokenPair
	loginErr        error
	loginCalls      int
	refreshPair     identity.TokenPair
	refreshErr      error
	refreshCalls    int
	refreshKey      uuid.UUID
	logoutErr       error
	logoutCalls     int
	logoutToken     string
	claims          identity.AccessClaims
	validateErr     error
	validatedToken  string
	profileResult   identity.Profile
	profileErr      error
	profileOwnerID  uuid.UUID
	profileTargetID uuid.UUID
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

type fakeRateLimiter struct {
	allowed bool
	err     error
	keys    []string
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

func testTokenPair() identity.TokenPair {
	return identity.TokenPair{
		UserID:       uuid.New(),
		Email:        "person@example.com",
		AccessToken:  "signed-access-token",
		RefreshToken: strings.Repeat("r", 43),
		ExpiresIn:    900,
	}
}
