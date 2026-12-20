package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/app/identity"
	"github.com/goodaarzii/Chirypto/internal/app/watchlist"
	"github.com/goodaarzii/Chirypto/internal/transport/marketgrpc"
)

func TestWatchlistRoutesRequireAuthenticationAndUsePrincipalOwnership(t *testing.T) {
	ownerID, listID := uuid.New(), uuid.New()
	service := &watchlistServiceStub{ownerID: ownerID, watchlistID: listID}
	limiter := &fakeRateLimiter{allowed: true}
	response := serveWatchlistRequest(t, service, &assetValidatorStub{exists: true}, limiter, identity.AccessClaims{UserID: ownerID}, http.MethodGet, "/api/v1/me/watchlists", "", "", false)
	if response.Code != http.StatusUnauthorized || len(limiter.keys) != 0 {
		t.Fatalf("unauthenticated list status=%d limiter calls=%d body=%s", response.Code, len(limiter.keys), response.Body.String())
	}

	response = serveWatchlistRequest(t, service, &assetValidatorStub{exists: true}, limiter, identity.AccessClaims{UserID: ownerID}, http.MethodGet, "/api/v1/me/watchlists", "", "", true)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("list status=%d cache-control=%q body=%s", response.Code, response.Header().Get("Cache-Control"), response.Body.String())
	}
	if service.lastOwnerID != ownerID || len(service.listCalls) != 1 {
		t.Fatalf("list owner=%s calls=%d, want principal %s", service.lastOwnerID, len(service.listCalls), ownerID)
	}
	if len(limiter.keys) != 1 || strings.Contains(limiter.keys[0], ownerID.String()) {
		t.Fatalf("watchlist rate-limit keys=%v; want one hashed owner key", limiter.keys)
	}

	foreignListID := uuid.New()
	response = serveWatchlistRequest(t, service, &assetValidatorStub{exists: true}, limiter, identity.AccessClaims{UserID: ownerID}, http.MethodPatch,
		"/api/v1/me/watchlists/"+foreignListID.String(), `{"name":"Private"}`, "application/json", true)
	if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), foreignListID.String()) {
		t.Fatalf("foreign watchlist status=%d body=%s", response.Code, response.Body.String())
	}
	if service.lastOwnerID != ownerID || service.lastWatchlistID != foreignListID {
		t.Fatalf("foreign watchlist owner/resource=%s/%s", service.lastOwnerID, service.lastWatchlistID)
	}
}

