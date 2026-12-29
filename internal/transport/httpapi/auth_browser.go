package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/goodaarzii/Chirypto/internal/app/identity"
	"github.com/goodaarzii/Chirypto/internal/platform/apierror"
	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
)

const (
	browserRefreshCookieName = "__Host-chirypto_refresh"
	browserCSRFTTL           = 24 * time.Hour
	browserRefreshMaxAge     = 30 * 24 * time.Hour
	browserCSRFHeader        = "X-CSRF-Token"
)

type browserSessionResponse struct {
	UserID      string `json:"user_id"`
	Email       string `json:"email,omitempty"`
	TokenType   string `json:"token_type"`
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
	CSRFToken   string `json:"csrf_token"`
}

type browserCSRFResponse struct {
	CSRFToken string `json:"csrf_token"`
}

func (h *AuthHandler) browserSessionOriginGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin, ok := httpmiddleware.AllowedOrigin(r.Header.Values("Origin"), h.allowedBrowserOrigins)
		if !ok {
			writeFault(w, r, apierror.Forbidden, nil)
			return
		}
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Allow-Methods", http.MethodPost)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-CSRF-Token")
		w.Header().Set("Access-Control-Max-Age", "300")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodOptions {
			if !validBrowserSessionPreflight(r) {
				writeFault(w, r, apierror.Forbidden, nil)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func validBrowserSessionPreflight(r *http.Request) bool {
	method := r.Header.Get("Access-Control-Request-Method")
	if method != http.MethodPost {
		return false
	}
	allowed := map[string]struct{}{
		"authorization": {}, "content-type": {}, "idempotency-key": {}, "x-csrf-token": {},
	}
	for _, header := range strings.Split(r.Header.Get("Access-Control-Request-Headers"), ",") {
		if strings.TrimSpace(header) == "" {
			continue
		}
		if _, ok := allowed[strings.ToLower(strings.TrimSpace(header))]; !ok {
			return false
		}
	}
	return true
}

func (h *AuthHandler) browserRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	var request credentialsRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if !h.allowIP(w, r, "register-ip", 5, time.Hour) {
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	pair, err := h.service.Register(r.Context(), request.Email, request.Password)
	if err != nil {
		writeBrowserRegisterFault(w, r, err)
		return
	}
	h.writeBrowserSession(w, r, http.StatusCreated, pair)
}

func (h *AuthHandler) browserLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	var request credentialsRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	if !h.allowIP(w, r, "login-ip", 30, 15*time.Minute) {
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
		writeBrowserLoginFault(w, r, err)
		return
	}
	h.writeBrowserSession(w, r, http.StatusOK, pair)
}

func (h *AuthHandler) browserRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		writeFault(w, r, apierror.BadRequest, identity.ErrInvalidInput)
		return
	}
	refreshToken, ok := browserRefreshCookie(r)
	if !ok {
		writeFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	if !h.validateBrowserCSRF(w, r, refreshToken) {
		return
	}
	idempotencyKey, ok := refreshIdempotencyKey(r)
	if !ok {
		writeFault(w, r, apierror.BadRequest, identity.ErrInvalidInput)
		return
	}
	if !h.allowIP(w, r, "refresh-ip", 60, time.Minute) {
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	pair, err := h.service.Refresh(r.Context(), refreshToken, idempotencyKey)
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
	h.writeBrowserSession(w, r, http.StatusOK, pair)
}

func (h *AuthHandler) browserLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		writeFault(w, r, apierror.BadRequest, identity.ErrInvalidInput)
		return
	}
	refreshToken, ok := browserRefreshCookie(r)
	if !ok {
		writeFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	if !h.validateBrowserCSRF(w, r, refreshToken) {
		return
	}
	token, ok := bearerToken(r)
	if !ok {
		writeBearerFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	if !h.allowIP(w, r, "logout-ip", 60, time.Minute) {
		return
	}
	if h.service == nil || h.csrfStore == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	if err := h.csrfStore.DeleteBrowserCSRFToken(r.Context(), browserRefreshDigest(refreshToken)); err != nil {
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
	clearBrowserRefreshCookie(w)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (h *AuthHandler) browserCSRF(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		writeFault(w, r, apierror.BadRequest, identity.ErrInvalidInput)
		return
	}
	refreshToken, ok := browserRefreshCookie(r)
	if !ok {
		writeFault(w, r, apierror.Unauthenticated, identity.ErrInvalidToken)
		return
	}
	if !h.allowIP(w, r, "browser-csrf-ip", 60, time.Minute) {
		return
	}
	token, err := newBrowserCSRFToken()
	if err != nil {
		writeFault(w, r, apierror.InternalError, err)
		return
	}
	if h.csrfStore == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	if err := h.csrfStore.StoreBrowserCSRFToken(r.Context(), browserRefreshDigest(refreshToken), token, browserCSRFTTL); err != nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	writeBrowserJSON(w, http.StatusOK, browserCSRFResponse{CSRFToken: token})
}

func (h *AuthHandler) validateBrowserCSRF(w http.ResponseWriter, r *http.Request, refreshToken string) bool {
	values := r.Header.Values(browserCSRFHeader)
	if len(values) != 1 || !validBrowserCSRFToken(values[0]) {
		writeFault(w, r, apierror.Forbidden, nil)
		return false
	}
	if h.csrfStore == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return false
	}
	valid, err := h.csrfStore.ValidateBrowserCSRFToken(r.Context(), browserRefreshDigest(refreshToken), values[0])
	if err != nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return false
	}
	if !valid {
		writeFault(w, r, apierror.Forbidden, nil)
		return false
	}
	return true
}

