package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/app/identity"
)

func TestAlertRoutesRequireAuthenticationAndUsePrincipalOwnership(t *testing.T) {
	ownerID, alertID := uuid.New(), uuid.New()
	service := &alertServiceStub{ownerID: ownerID, alertID: alertID}
	limiter := &fakeRateLimiter{allowed: true}

	response := serveAlertRequest(t, service, limiter, identity.AccessClaims{UserID: ownerID}, http.MethodGet,
		"/api/v1/me/alerts", "", "", false)
	if response.Code != http.StatusUnauthorized || len(limiter.keys) != 0 {
		t.Fatalf("unauthenticated list status=%d limiter calls=%d body=%s", response.Code, len(limiter.keys), response.Body.String())
	}

	response = serveAlertRequest(t, service, limiter, identity.AccessClaims{UserID: ownerID}, http.MethodGet,
		"/api/v1/me/alerts?limit=1&offset=0", "", "", true)
	if response.Code != http.StatusOK || service.lastOwnerID != ownerID || len(service.listCalls) != 1 {
		t.Fatalf("list status=%d owner=%s calls=%d body=%s", response.Code, service.lastOwnerID, len(service.listCalls), response.Body.String())
	}
	if len(limiter.keys) != 1 || strings.Contains(limiter.keys[0], ownerID.String()) {
		t.Fatalf("alert rate-limit keys=%v; want one hashed owner key", limiter.keys)
	}

	foreignAlertID := uuid.New()
	response = serveAlertRequest(t, service, limiter, identity.AccessClaims{UserID: ownerID}, http.MethodPatch,
		"/api/v1/me/alerts/"+foreignAlertID.String(), `{"rule_type":"price_above","threshold":"5","cooldown_seconds":300}`, "application/json", true)
	if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), foreignAlertID.String()) {
		t.Fatalf("foreign alert status=%d body=%s", response.Code, response.Body.String())
	}
	if service.lastOwnerID != ownerID || service.lastAlertID != foreignAlertID {
		t.Fatalf("foreign alert owner/resource=%s/%s", service.lastOwnerID, service.lastAlertID)
	}
}

func TestAlertHandlerSupportsCRUD(t *testing.T) {
	ownerID, alertID, assetID := uuid.New(), uuid.New(), uuid.New()
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	rule := appalert.Rule{
		ID: alertID, OwnerID: ownerID, AssetID: assetID, Type: appalert.PriceAbove, Threshold: "123.4500",
		QuoteCurrency: "USD", CooldownSeconds: appalert.DefaultCooldownSeconds, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	service := &alertServiceStub{ownerID: ownerID, alertID: alertID, rules: []appalert.Rule{rule}, createdRule: rule, updatedRule: rule}
	limiter := &fakeRateLimiter{allowed: true}
	claims := identity.AccessClaims{UserID: ownerID}

	response := serveAlertRequest(t, service, limiter, claims, http.MethodPost, "/api/v1/me/alerts",
		`{"asset_id":"`+assetID.String()+`","rule_type":"price_above","threshold":"123.4500"}`, "application/json", true)
	if response.Code != http.StatusCreated || service.createOwnerID != ownerID || service.createInput.AssetID != assetID ||
		service.createInput.Threshold != "123.4500" || service.createInput.CooldownSeconds != 0 ||
		service.createIdempotencyKey.Version() != 4 {
		t.Fatalf("create status=%d owner=%s input=%+v body=%s", response.Code, service.createOwnerID, service.createInput, response.Body.String())
	}
	var created alertRuleResponse
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.ID != alertID.String() || created.Threshold != "123.4500" || created.QuoteCurrency != "USD" {
		t.Fatalf("created response=%+v", created)
	}

	response = serveAlertRequest(t, service, limiter, claims, http.MethodGet, "/api/v1/me/alerts/"+alertID.String(), "", "", true)
	if response.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", response.Code, response.Body.String())
	}

	response = serveAlertRequest(t, service, limiter, claims, http.MethodPatch, "/api/v1/me/alerts/"+alertID.String(),
		`{"rule_type":"percent_up","threshold":"2.5","cooldown_seconds":600}`, "application/json", true)
	if response.Code != http.StatusOK || service.updateOwnerID != ownerID || service.updateInput.Type != appalert.PercentUp ||
		service.updateInput.Threshold != "2.5" || service.updateInput.CooldownSeconds != 600 {
		t.Fatalf("update status=%d owner=%s input=%+v body=%s", response.Code, service.updateOwnerID, service.updateInput, response.Body.String())
	}

	response = serveAlertRequest(t, service, limiter, claims, http.MethodDelete, "/api/v1/me/alerts/"+alertID.String(), "", "", true)
	if response.Code != http.StatusNoContent || service.deleteOwnerID != ownerID || service.lastAlertID != alertID {
		t.Fatalf("delete status=%d owner=%s alert=%s body=%s", response.Code, service.deleteOwnerID, service.lastAlertID, response.Body.String())
	}
}

