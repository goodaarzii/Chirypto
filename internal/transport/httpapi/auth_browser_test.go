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
)

const browserTestOrigin = "https://app.example.test"

func TestBrowserLoginIPBudgetUsesForwardedAddressOnlyBehindTrustedProxy(t *testing.T) {
	trustedProxy := netip.MustParsePrefix("10.0.0.0/8")
	tests := []struct {
		name         string
		remoteAddr   string
		forwardedFor string
		wantIP       string
	}{
		{
			name:         "trusted proxy chain",
			remoteAddr:   "10.0.0.8:8080",
			forwardedFor: "198.51.100.99, 203.0.113.7, 10.1.0.4",
			wantIP:       "203.0.113.7",
		},
		{
			name:         "untrusted peer spoofing forwarded header",
			remoteAddr:   "198.51.100.10:4321",
			forwardedFor: "203.0.113.99",
			wantIP:       "198.51.100.10",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limiter := &fakeRateLimiter{allowed: true}
			mux := http.NewServeMux()
			NewAuthHandlerWithBrowserSessionsAndTrustedProxies(
				&fakeAuthService{loginPair: testTokenPair()}, limiter, nil, []string{browserTestOrigin},
				&browserCSRFStoreFake{}, []netip.Prefix{trustedProxy},
			).RegisterRoutes(mux)

			request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/browser/login", strings.NewReader(`{"email":"person@example.com","password":"a sufficiently long password"}`))
			request.RemoteAddr = tt.remoteAddr
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Origin", browserTestOrigin)
			request.Header.Set("X-Forwarded-For", tt.forwardedFor)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)

			if response.Code != http.StatusOK {
				t.Fatalf("login status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
			}
			if len(limiter.keys) == 0 || limiter.keys[0] != rateLimitKey("login-ip", tt.wantIP) {
				t.Fatalf("login IP rate-limit keys = %v, want first key for %q", limiter.keys, tt.wantIP)
			}
		})
	}
}

func TestBrowserLoginSetsSecureRefreshCookieWithoutReturningRefreshToken(t *testing.T) {
	pair := testTokenPair()
	service := &fakeAuthService{loginPair: pair}
	store := &browserCSRFStoreFake{}
	response := serveBrowserAuthRequest(t, service, store, http.MethodPost, "/api/v1/auth/browser/login", `{"email":"person@example.com","password":"a sufficiently long password"}`, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("login status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Fatalf("login headers = %v", response.Header())
	}
	var body browserSessionResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode browser session response: %v", err)
	}
	if body.AccessToken != pair.AccessToken || body.CSRFToken == "" || strings.Contains(response.Body.String(), pair.RefreshToken) {
		t.Fatalf("browser session response exposed or omitted credentials: %s", response.Body.String())
	}
	cookies := response.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("login cookies = %+v, want one refresh cookie", cookies)
	}
	cookie := cookies[0]
	if cookie.Name != browserRefreshCookieName || cookie.Value != pair.RefreshToken || cookie.Path != "/" || cookie.Domain != "" ||
		!cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.MaxAge <= 0 {
		t.Fatalf("refresh cookie has unsafe attributes: %+v", cookie)
	}
	if _, ok := store.tokens[browserRefreshDigest(pair.RefreshToken)]; !ok {
		t.Fatal("login did not store CSRF state bound to the refresh token")
	}
}