func TestWatchlistHandlerSupportsCRUDAndItemOperations(t *testing.T) {
	ownerID, listID, assetID := uuid.New(), uuid.New(), uuid.New()
	now := time.Date(2026, time.December, 20, 12, 0, 0, 0, time.UTC)
	service := &watchlistServiceStub{
		ownerID:     ownerID,
		watchlistID: listID,
		watchlists: []watchlist.Watchlist{{
			ID: listID, OwnerID: ownerID, Name: "Favorites", CreatedAt: now, UpdatedAt: now,
			Items: []watchlist.Item{{AssetID: assetID, Position: 0, AddedAt: now}},
		}},
	}
	claims := identity.AccessClaims{UserID: ownerID}
	limiter := &fakeRateLimiter{allowed: true}
	validator := &assetValidatorStub{exists: true}

	response := serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodGet, "/api/v1/me/watchlists", "", "", true)
	if response.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", response.Code, response.Body.String())
	}
	var collection watchlistCollectionResponse
	if err := json.Unmarshal(response.Body.Bytes(), &collection); err != nil {
		t.Fatalf("decode collection response: %v", err)
	}
	if len(collection.Watchlists) != 1 || collection.Watchlists[0].ID != listID.String() || collection.Watchlists[0].Items[0].AssetID != assetID.String() {
		t.Fatalf("watchlist snapshot=%+v", collection)
	}

	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost, "/api/v1/me/watchlists", `{"name":"New list"}`, "application/json", true)
	if response.Code != http.StatusCreated || service.createOwnerID != ownerID || service.createdName != "New list" {
		t.Fatalf("create status=%d owner=%s name=%q body=%s", response.Code, service.createOwnerID, service.createdName, response.Body.String())
	}

	resourcePath := "/api/v1/me/watchlists/" + listID.String()
	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPatch, resourcePath, `{"name":"Renamed"}`, "application/json", true)
	if response.Code != http.StatusOK || service.renamedName != "Renamed" || service.lastOwnerID != ownerID {
		t.Fatalf("rename status=%d name=%q owner=%s body=%s", response.Code, service.renamedName, service.lastOwnerID, response.Body.String())
	}

	itemsPath := resourcePath + "/items"
	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost, itemsPath, `{"asset_id":"`+assetID.String()+`"}`, "application/json", true)
	if response.Code != http.StatusCreated || validator.lastAssetID != assetID.String() || service.lastAssetID != assetID {
		t.Fatalf("add status=%d validated=%q added=%s body=%s", response.Code, validator.lastAssetID, service.lastAssetID, response.Body.String())
	}
	service.addDuplicate = true
	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost, itemsPath, `{"asset_id":"`+assetID.String()+`"}`, "application/json", true)
	if response.Code != http.StatusOK {
		t.Fatalf("duplicate add status=%d body=%s, want 200", response.Code, response.Body.String())
	}
	service.addDuplicate = false

	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPut, resourcePath+"/items/order",
		`{"asset_ids":["`+assetID.String()+`"]}`, "application/json", true)
	if response.Code != http.StatusOK || len(service.reorderedAssetIDs) != 1 || service.reorderedAssetIDs[0] != assetID {
		t.Fatalf("reorder status=%d assets=%v body=%s", response.Code, service.reorderedAssetIDs, response.Body.String())
	}

	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodDelete, itemsPath+"/"+assetID.String(), "", "", true)
	if response.Code != http.StatusNoContent || service.lastAssetID != assetID {
		t.Fatalf("remove status=%d asset=%s body=%s", response.Code, service.lastAssetID, response.Body.String())
	}

	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodDelete, resourcePath, "", "", true)
	if response.Code != http.StatusNoContent || service.deletedOwnerID != ownerID || service.deletedListID != listID {
		t.Fatalf("delete status=%d owner/resource=%s/%s body=%s", response.Code, service.deletedOwnerID, service.deletedListID, response.Body.String())
	}
}