func TestAlertTriggerHistoryIsPaginatedAndOwnerScoped(t *testing.T) {
	ownerID, alertID, triggerID, notificationID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	entry := appalert.TriggerHistoryEntry{
		Trigger: appalert.Trigger{
			ID: triggerID, NotificationID: notificationID, AlertRuleID: alertID, OwnerID: ownerID,
			AssetID: uuid.New(), RuleType: appalert.PercentUp, RuleRevision: 2, QuoteCurrency: "USD",
			ProviderID: "coinlore", QuoteEventID: uuid.New(), ConditionWindowEventID: uuid.New(),
			Threshold: "5", Price: "105.5", PercentChange: "5.50000000", ReferenceClose: "100",
			TriggeredAt: now.Add(-time.Minute), DetectedAt: now,
		},
		Notification: appalert.NotificationUpdate{
			ID: notificationID, TriggerID: triggerID, AlertRuleID: alertID, OwnerID: ownerID,
			Status: appalert.NotificationNotConfigured, Revision: 1, LastErrorCode: appalert.NotificationProviderNotConfigured,
			UpdatedAt: now,
		},
	}
	service := &alertServiceStub{ownerID: ownerID, alertID: alertID, historyEntries: []appalert.TriggerHistoryEntry{entry}}
	response := serveAlertRequest(t, service, &fakeRateLimiter{allowed: true}, identity.AccessClaims{UserID: ownerID},
		http.MethodGet, "/api/v1/me/alerts/"+alertID.String()+"/triggers?limit=1&offset=0", "", "", true)
	if response.Code != http.StatusOK || service.historyOwnerID != ownerID || service.historyAlertID != alertID ||
		service.historyLimit != 1 || service.historyOffset != 0 {
		t.Fatalf("history status=%d owner=%s alert=%s limit=%d offset=%d body=%s", response.Code,
			service.historyOwnerID, service.historyAlertID, service.historyLimit, service.historyOffset, response.Body.String())
	}
	var page alertTriggerHistoryPageResponse
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode trigger history response: %v", err)
	}
	if len(page.Triggers) != 1 || page.Triggers[0].TriggerID != triggerID.String() ||
		page.Triggers[0].NotificationStatus != string(appalert.NotificationNotConfigured) ||
		page.Triggers[0].PercentChange != "5.50000000" || page.Triggers[0].LastErrorCode != appalert.NotificationProviderNotConfigured {
		t.Fatalf("trigger history page=%+v", page)
	}
	foreignAlertID := uuid.New()
	response = serveAlertRequest(t, service, &fakeRateLimiter{allowed: true}, identity.AccessClaims{UserID: ownerID},
		http.MethodGet, "/api/v1/me/alerts/"+foreignAlertID.String()+"/triggers", "", "", true)
	if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), foreignAlertID.String()) {
		t.Fatalf("foreign alert history status=%d body=%s", response.Code, response.Body.String())
	}
	response = serveAlertRequest(t, service, &fakeRateLimiter{allowed: true}, identity.AccessClaims{UserID: ownerID},
		http.MethodGet, "/api/v1/me/alerts/"+alertID.String()+"/triggers?limit=101", "", "", true)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid history pagination status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestAlertHandlerRejectsMalformedRequestsAndPagination(t *testing.T) {
	ownerID, alertID, assetID := uuid.New(), uuid.New(), uuid.New()
	service := &alertServiceStub{ownerID: ownerID, alertID: alertID}
	limiter := &fakeRateLimiter{allowed: true}
	claims := identity.AccessClaims{UserID: ownerID}

	for _, test := range []struct {
		method      string
		path        string
		body        string
		contentType string
		wantStatus  int
	}{
		{method: http.MethodGet, path: "/api/v1/me/alerts?limit=101", wantStatus: http.StatusBadRequest},
		{method: http.MethodGet, path: "/api/v1/me/alerts?limit=1&limit=2", wantStatus: http.StatusBadRequest},
		{method: http.MethodGet, path: "/api/v1/me/alerts?owner_id=" + ownerID.String(), wantStatus: http.StatusBadRequest},
		{method: http.MethodPost, path: "/api/v1/me/alerts", body: `{"asset_id":"` + assetID.String() + `","rule_type":"price_above","threshold":"1","owner_id":"` + ownerID.String() + `"}`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{method: http.MethodPost, path: "/api/v1/me/alerts", body: `{"asset_id":"not-a-uuid","rule_type":"price_above","threshold":"1"}`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{method: http.MethodPatch, path: "/api/v1/me/alerts/" + alertID.String(), body: `{"rule_type":"price_above","threshold":"1"}`, contentType: "application/json", wantStatus: http.StatusBadRequest},
		{method: http.MethodPost, path: "/api/v1/me/alerts", body: `{}`, contentType: "text/plain", wantStatus: http.StatusBadRequest},
	} {
		response := serveAlertRequest(t, service, limiter, claims, test.method, test.path, test.body, test.contentType, true)
		if response.Code != test.wantStatus {
			t.Errorf("%s %s status=%d body=%s; want %d", test.method, test.path, response.Code, response.Body.String(), test.wantStatus)
		}
	}
}

func TestAlertCreateRequiresUUIDv4IdempotencyKey(t *testing.T) {
	ownerID, assetID := uuid.New(), uuid.New()
	service := &alertServiceStub{ownerID: ownerID}
	body := `{"asset_id":"` + assetID.String() + `","rule_type":"price_above","threshold":"1"}`
	for _, key := range []string{"", "not-a-uuid", uuid.NewSHA1(uuid.NameSpaceDNS, []byte("not-v4")).String()} {
		response := serveAlertRequest(t, service, &fakeRateLimiter{allowed: true}, identity.AccessClaims{UserID: ownerID},
			http.MethodPost, "/api/v1/me/alerts", body, "application/json", true, key)
		if response.Code != http.StatusBadRequest {
			t.Errorf("idempotency key %q status=%d body=%s", key, response.Code, response.Body.String())
		}
	}
	if service.createOwnerID != uuid.Nil {
		t.Fatal("service called despite invalid idempotency key")
	}
}

func TestAlertHandlerRateLimitAndMethodValidation(t *testing.T) {
	ownerID := uuid.New()
	service := &alertServiceStub{ownerID: ownerID}
	response := serveAlertRequest(t, service, &fakeRateLimiter{allowed: false}, identity.AccessClaims{UserID: ownerID},
		http.MethodGet, "/api/v1/me/alerts", "", "", true)
	if response.Code != http.StatusTooManyRequests || len(service.listCalls) != 0 {
		t.Fatalf("rate-limit status=%d list calls=%d body=%s", response.Code, len(service.listCalls), response.Body.String())
	}
	response = serveAlertRequest(t, service, &fakeRateLimiter{allowed: true}, identity.AccessClaims{UserID: ownerID},
		http.MethodPut, "/api/v1/me/alerts", "", "", true)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("unsupported method status=%d body=%s", response.Code, response.Body.String())
	}
}

func serveAlertRequest(t *testing.T, service AlertService, limiter RateLimiter, claims identity.AccessClaims,
	method, path, body, contentType string, authenticated bool, idempotencyKeys ...string) *httptest.ResponseRecorder {
	t.Helper()
	authHandler := NewAuthHandler(&fakeAuthService{claims: claims}, &fakeRateLimiter{allowed: true})
	mux := http.NewServeMux()
	NewAlertHandler(service, limiter).RegisterRoutes(mux, authHandler)
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if method == http.MethodPost {
		idempotencyKey := uuid.New().String()
		if len(idempotencyKeys) > 0 {
			idempotencyKey = idempotencyKeys[0]
		}
		if idempotencyKey != "" {
			request.Header.Set("Idempotency-Key", idempotencyKey)
		}
	}
	if authenticated {
		request.Header.Set("Authorization", "Bearer access-secret")
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	return response
}

type alertServiceStub struct {
	ownerID              uuid.UUID
	alertID              uuid.UUID
	rules                []appalert.Rule
	createdRule          appalert.Rule
	updatedRule          appalert.Rule
	createOwnerID        uuid.UUID
	createIdempotencyKey uuid.UUID
	createInput          appalert.RuleInput
	updateOwnerID        uuid.UUID
	updateInput          appalert.RuleInput
	deleteOwnerID        uuid.UUID
	lastOwnerID          uuid.UUID
	lastAlertID          uuid.UUID
	listCalls            []uuid.UUID
	historyEntries       []appalert.TriggerHistoryEntry
	historyOwnerID       uuid.UUID
	historyAlertID       uuid.UUID
	historyLimit         int32
	historyOffset        int32
}

func (s *alertServiceStub) List(_ context.Context, ownerID uuid.UUID, _, _ int32) ([]appalert.Rule, int64, error) {
	s.lastOwnerID = ownerID
	s.listCalls = append(s.listCalls, ownerID)
	if ownerID != s.ownerID {
		return nil, 0, appalert.ErrNotFound
	}
	return s.rules, int64(len(s.rules)), nil
}

func (s *alertServiceStub) ListTriggerHistory(_ context.Context, ownerID, alertID uuid.UUID, limit, offset int32) ([]appalert.TriggerHistoryEntry, int64, error) {
	s.historyOwnerID, s.historyAlertID, s.historyLimit, s.historyOffset = ownerID, alertID, limit, offset
	if ownerID != s.ownerID || alertID != s.alertID {
		return nil, 0, appalert.ErrNotFound
	}
	return s.historyEntries, int64(len(s.historyEntries)), nil
}

func (s *alertServiceStub) Create(_ context.Context, ownerID, idempotencyKey uuid.UUID, input appalert.RuleInput) (appalert.Rule, error) {
	s.createOwnerID, s.createIdempotencyKey, s.createInput = ownerID, idempotencyKey, input
	if ownerID != s.ownerID {
		return appalert.Rule{}, appalert.ErrNotFound
	}
	return s.createdRule, nil
}

func (s *alertServiceStub) Update(_ context.Context, ownerID, alertID uuid.UUID, input appalert.RuleInput) (appalert.Rule, bool, error) {
	s.updateOwnerID, s.lastOwnerID, s.lastAlertID, s.updateInput = ownerID, ownerID, alertID, input
	if ownerID != s.ownerID || alertID != s.alertID {
		return appalert.Rule{}, false, appalert.ErrNotFound
	}
	return s.updatedRule, true, nil
}

func (s *alertServiceStub) Delete(_ context.Context, ownerID, alertID uuid.UUID) (bool, error) {
	s.deleteOwnerID, s.lastOwnerID, s.lastAlertID = ownerID, ownerID, alertID
	if ownerID != s.ownerID || alertID != s.alertID {
		return false, appalert.ErrNotFound
	}
	return true, nil
}