func TestBrowserAuthRejectsUntrustedOriginsAndMissingCSRF(t *testing.T) {
	service := &fakeAuthService{loginPair: testTokenPair(), refreshPair: testTokenPair()}
	store := &browserCSRFStoreFake{}
	mux := newBrowserSessionTestMux(service, &fakeRateLimiter{allowed: true}, store)

	login := httptest.NewRequest(http.MethodPost, "/api/v1/auth/browser/login", strings.NewReader(`{"email":"person@example.com","password":"a sufficiently long password"}`))
	login.Header.Set("Content-Type", "application/json")
	login.Header.Set("Origin", "https://attacker.example.test")
	loginResponse := httptest.NewRecorder()
	mux.ServeHTTP(loginResponse, login)
	if loginResponse.Code != http.StatusForbidden || service.loginCalls != 0 {
		t.Fatalf("untrusted-origin login status=%d calls=%d body=%s", loginResponse.Code, service.loginCalls, loginResponse.Body.String())
	}

	refresh := httptest.NewRequest(http.MethodPost, "/api/v1/auth/browser/refresh", nil)
	refresh.Header.Set("Origin", browserTestOrigin)
	refresh.Header.Set("Idempotency-Key", uuid.NewString())
	refresh.AddCookie(&http.Cookie{Name: browserRefreshCookieName, Value: strings.Repeat("r", 43)})
	refreshResponse := httptest.NewRecorder()
	mux.ServeHTTP(refreshResponse, refresh)
	if refreshResponse.Code != http.StatusForbidden || service.refreshCalls != 0 {
		t.Fatalf("missing-CSRF refresh status=%d calls=%d body=%s", refreshResponse.Code, service.refreshCalls, refreshResponse.Body.String())
	}
}

func TestBrowserRefreshRequiresStoredCSRFAndRotatesCookie(t *testing.T) {
	oldPair, newPair := testTokenPair(), testTokenPair()
	service := &fakeAuthService{refreshPair: newPair}
	store := &browserCSRFStoreFake{tokens: map[string]string{}}
	oldToken, err := newBrowserCSRFToken()
	if err != nil {
		t.Fatal(err)
	}
	oldDigest := browserRefreshDigest(oldPair.RefreshToken)
	store.tokens[oldDigest] = oldToken
	mux := newBrowserSessionTestMux(service, &fakeRateLimiter{allowed: true}, store)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/browser/refresh", nil)
	request.Header.Set("Origin", browserTestOrigin)
	request.Header.Set("Idempotency-Key", uuid.NewString())
	request.Header.Set(browserCSRFHeader, oldToken)
	request.AddCookie(&http.Cookie{Name: browserRefreshCookieName, Value: oldPair.RefreshToken})
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("refresh status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if service.refreshCalls != 1 || service.refreshKey == uuid.Nil {
		t.Fatalf("refresh calls=%d idempotency key=%s", service.refreshCalls, service.refreshKey)
	}
	cookies := response.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Value != newPair.RefreshToken || !cookies[0].HttpOnly || !cookies[0].Secure {
		t.Fatalf("rotated refresh cookie = %+v", cookies)
	}
	if _, ok := store.tokens[browserRefreshDigest(newPair.RefreshToken)]; !ok {
		t.Fatal("refresh did not bind a CSRF token to the successor refresh token")
	}
	if strings.Contains(response.Body.String(), newPair.RefreshToken) {
		t.Fatal("refresh response exposed the successor refresh token in JSON")
	}
}

func TestBrowserSessionPreflightRejectsUnapprovedHeaders(t *testing.T) {
	service := &fakeAuthService{}
	store := &browserCSRFStoreFake{}
	mux := newBrowserSessionTestMux(service, &fakeRateLimiter{allowed: true}, store)
	request := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/browser/refresh", nil)
	request.Header.Set("Origin", browserTestOrigin)
	request.Header.Set("Access-Control-Request-Method", http.MethodPost)
	request.Header.Set("Access-Control-Request-Headers", "X-CSRF-Token, X-Not-Allowed")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("preflight status = %d, want %d: %s", response.Code, http.StatusForbidden, response.Body.String())
	}
}