func TestWatchlistHandlerValidatesBodiesAndMapsDependencies(t *testing.T) {
	ownerID, listID := uuid.New(), uuid.New()
	claims := identity.AccessClaims{UserID: ownerID}
	limiter := &fakeRateLimiter{allowed: true}
	service := &watchlistServiceStub{ownerID: ownerID, watchlistID: listID}
	validator := &assetValidatorStub{exists: true}

	response := serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost, "/api/v1/me/watchlists", `{"name":"ok","unknown":true}`, "application/json", true)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d body=%s", response.Code, response.Body.String())
	}
	largeBody := `{"name":"` + strings.Repeat("x", maximumRequestBody) + `"}`
	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost, "/api/v1/me/watchlists", largeBody, "application/json", true)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status=%d body=%s", response.Code, response.Body.String())
	}
	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost, "/api/v1/me/watchlists", `{"name":"ok"}`, "text/plain", true)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid content type status=%d body=%s", response.Code, response.Body.String())
	}

	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost,
		"/api/v1/me/watchlists/"+listID.String()+"/items", `{"asset_id":"invalid"}`, "application/json", true)
	if response.Code != http.StatusBadRequest || validator.calls != 0 {
		t.Fatalf("malformed asset status=%d validation calls=%d body=%s", response.Code, validator.calls, response.Body.String())
	}
	assetID := uuid.New()
	validator.exists = false
	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost,
		"/api/v1/me/watchlists/"+listID.String()+"/items", `{"asset_id":"`+assetID.String()+`"}`, "application/json", true)
	if response.Code != http.StatusNotFound || service.addCalls != 0 {
		t.Fatalf("missing asset status=%d add calls=%d body=%s", response.Code, service.addCalls, response.Body.String())
	}

	validator.exists = true
	validator.err = marketgrpc.ErrUnavailable
	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost,
		"/api/v1/me/watchlists/"+listID.String()+"/items", `{"asset_id":"`+assetID.String()+`"}`, "application/json", true)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("Market Data failure status=%d body=%s", response.Code, response.Body.String())
	}

	service.createErr = watchlist.ErrLimitReached
	response = serveWatchlistRequest(t, service, validator, limiter, claims, http.MethodPost, "/api/v1/me/watchlists", `{"name":"overflow"}`, "application/json", true)
	if response.Code != http.StatusConflict {
		t.Fatalf("watchlist cap status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestWatchlistHandlerRejectsRateLimitedAndUnsupportedRequests(t *testing.T) {
	ownerID := uuid.New()
	claims := identity.AccessClaims{UserID: ownerID}
	service := &watchlistServiceStub{ownerID: ownerID}
	response := serveWatchlistRequest(t, service, &assetValidatorStub{exists: true}, &fakeRateLimiter{allowed: false}, claims, http.MethodGet, "/api/v1/me/watchlists", "", "", true)
	if response.Code != http.StatusTooManyRequests || len(service.listCalls) != 0 {
		t.Fatalf("rate-limit status=%d list calls=%d body=%s", response.Code, len(service.listCalls), response.Body.String())
	}
	response = serveWatchlistRequest(t, service, &assetValidatorStub{exists: true}, &fakeRateLimiter{allowed: true}, claims, http.MethodPut, "/api/v1/me/watchlists", "", "", true)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("unsupported method status=%d body=%s", response.Code, response.Body.String())
	}
}

