package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/app/watchlist"
	"github.com/goodaarzii/Chirypto/internal/platform/apierror"
	"github.com/goodaarzii/Chirypto/internal/transport/marketgrpc"
)

const watchlistRateLimit = 60

type WatchlistService interface {
	List(context.Context, uuid.UUID) ([]watchlist.Watchlist, error)
	Create(context.Context, uuid.UUID, string) (watchlist.Watchlist, error)
	Rename(context.Context, uuid.UUID, uuid.UUID, string) (watchlist.Watchlist, bool, error)
	Delete(context.Context, uuid.UUID, uuid.UUID) (bool, error)
	AddAsset(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (watchlist.Item, bool, error)
	RemoveAsset(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (bool, error)
	ReorderAssets(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID) ([]watchlist.Item, bool, error)
}

type CanonicalAssetValidator interface {
	AssetExists(context.Context, string) (bool, error)
}

type WatchlistHandler struct {
	service WatchlistService
	assets  CanonicalAssetValidator
	limiter RateLimiter
}

type createWatchlistRequest struct {
	Name string `json:"name"`
}

type addWatchlistAssetRequest struct {
	AssetID string `json:"asset_id"`
}

type reorderWatchlistAssetsRequest struct {
	AssetIDs []string `json:"asset_ids"`
}

type watchlistCollectionResponse struct {
	Watchlists []watchlistResponse `json:"watchlists"`
}

type watchlistResponse struct {
	ID        string                  `json:"id"`
	Name      string                  `json:"name"`
	Items     []watchlistItemResponse `json:"items"`
	CreatedAt time.Time               `json:"created_at"`
	UpdatedAt time.Time               `json:"updated_at"`
}

type watchlistItemsResponse struct {
	Items []watchlistItemResponse `json:"items"`
}

type watchlistItemResponse struct {
	AssetID  string    `json:"asset_id"`
	Position int       `json:"position"`
	AddedAt  time.Time `json:"added_at"`
}

func NewWatchlistHandler(service WatchlistService, assets CanonicalAssetValidator, limiter RateLimiter) *WatchlistHandler {
	return &WatchlistHandler{service: service, assets: assets, limiter: limiter}
}

func (h *WatchlistHandler) RegisterRoutes(mux *http.ServeMux, auth *AuthHandler) {
	protect := func(next http.Handler) http.Handler {
		if auth == nil {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeFault(w, r, apierror.ServiceUnavailable, watchlist.ErrUnavailable)
			})
		}
		return auth.RequireAuthentication(next)
	}
	mux.Handle("/api/v1/me/watchlists", protect(http.HandlerFunc(h.collection)))
	mux.Handle("/api/v1/me/watchlists/", protect(http.HandlerFunc(h.resource)))
}

func (h *WatchlistHandler) collection(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		writeFault(w, r, apierror.BadRequest, errors.New("watchlist collection does not accept query parameters"))
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeFault(w, r, apierror.Unauthenticated, nil)
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, watchlist.ErrUnavailable)
		return
	}
	if !h.allow(w, r, principal.UserID) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		watchlists, err := h.service.List(r.Context(), principal.UserID)
		if err != nil {
			writeWatchlistFault(w, r, err)
			return
		}
		response := watchlistCollectionResponse{Watchlists: make([]watchlistResponse, 0, len(watchlists))}
		for _, current := range watchlists {
			response.Watchlists = append(response.Watchlists, watchlistResponseFrom(current))
		}
		writeWatchlistJSON(w, r, http.StatusOK, response)
	case http.MethodPost:
		var request createWatchlistRequest
		if err := decodeJSON(w, r, &request); err != nil {
			writeDecodeError(w, r, err)
			return
		}
		created, err := h.service.Create(r.Context(), principal.UserID, request.Name)
		if err != nil {
			writeWatchlistFault(w, r, err)
			return
		}
		writeWatchlistJSON(w, r, http.StatusCreated, watchlistResponseFrom(created))
	default:
		writeFault(w, r, apierror.MethodNotAllowed, nil)
	}
}