func TestBrowserCSRFBootstrapRequiresTrustedOriginAndRefreshCookie(t *testing.T) {
	service := &fakeAuthService{}
	store := &browserCSRFStoreFake{}
	mux := newBrowserSessionTestMux(service, &fakeRateLimiter{allowed: true}, store)
	refreshToken := strings.Repeat("r", 43)

	getRequest := httptest.NewRequest(http.MethodGet, "/api/v1/auth/browser/csrf", nil)
	getRequest.Header.Set("Origin", browserTestOrigin)
	getRequest.AddCookie(&http.Cookie{Name: browserRefreshCookieName, Value: refreshToken})
	getResponse := httptest.NewRecorder()
	mux.ServeHTTP(getResponse, getRequest)
	if getResponse.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET CSRF status = %d, want %d", getResponse.Code, http.StatusMethodNotAllowed)
	}
	if len(store.tokens) != 0 {
		t.Fatal("GET CSRF request changed server state")
	}

	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/browser/csrf", nil)
	request.Header.Set("Origin", browserTestOrigin)
	request.AddCookie(&http.Cookie{Name: browserRefreshCookieName, Value: refreshToken})
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("POST CSRF status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
	var body browserCSRFResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode CSRF response: %v", err)
	}
	if !validBrowserCSRFToken(body.CSRFToken) || store.tokens[browserRefreshDigest(refreshToken)] != body.CSRFToken {
		t.Fatal("CSRF token is invalid or was not bound to the refresh token")
	}
}

func TestBrowserLoginFailsClosedWhenRedisCannotStoreCSRF(t *testing.T) {
	service := &fakeAuthService{loginPair: testTokenPair()}
	store := &browserCSRFStoreFake{storeErr: errors.New("Redis unavailable")}
	response := serveBrowserAuthRequest(
		t,
		service,
		store,
		http.MethodPost,
		"/api/v1/auth/browser/login",
		`{"email":"person@example.com","password":"a sufficiently long password"}`,
		nil,
	)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("login status = %d, want %d: %s", response.Code, http.StatusServiceUnavailable, response.Body.String())
	}
	if cookies := response.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("login set cookies despite failed CSRF storage: %+v", cookies)
	}
}

func TestBrowserRefreshFailsClosedWhenRedisCannotValidateCSRF(t *testing.T) {
	service := &fakeAuthService{refreshPair: testTokenPair()}
	store := &browserCSRFStoreFake{validateErr: errors.New("Redis unavailable")}
	csrfToken, err := newBrowserCSRFToken()
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/browser/refresh", nil)
	request.Header.Set("Origin", browserTestOrigin)
	request.Header.Set("Idempotency-Key", uuid.NewString())
	request.Header.Set(browserCSRFHeader, csrfToken)
	request.AddCookie(&http.Cookie{Name: browserRefreshCookieName, Value: strings.Repeat("r", 43)})
	response := httptest.NewRecorder()
	newBrowserSessionTestMux(service, &fakeRateLimiter{allowed: true}, store).ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || service.refreshCalls != 0 {
		t.Fatalf("refresh status=%d calls=%d body=%s", response.Code, service.refreshCalls, response.Body.String())
	}
}

type browserCSRFStoreFake struct {
	tokens      map[string]string
	storeErr    error
	validateErr error
	deleteErr   error
}

func (s *browserCSRFStoreFake) StoreBrowserCSRFToken(_ context.Context, refreshDigest, token string, _ time.Duration) error {
	if s.storeErr != nil {
		return s.storeErr
	}
	if s.tokens == nil {
		s.tokens = make(map[string]string)
	}
	s.tokens[refreshDigest] = token
	return nil
}

func (s *browserCSRFStoreFake) ValidateBrowserCSRFToken(_ context.Context, refreshDigest, token string) (bool, error) {
	if s.validateErr != nil {
		return false, s.validateErr
	}
	return s.tokens[refreshDigest] == token, nil
}

func (s *browserCSRFStoreFake) DeleteBrowserCSRFToken(_ context.Context, refreshDigest string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	delete(s.tokens, refreshDigest)
	return nil
}

func serveBrowserAuthRequest(t *testing.T, service AuthService, store BrowserCSRFStore, method, path, body string, headers http.Header) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Origin", browserTestOrigin)
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	request.RemoteAddr = "192.0.2.10:12345"
	response := httptest.NewRecorder()
	newBrowserSessionTestMux(service, &fakeRateLimiter{allowed: true}, store).ServeHTTP(response, request)
	return response
}

func newBrowserSessionTestMux(service AuthService, limiter RateLimiter, store BrowserCSRFStore) http.Handler {
	mux := http.NewServeMux()
	NewAuthHandlerWithBrowserSessions(service, limiter, nil, []string{browserTestOrigin}, store).RegisterRoutes(mux)
	return mux
}
