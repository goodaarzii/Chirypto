package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/app/identity"
	apprealtime "github.com/goodaarzii/Chirypto/internal/app/realtime"
	"github.com/goodaarzii/Chirypto/internal/platform/apierror"
	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
)

const maximumRequestBody = 8 * 1024

type AuthService interface {
	Register(context.Context, string, string) (identity.TokenPair, error)
	Login(context.Context, string, string) (identity.TokenPair, error)
	Refresh(context.Context, string, uuid.UUID) (identity.TokenPair, error)
	Logout(context.Context, string) error
	ValidateAccess(context.Context, string) (identity.AccessClaims, error)
	GetProfile(context.Context, uuid.UUID, uuid.UUID) (identity.Profile, error)
	GetPreferences(context.Context, uuid.UUID, uuid.UUID) (identity.Preferences, error)
	UpdatePreferences(context.Context, uuid.UUID, uuid.UUID, string) (identity.Preferences, error)
	UpdatePreferenceSettings(context.Context, uuid.UUID, identity.PreferenceSettings) (identity.Preferences, error)
	ListSessions(context.Context, uuid.UUID, uuid.UUID, int, int) (identity.SessionPage, error)
	RevokeUserSession(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error
}

type RateLimiter interface {
	Allow(context.Context, string, int64, time.Duration) (bool, error)
}

type BrowserTicketIssuer interface {
	Issue(context.Context, apprealtime.BrowserTicketPrincipal, string) (string, time.Time, error)
}

type AuthHandler struct {
	service               AuthService
	limiter               RateLimiter
	ticketIssuer          BrowserTicketIssuer
	allowedBrowserOrigins []string
}

type credentialsRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type tokenResponse struct {
	UserID       string `json:"user_id"`
	Email        string `json:"email,omitempty"`
	TokenType    string `json:"token_type"`
	AccessToken  string `json:"access_token"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

type profileResponse struct {
	UserID    string    `json:"user_id"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

type preferencesRequest struct {
	DefaultQuoteCurrency string `json:"default_quote_currency"`
}

type preferenceSettingsRequest struct {
	DefaultQuoteCurrency  string                         `json:"default_quote_currency"`
	Theme                 identity.DisplayTheme          `json:"theme"`
	CompactMode           *bool                          `json:"compact_mode"`
	NotificationsEnabled  *bool                          `json:"notifications_enabled"`
	NotificationFrequency identity.NotificationFrequency `json:"notification_frequency"`
}

type preferencesResponse struct {
	UserID                string                         `json:"user_id"`
	DefaultQuoteCurrency  string                         `json:"default_quote_currency"`
	Theme                 identity.DisplayTheme          `json:"theme"`
	CompactMode           bool                           `json:"compact_mode"`
	NotificationsEnabled  bool                           `json:"notifications_enabled"`
	NotificationFrequency identity.NotificationFrequency `json:"notification_frequency"`
	UpdatedAt             time.Time                      `json:"updated_at"`
}

type sessionResponse struct {
	SessionID  string    `json:"session_id"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Current    bool      `json:"current"`
}

type sessionPageResponse struct {
	Sessions []sessionResponse `json:"sessions"`
	Limit    int               `json:"limit"`
	Offset   int               `json:"offset"`
	HasMore  bool              `json:"has_more"`
}

type browserTicketResponse struct {
	Ticket    string    `json:"ticket"`
	ExpiresAt time.Time `json:"expires_at"`
}

type principalContextKey struct{}

func NewAuthHandler(service AuthService, limiter RateLimiter) *AuthHandler {
	return &AuthHandler{service: service, limiter: limiter}
}

func NewAuthHandlerWithBrowserTickets(service AuthService, limiter RateLimiter, ticketIssuer BrowserTicketIssuer, allowedOrigins []string) *AuthHandler {
	return &AuthHandler{
		service:               service,
		limiter:               limiter,
		ticketIssuer:          ticketIssuer,
		allowedBrowserOrigins: append([]string(nil), allowedOrigins...),
	}
}

func (h *AuthHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/auth/register", h.register)
	mux.HandleFunc("/api/v1/auth/login", h.login)
	mux.HandleFunc("/api/v1/auth/refresh", h.refresh)
	mux.HandleFunc("/api/v1/auth/logout", h.logout)
	mux.Handle("/api/v1/users/", h.RequireAuthentication(http.HandlerFunc(h.userResource)))
	mux.Handle("/api/v1/me/preferences", h.RequireAuthentication(http.HandlerFunc(h.selfPreferences)))
	mux.Handle("/api/v1/me/realtime/ticket", h.browserTicketOriginGate(h.RequireAuthentication(http.HandlerFunc(h.issueRealtimeTicket))))
}

func (h *AuthHandler) issueRealtimeTicket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeBearerFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	if h.ticketIssuer == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	if !h.allow(w, r, "realtime-ticket-user", principal.UserID.String(), 20, time.Minute) {
		return
	}
	origin, ok := httpmiddleware.AllowedOrigin(r.Header.Values("Origin"), h.allowedBrowserOrigins)
	if !ok {
		writeFault(w, r, apierror.Forbidden, nil)
		return
	}
	ticket, expiresAt, err := h.ticketIssuer.Issue(r.Context(), apprealtime.BrowserTicketPrincipal{
		UserID: principal.UserID, SessionID: principal.SessionID, AccessExpires: principal.ExpiresAt,
	}, origin)
	if err != nil {
		switch {
		case errors.Is(err, apprealtime.ErrInvalidBrowserTicket), errors.Is(err, identity.ErrInvalidToken):
			writeBearerFault(w, r, apierror.Unauthenticated, err)
		case errors.Is(err, apprealtime.ErrBrowserTicketUnavailable), errors.Is(err, identity.ErrUnavailable):
			writeFault(w, r, apierror.ServiceUnavailable, err)
		default:
			writeFault(w, r, apierror.InternalError, err)
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(browserTicketResponse{Ticket: ticket, ExpiresAt: expiresAt.UTC()}); err != nil {
		return
	}
}

func (h *AuthHandler) browserTicketOriginGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin, ok := httpmiddleware.AllowedOrigin(r.Header.Values("Origin"), h.allowedBrowserOrigins)
		if !ok {
			writeFault(w, r, apierror.Forbidden, nil)
			return
		}
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", http.MethodPost)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization")
		w.Header().Set("Access-Control-Max-Age", "300")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodOptions {
			if r.Header.Get("Access-Control-Request-Method") != http.MethodPost || !validBrowserTicketPreflightHeaders(r.Header.Get("Access-Control-Request-Headers")) {
				writeFault(w, r, apierror.Forbidden, nil)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func validBrowserTicketPreflightHeaders(raw string) bool {
	if raw == "" {
		return true
	}
	for _, header := range strings.Split(raw, ",") {
		if !strings.EqualFold(strings.TrimSpace(header), "authorization") {
			return false
		}
	}
	return true
}

func (h *AuthHandler) register(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	var request credentialsRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if !h.allow(w, r, "register-ip", requestPeer(r), 5, time.Hour) {
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	pair, err := h.service.Register(r.Context(), request.Email, request.Password)
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrInvalidInput):
			writeFault(w, r, apierror.BadRequest, err)
		case errors.Is(err, identity.ErrEmailTaken):
			writeFault(w, r, apierror.Conflict, err)
		case errors.Is(err, identity.ErrUnavailable):
			writeFault(w, r, apierror.ServiceUnavailable, err)
		default:
			writeFault(w, r, apierror.InternalError, err)
		}
		return
	}
	writeTokenResponse(w, r, http.StatusCreated, pair)
}

func (h *AuthHandler) login(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	var request credentialsRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if !h.allow(w, r, "login-ip", requestPeer(r), 30, 15*time.Minute) {
		return
	}
	if email, err := identity.NormalizeEmail(request.Email); err == nil && !h.allow(w, r, "login-email", strings.ToLower(email), 8, 15*time.Minute) {
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	pair, err := h.service.Login(r.Context(), request.Email, request.Password)
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrInvalidInput):
			writeFault(w, r, apierror.BadRequest, err)
		case errors.Is(err, identity.ErrInvalidCredentials), errors.Is(err, identity.ErrInvalidToken):
			writeFault(w, r, apierror.Unauthenticated, err)
		case errors.Is(err, identity.ErrUnavailable):
			writeFault(w, r, apierror.ServiceUnavailable, err)
		default:
			writeFault(w, r, apierror.InternalError, err)
		}
		return
	}
	writeTokenResponse(w, r, http.StatusOK, pair)
}

func (h *AuthHandler) refresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	var request refreshRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	idempotencyKey, ok := refreshIdempotencyKey(r)
	if !ok {
		writeFault(w, r, apierror.BadRequest, identity.ErrInvalidInput)
		return
	}
	if !h.allow(w, r, "refresh-ip", requestPeer(r), 60, time.Minute) {
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	pair, err := h.service.Refresh(r.Context(), request.RefreshToken, idempotencyKey)
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrInvalidToken):
			writeFault(w, r, apierror.Unauthenticated, err)
		case errors.Is(err, identity.ErrUnavailable):
			writeFault(w, r, apierror.ServiceUnavailable, err)
		default:
			writeFault(w, r, apierror.InternalError, err)
		}
		return
	}
	writeTokenResponse(w, r, http.StatusOK, pair)
}

func (h *AuthHandler) logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	token, ok := bearerToken(r)
	if !ok {
		writeBearerFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	if !h.allow(w, r, "logout-ip", requestPeer(r), 60, time.Minute) {
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	if err := h.service.Logout(r.Context(), token); err != nil {
		switch {
		case errors.Is(err, identity.ErrInvalidToken):
			writeBearerFault(w, r, apierror.Unauthenticated, err)
		case errors.Is(err, identity.ErrUnavailable):
			writeFault(w, r, apierror.ServiceUnavailable, err)
		default:
			writeFault(w, r, apierror.InternalError, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) profile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	resourcePath := strings.TrimPrefix(r.URL.Path, "/api/v1/users/")
	parts := strings.Split(resourcePath, "/")
	if len(parts) != 2 || parts[1] != "profile" {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	targetID, err := uuid.Parse(parts[0])
	if err != nil || targetID == uuid.Nil {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeBearerFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	profile, err := h.service.GetProfile(r.Context(), principal.UserID, targetID)
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrNotFound):
			writeFault(w, r, apierror.NotFound, err)
		case errors.Is(err, identity.ErrUnavailable):
			writeFault(w, r, apierror.ServiceUnavailable, err)
		default:
			writeFault(w, r, apierror.InternalError, err)
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(profileResponse{
		UserID:    profile.ID.String(),
		Email:     profile.Email,
		CreatedAt: profile.CreatedAt.UTC(),
	}); err != nil {
		return
	}
}

func (h *AuthHandler) userResource(w http.ResponseWriter, r *http.Request) {
	resourcePath := strings.TrimPrefix(r.URL.Path, "/api/v1/users/")
	parts := strings.Split(resourcePath, "/")
	switch {
	case len(parts) == 2 && parts[1] == "profile":
		h.profile(w, r)
	case len(parts) == 2 && parts[1] == "preferences":
		h.preferences(w, r, parts[0])
	case len(parts) == 2 && parts[1] == "sessions":
		h.listSessions(w, r, parts[0])
	case len(parts) == 3 && parts[1] == "sessions":
		h.revokeUserSession(w, r, parts[0], parts[2])
	default:
		writeFault(w, r, apierror.NotFound, nil)
	}
}

func (h *AuthHandler) preferences(w http.ResponseWriter, r *http.Request, rawUserID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	targetID, err := uuid.Parse(rawUserID)
	if err != nil || targetID == uuid.Nil {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeBearerFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	var preferences identity.Preferences
	if r.Method == http.MethodGet {
		preferences, err = h.service.GetPreferences(r.Context(), principal.UserID, targetID)
	} else {
		var request preferencesRequest
		if err := decodeJSON(w, r, &request); err != nil {
			writeDecodeError(w, r, err)
			return
		}
		preferences, err = h.service.UpdatePreferences(r.Context(), principal.UserID, targetID, request.DefaultQuoteCurrency)
	}
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrNotFound):
			writeFault(w, r, apierror.NotFound, err)
		case errors.Is(err, identity.ErrInvalidInput):
			writeFault(w, r, apierror.BadRequest, err)
		case errors.Is(err, identity.ErrUnavailable):
			writeFault(w, r, apierror.ServiceUnavailable, err)
		default:
			writeFault(w, r, apierror.InternalError, err)
		}
		return
	}
	writePreferencesResponse(w, preferences)
}

func (h *AuthHandler) selfPreferences(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if r.URL.RawQuery != "" {
		writeFault(w, r, apierror.BadRequest, errors.New("preferences endpoint does not accept query parameters"))
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeBearerFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	if !h.allow(w, r, "preferences-user", principal.UserID.String(), 60, time.Minute) {
		return
	}
	var preferences identity.Preferences
	var err error
	if r.Method == http.MethodGet {
		preferences, err = h.service.GetPreferences(r.Context(), principal.UserID, principal.UserID)
	} else {
		var request preferenceSettingsRequest
		if err := decodeJSON(w, r, &request); err != nil {
			writeDecodeError(w, r, err)
			return
		}
		if request.CompactMode == nil || request.NotificationsEnabled == nil {
			writeFault(w, r, apierror.BadRequest, identity.ErrInvalidInput)
			return
		}
		preferences, err = h.service.UpdatePreferenceSettings(r.Context(), principal.UserID, identity.PreferenceSettings{
			DefaultQuoteCurrency:  request.DefaultQuoteCurrency,
			Theme:                 request.Theme,
			CompactMode:           *request.CompactMode,
			NotificationsEnabled:  *request.NotificationsEnabled,
			NotificationFrequency: request.NotificationFrequency,
		})
	}
	if err != nil {
		writePreferenceFault(w, r, err)
		return
	}
	writePreferencesResponse(w, preferences)
}

func writePreferenceFault(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, identity.ErrNotFound):
		writeFault(w, r, apierror.NotFound, err)
	case errors.Is(err, identity.ErrInvalidInput):
		writeFault(w, r, apierror.BadRequest, err)
	case errors.Is(err, identity.ErrUnavailable):
		writeFault(w, r, apierror.ServiceUnavailable, err)
	default:
		writeFault(w, r, apierror.InternalError, err)
	}
}

func writePreferencesResponse(w http.ResponseWriter, preferences identity.Preferences) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(preferencesResponse{
		UserID:                preferences.UserID.String(),
		DefaultQuoteCurrency:  preferences.DefaultQuoteCurrency,
		Theme:                 preferences.Theme,
		CompactMode:           preferences.CompactMode,
		NotificationsEnabled:  preferences.NotificationsEnabled,
		NotificationFrequency: preferences.NotificationFrequency,
		UpdatedAt:             preferences.UpdatedAt.UTC(),
	}); err != nil {
		return
	}
}

func (h *AuthHandler) listSessions(w http.ResponseWriter, r *http.Request, rawUserID string) {
	if r.Method != http.MethodGet {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	targetID, err := uuid.Parse(rawUserID)
	if err != nil || targetID == uuid.Nil {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	limit, offset, err := sessionPagination(r)
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeBearerFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	page, err := h.service.ListSessions(r.Context(), principal.UserID, targetID, limit, offset)
	if err != nil {
		switch {
		case errors.Is(err, identity.ErrNotFound):
			writeFault(w, r, apierror.NotFound, err)
		case errors.Is(err, identity.ErrInvalidInput):
			writeFault(w, r, apierror.BadRequest, err)
		case errors.Is(err, identity.ErrUnavailable):
			writeFault(w, r, apierror.ServiceUnavailable, err)
		default:
			writeFault(w, r, apierror.InternalError, err)
		}
		return
	}
	response := sessionPageResponse{
		Sessions: make([]sessionResponse, 0, len(page.Sessions)),
		Limit:    page.Limit,
		Offset:   page.Offset,
		HasMore:  page.HasMore,
	}
	for _, session := range page.Sessions {
		response.Sessions = append(response.Sessions, sessionResponse{
			SessionID:  session.ID.String(),
			CreatedAt:  session.CreatedAt.UTC(),
			LastUsedAt: session.LastUsedAt.UTC(),
			ExpiresAt:  session.ExpiresAt.UTC(),
			Current:    session.ID == principal.SessionID,
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(response); err != nil {
		return
	}
}

func (h *AuthHandler) revokeUserSession(w http.ResponseWriter, r *http.Request, rawUserID, rawSessionID string) {
	if r.Method != http.MethodDelete {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	targetID, userErr := uuid.Parse(rawUserID)
	sessionID, sessionErr := uuid.Parse(rawSessionID)
	if userErr != nil || sessionErr != nil || targetID == uuid.Nil || sessionID == uuid.Nil {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeBearerFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	if err := h.service.RevokeUserSession(r.Context(), principal.UserID, targetID, sessionID); err != nil {
		switch {
		case errors.Is(err, identity.ErrNotFound):
			writeFault(w, r, apierror.NotFound, err)
		case errors.Is(err, identity.ErrUnavailable):
			writeFault(w, r, apierror.ServiceUnavailable, err)
		default:
			writeFault(w, r, apierror.InternalError, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func sessionPagination(r *http.Request) (int, int, error) {
	limit := identity.DefaultSessionPageSize
	offset := 0
	query := r.URL.Query()
	if values, ok := query["limit"]; ok {
		if len(values) != 1 {
			return 0, 0, identity.ErrInvalidInput
		}
		parsed, err := strconv.Atoi(values[0])
		if err != nil {
			return 0, 0, identity.ErrInvalidInput
		}
		limit = parsed
	}
	if values, ok := query["offset"]; ok {
		if len(values) != 1 {
			return 0, 0, identity.ErrInvalidInput
		}
		parsed, err := strconv.Atoi(values[0])
		if err != nil {
			return 0, 0, identity.ErrInvalidInput
		}
		offset = parsed
	}
	if limit < 1 || limit > identity.MaximumSessionPageSize || offset < 0 || offset > identity.MaximumSessionOffset {
		return 0, 0, identity.ErrInvalidInput
	}
	return limit, offset, nil
}

func (h *AuthHandler) RequireAuthentication(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r)
		if !ok {
			writeBearerFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
			return
		}
		if h.service == nil {
			writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
			return
		}
		claims, err := h.service.ValidateAccess(r.Context(), token)
		if err != nil {
			if errors.Is(err, identity.ErrInvalidToken) {
				writeBearerFault(w, r, apierror.Unauthenticated, err)
			} else if errors.Is(err, identity.ErrUnavailable) {
				writeFault(w, r, apierror.ServiceUnavailable, err)
			} else {
				writeFault(w, r, apierror.InternalError, err)
			}
			return
		}
		ctx := context.WithValue(r.Context(), principalContextKey{}, claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func PrincipalFromContext(ctx context.Context) (identity.AccessClaims, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(identity.AccessClaims)
	return principal, ok
}

func (h *AuthHandler) allow(w http.ResponseWriter, r *http.Request, purpose, subject string, limit int64, window time.Duration) bool {
	if h.limiter == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return false
	}
	allowed, err := h.limiter.Allow(r.Context(), rateLimitKey(purpose, subject), limit, window)
	if err != nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return false
	}
	if !allowed {
		writeFault(w, r, apierror.RateLimited, nil)
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errors.New("request content type must be application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maximumRequestBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("request body must contain one JSON value")
		}
		return err
	}
	return nil
}

func writeDecodeError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeFault(w, r, apierror.PayloadTooLarge, err)
		return
	}
	writeFault(w, r, apierror.BadRequest, err)
}

func writeTokenResponse(w http.ResponseWriter, r *http.Request, status int, pair identity.TokenPair) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	response := tokenResponse{
		UserID:       pair.UserID.String(),
		Email:        pair.Email,
		TokenType:    "Bearer",
		AccessToken:  pair.AccessToken,
		ExpiresIn:    pair.ExpiresIn,
		RefreshToken: pair.RefreshToken,
	}
	if err := json.NewEncoder(w).Encode(response); err != nil {
		return
	}
}

func writeFault(w http.ResponseWriter, r *http.Request, code apierror.Code, cause error) {
	apierror.Write(w, r, apierror.New(code, cause))
}

func writeBearerFault(w http.ResponseWriter, r *http.Request, code apierror.Code, cause error) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="chirypto-api"`)
	writeFault(w, r, code, cause)
}

func bearerToken(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	parts := strings.SplitN(values[0], " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" || strings.ContainsAny(parts[1], " \t\r\n") {
		return "", false
	}
	return parts[1], true
}

func refreshIdempotencyKey(r *http.Request) (uuid.UUID, bool) {
	values := r.Header.Values("Idempotency-Key")
	if len(values) != 1 {
		return uuid.Nil, false
	}
	key, err := uuid.Parse(values[0])
	if err != nil || key.Version() != 4 || key.Variant() != uuid.RFC4122 {
		return uuid.Nil, false
	}
	return key, true
}

func requestPeer(r *http.Request) string {
	peer := r.RemoteAddr
	if host, _, err := net.SplitHostPort(peer); err == nil {
		peer = host
	}
	if len(peer) > 256 {
		peer = peer[:256]
	}
	return peer
}

func rateLimitKey(purpose, subject string) string {
	digest := sha256.Sum256([]byte(subject))
	return "auth:rate:v1:" + purpose + ":" + hex.EncodeToString(digest[:])
}