func (h *WatchlistHandler) resource(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		writeFault(w, r, apierror.BadRequest, errors.New("watchlist resource does not accept query parameters"))
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeFault(w, r, apierror.Unauthenticated, nil)
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, watchlist.ErrUnavailable)
		return
	}
	if !h.allow(w, r, principal.UserID) {
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/me/watchlists/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	watchlistID, err := uuid.Parse(parts[0])
	if err != nil || watchlistID == uuid.Nil {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	switch {
	case len(parts) == 1:
		h.watchlistResource(w, r, principal.UserID, watchlistID)
	case len(parts) == 2 && parts[1] == "items":
		h.addAsset(w, r, principal.UserID, watchlistID)
	case len(parts) == 3 && parts[1] == "items" && parts[2] == "order":
		h.reorderAssets(w, r, principal.UserID, watchlistID)
	case len(parts) == 3 && parts[1] == "items":
		h.removeAsset(w, r, principal.UserID, watchlistID, parts[2])
	default:
		writeFault(w, r, apierror.NotFound, nil)
	}
}

func (h *WatchlistHandler) watchlistResource(w http.ResponseWriter, r *http.Request, ownerID, watchlistID uuid.UUID) {
	switch r.Method {
	case http.MethodPatch:
		var request createWatchlistRequest
		if err := decodeJSON(w, r, &request); err != nil {
			writeDecodeError(w, r, err)
			return
		}
		updated, _, err := h.service.Rename(r.Context(), ownerID, watchlistID, request.Name)
		if err != nil {
			writeWatchlistFault(w, r, err)
			return
		}
		writeWatchlistJSON(w, r, http.StatusOK, watchlistResponseFrom(updated))
	case http.MethodDelete:
		if _, err := h.service.Delete(r.Context(), ownerID, watchlistID); err != nil {
			writeWatchlistFault(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeFault(w, r, apierror.MethodNotAllowed, nil)
	}
}

func (h *WatchlistHandler) addAsset(w http.ResponseWriter, r *http.Request, ownerID, watchlistID uuid.UUID) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	var request addWatchlistAssetRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	assetID, err := uuid.Parse(request.AssetID)
	if err != nil || assetID == uuid.Nil {
		writeFault(w, r, apierror.BadRequest, errors.New("asset_id must be a non-zero UUID"))
		return
	}
	if h.assets == nil {
		writeFault(w, r, apierror.ServiceUnavailable, marketgrpc.ErrUnavailable)
		return
	}
	exists, err := h.assets.AssetExists(r.Context(), assetID.String())
	if err != nil {
		writeWatchlistFault(w, r, err)
		return
	}
	if !exists {
		writeFault(w, r, apierror.NotFound, marketgrpc.ErrNotFound)
		return
	}
	item, changed, err := h.service.AddAsset(r.Context(), ownerID, watchlistID, assetID)
	if err != nil {
		writeWatchlistFault(w, r, err)
		return
	}
	status := http.StatusOK
	if changed {
		status = http.StatusCreated
	}
	writeWatchlistJSON(w, r, status, watchlistItemResponseFrom(item))
}

func (h *WatchlistHandler) removeAsset(w http.ResponseWriter, r *http.Request, ownerID, watchlistID uuid.UUID, rawAssetID string) {
	if r.Method != http.MethodDelete {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	assetID, err := uuid.Parse(rawAssetID)
	if err != nil || assetID == uuid.Nil {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	if _, err := h.service.RemoveAsset(r.Context(), ownerID, watchlistID, assetID); err != nil {
		writeWatchlistFault(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *WatchlistHandler) reorderAssets(w http.ResponseWriter, r *http.Request, ownerID, watchlistID uuid.UUID) {
	if r.Method != http.MethodPut {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	var request reorderWatchlistAssetsRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if request.AssetIDs == nil || len(request.AssetIDs) > watchlist.MaximumAssetsPerWatchlist {
		writeFault(w, r, apierror.BadRequest, watchlist.ErrInvalidOrder)
		return
	}
	assetIDs := make([]uuid.UUID, 0, len(request.AssetIDs))
	for _, rawAssetID := range request.AssetIDs {
		assetID, err := uuid.Parse(rawAssetID)
		if err != nil || assetID == uuid.Nil {
			writeFault(w, r, apierror.BadRequest, watchlist.ErrInvalidOrder)
			return
		}
		assetIDs = append(assetIDs, assetID)
	}
	items, _, err := h.service.ReorderAssets(r.Context(), ownerID, watchlistID, assetIDs)
	if err != nil {
		writeWatchlistFault(w, r, err)
		return
	}
	response := watchlistItemsResponse{Items: make([]watchlistItemResponse, 0, len(items))}
	for _, item := range items {
		response.Items = append(response.Items, watchlistItemResponseFrom(item))
	}
	writeWatchlistJSON(w, r, http.StatusOK, response)
}

func (h *WatchlistHandler) allow(w http.ResponseWriter, r *http.Request, ownerID uuid.UUID) bool {
	if h.limiter == nil {
		writeFault(w, r, apierror.ServiceUnavailable, watchlist.ErrUnavailable)
		return false
	}
	allowed, err := h.limiter.Allow(r.Context(), rateLimitKey("watchlist-user", ownerID.String()), watchlistRateLimit, time.Minute)
	if err != nil {
		writeFault(w, r, apierror.ServiceUnavailable, watchlist.ErrUnavailable)
		return false
	}
	if !allowed {
		writeFault(w, r, apierror.RateLimited, nil)
		return false
	}
	return true
}

func writeWatchlistFault(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, watchlist.ErrNotFound), errors.Is(err, marketgrpc.ErrNotFound):
		writeFault(w, r, apierror.NotFound, err)
	case errors.Is(err, watchlist.ErrInvalidInput), errors.Is(err, watchlist.ErrInvalidOrder), errors.Is(err, marketgrpc.ErrInvalidRequest):
		writeFault(w, r, apierror.BadRequest, err)
	case errors.Is(err, watchlist.ErrLimitReached):
		writeFault(w, r, apierror.Conflict, err)
	case errors.Is(err, watchlist.ErrUnavailable), errors.Is(err, marketgrpc.ErrUnavailable):
		writeFault(w, r, apierror.ServiceUnavailable, err)
	default:
		writeFault(w, r, apierror.InternalError, err)
	}
}

func watchlistResponseFrom(value watchlist.Watchlist) watchlistResponse {
	items := make([]watchlistItemResponse, 0, len(value.Items))
	for _, item := range value.Items {
		items = append(items, watchlistItemResponseFrom(item))
	}
	return watchlistResponse{
		ID: value.ID.String(), Name: value.Name, Items: items,
		CreatedAt: value.CreatedAt.UTC(), UpdatedAt: value.UpdatedAt.UTC(),
	}
}

func watchlistItemResponseFrom(value watchlist.Item) watchlistItemResponse {
	return watchlistItemResponse{AssetID: value.AssetID.String(), Position: value.Position, AddedAt: value.AddedAt.UTC()}
}

func writeWatchlistJSON(w http.ResponseWriter, r *http.Request, status int, response any) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(response); err != nil {
		writeFault(w, r, apierror.InternalError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(body.Bytes()); err != nil {
		slog.WarnContext(r.Context(), "could not write watchlist response")
	}
}