func (h *AuthHandler) writeBrowserSession(w http.ResponseWriter, r *http.Request, status int, pair identity.TokenPair) {
	if h.csrfStore == nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	token, err := newBrowserCSRFToken()
	if err != nil {
		writeFault(w, r, apierror.InternalError, err)
		return
	}
	if err := h.csrfStore.StoreBrowserCSRFToken(r.Context(), browserRefreshDigest(pair.RefreshToken), token, browserCSRFTTL); err != nil {
		writeFault(w, r, apierror.ServiceUnavailable, identity.ErrUnavailable)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: browserRefreshCookieName, Value: pair.RefreshToken, Path: "/", MaxAge: int(browserRefreshMaxAge.Seconds()),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	writeBrowserJSON(w, status, browserSessionResponse{
		UserID: pair.UserID.String(), Email: pair.Email, TokenType: "Bearer", AccessToken: pair.AccessToken,
		ExpiresIn: pair.ExpiresIn, CSRFToken: token,
	})
}

func writeBrowserJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		return
	}
}

func browserRefreshCookie(r *http.Request) (string, bool) {
	var value string
	count := 0
	for _, cookie := range r.Cookies() {
		if cookie.Name != browserRefreshCookieName {
			continue
		}
		count++
		value = cookie.Value
	}
	if count != 1 || value == "" || len(value) > 256 || strings.ContainsAny(value, " \t\r\n;") {
		return "", false
	}
	return value, true
}

func browserRefreshDigest(refreshToken string) string {
	digest := sha256.Sum256([]byte(refreshToken))
	return hex.EncodeToString(digest[:])
}

func newBrowserCSRFToken() (string, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", errors.New("could not generate browser CSRF token")
	}
	return base64.RawURLEncoding.EncodeToString(token[:]), nil
}

func validBrowserCSRFToken(token string) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(decoded) == 32 && base64.RawURLEncoding.EncodeToString(decoded) == token
}

func clearBrowserRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: browserRefreshCookieName, Value: "", Path: "/", MaxAge: -1,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

func writeBrowserRegisterFault(w http.ResponseWriter, r *http.Request, err error) {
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
}

func writeBrowserLoginFault(w http.ResponseWriter, r *http.Request, err error) {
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
}