func serveWatchlistRequest(t *testing.T, service WatchlistService, assets CanonicalAssetValidator, limiter RateLimiter, claims identity.AccessClaims, method, path, body, contentType string, authenticated bool) *httptest.ResponseRecorder {
	t.Helper()
	authService := &fakeAuthService{claims: claims}
	authHandler := NewAuthHandler(authService, &fakeRateLimiter{allowed: true})
	mux := http.NewServeMux()
	NewWatchlistHandler(service, assets, limiter).RegisterRoutes(mux, authHandler)
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if authenticated {
		request.Header.Set("Authorization", "Bearer access-secret")
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	return response
}

type watchlistServiceStub struct {
	ownerID           uuid.UUID
	watchlistID       uuid.UUID
	watchlists        []watchlist.Watchlist
	createErr         error
	addDuplicate      bool
	lastOwnerID       uuid.UUID
	lastWatchlistID   uuid.UUID
	lastAssetID       uuid.UUID
	createOwnerID     uuid.UUID
	createdName       string
	renamedName       string
	deletedOwnerID    uuid.UUID
	deletedListID     uuid.UUID
	addCalls          int
	listCalls         []uuid.UUID
	reorderedAssetIDs []uuid.UUID
}

func (s *watchlistServiceStub) List(_ context.Context, ownerID uuid.UUID) ([]watchlist.Watchlist, error) {
	s.lastOwnerID = ownerID
	s.listCalls = append(s.listCalls, ownerID)
	if ownerID != s.ownerID {
		return nil, watchlist.ErrNotFound
	}
	return s.watchlists, nil
}

func (s *watchlistServiceStub) Create(_ context.Context, ownerID uuid.UUID, name string) (watchlist.Watchlist, error) {
	s.createOwnerID = ownerID
	s.createdName = name
	if s.createErr != nil {
		return watchlist.Watchlist{}, s.createErr
	}
	return watchlist.Watchlist{ID: uuid.New(), OwnerID: ownerID, Name: name}, nil
}

func (s *watchlistServiceStub) Rename(_ context.Context, ownerID, watchlistID uuid.UUID, name string) (watchlist.Watchlist, bool, error) {
	s.lastOwnerID, s.lastWatchlistID, s.renamedName = ownerID, watchlistID, name
	if ownerID != s.ownerID || watchlistID != s.watchlistID {
		return watchlist.Watchlist{}, false, watchlist.ErrNotFound
	}
	return watchlist.Watchlist{ID: watchlistID, OwnerID: ownerID, Name: name}, true, nil
}

func (s *watchlistServiceStub) Delete(_ context.Context, ownerID, watchlistID uuid.UUID) (bool, error) {
	s.deletedOwnerID, s.deletedListID = ownerID, watchlistID
	if ownerID != s.ownerID || watchlistID != s.watchlistID {
		return false, watchlist.ErrNotFound
	}
	return true, nil
}

func (s *watchlistServiceStub) AddAsset(_ context.Context, ownerID, watchlistID, assetID uuid.UUID) (watchlist.Item, bool, error) {
	s.lastOwnerID, s.lastWatchlistID, s.lastAssetID = ownerID, watchlistID, assetID
	s.addCalls++
	if ownerID != s.ownerID || watchlistID != s.watchlistID {
		return watchlist.Item{}, false, watchlist.ErrNotFound
	}
	return watchlist.Item{AssetID: assetID, Position: 0, AddedAt: time.Now().UTC()}, !s.addDuplicate, nil
}

func (s *watchlistServiceStub) RemoveAsset(_ context.Context, ownerID, watchlistID, assetID uuid.UUID) (bool, error) {
	s.lastOwnerID, s.lastWatchlistID, s.lastAssetID = ownerID, watchlistID, assetID
	if ownerID != s.ownerID || watchlistID != s.watchlistID {
		return false, watchlist.ErrNotFound
	}
	return false, nil
}

func (s *watchlistServiceStub) ReorderAssets(_ context.Context, ownerID, watchlistID uuid.UUID, assetIDs []uuid.UUID) ([]watchlist.Item, bool, error) {
	s.lastOwnerID, s.lastWatchlistID = ownerID, watchlistID
	if ownerID != s.ownerID || watchlistID != s.watchlistID {
		return nil, false, watchlist.ErrNotFound
	}
	s.reorderedAssetIDs = append([]uuid.UUID(nil), assetIDs...)
	items := make([]watchlist.Item, 0, len(assetIDs))
	for position, assetID := range assetIDs {
		items = append(items, watchlist.Item{AssetID: assetID, Position: position, AddedAt: time.Now().UTC()})
	}
	return items, true, nil
}

type assetValidatorStub struct {
	exists      bool
	err         error
	calls       int
	lastAssetID string
}

func (s *assetValidatorStub) AssetExists(_ context.Context, assetID string) (bool, error) {
	s.calls++
	s.lastAssetID = assetID
	return s.exists, s.err
}

func TestWatchlistHandlerReturnsStableErrorEnvelope(t *testing.T) {
	ownerID := uuid.New()
	service := &watchlistServiceStub{ownerID: ownerID, createErr: fmt.Errorf("database detail: %w", watchlist.ErrUnavailable)}
	response := serveWatchlistRequest(t, service, &assetValidatorStub{}, &fakeRateLimiter{allowed: true}, identity.AccessClaims{UserID: ownerID}, http.MethodGet, "/api/v1/me/watchlists?limit=1", "", "", true)
	assertWatchlistErrorCode(t, response, http.StatusBadRequest, "BAD_REQUEST")
	response = serveWatchlistRequest(t, service, &assetValidatorStub{}, &fakeRateLimiter{allowed: true}, identity.AccessClaims{UserID: ownerID}, http.MethodPost, "/api/v1/me/watchlists", `{"name":"New"}`, "application/json", true)
	assertWatchlistErrorCode(t, response, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE")
}

func assertWatchlistErrorCode(t *testing.T, response *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if response.Code != status || strings.Contains(response.Body.String(), "database detail") {
		t.Fatalf("error status=%d body=%s, want status %d and hidden cause", response.Code, response.Body.String(), status)
	}
	var envelope struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	if envelope.Error.Code != code {
		t.Fatalf("error code=%q, want %q", envelope.Error.Code, code)
	}
}
