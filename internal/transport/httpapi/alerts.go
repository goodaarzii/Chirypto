package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	"github.com/goodaarzii/Chirypto/internal/platform/apierror"
)

const alertRateLimit = 60

type AlertService interface {
	List(context.Context, uuid.UUID, int32, int32) ([]appalert.Rule, int64, error)
	ListTriggerHistory(context.Context, uuid.UUID, uuid.UUID, int32, int32) ([]appalert.TriggerHistoryEntry, int64, error)
	Create(context.Context, uuid.UUID, uuid.UUID, appalert.RuleInput) (appalert.Rule, error)
	Update(context.Context, uuid.UUID, uuid.UUID, appalert.RuleInput) (appalert.Rule, bool, error)
	Delete(context.Context, uuid.UUID, uuid.UUID) (bool, error)
}

type AlertHandler struct {
	service AlertService
	limiter RateLimiter
}

type createAlertRuleRequest struct {
	AssetID         string `json:"asset_id"`
	RuleType        string `json:"rule_type"`
	Threshold       string `json:"threshold"`
	CooldownSeconds *int32 `json:"cooldown_seconds"`
}

type updateAlertRuleRequest struct {
	RuleType        string `json:"rule_type"`
	Threshold       string `json:"threshold"`
	CooldownSeconds *int32 `json:"cooldown_seconds"`
}

type alertRulePageResponse struct {
	Alerts     []alertRuleResponse `json:"alerts"`
	TotalCount int64               `json:"total_count"`
	Limit      int32               `json:"limit"`
	Offset     int32               `json:"offset"`
	HasMore    bool                `json:"has_more"`
}

type alertTriggerHistoryPageResponse struct {
	Triggers   []alertTriggerHistoryResponse `json:"triggers"`
	TotalCount int64                         `json:"total_count"`
	Limit      int32                         `json:"limit"`
	Offset     int32                         `json:"offset"`
	HasMore    bool                          `json:"has_more"`
}

type alertRuleResponse struct {
	ID              string    `json:"id"`
	AssetID         string    `json:"asset_id"`
	RuleType        string    `json:"rule_type"`
	Threshold       string    `json:"threshold"`
	QuoteCurrency   string    `json:"quote_currency"`
	CooldownSeconds int32     `json:"cooldown_seconds"`
	Revision        int64     `json:"revision"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type alertTriggerHistoryResponse struct {
	TriggerID                string     `json:"trigger_id"`
	NotificationID           string     `json:"notification_id"`
	AlertRuleID              string     `json:"alert_rule_id"`
	AssetID                  string     `json:"asset_id"`
	RuleType                 string     `json:"rule_type"`
	RuleRevision             int64      `json:"rule_revision"`
	QuoteCurrency            string     `json:"quote_currency"`
	ProviderID               string     `json:"provider_id"`
	QuoteEventID             string     `json:"quote_event_id"`
	Threshold                string     `json:"threshold"`
	Price                    string     `json:"price"`
	PercentChange            string     `json:"percent_change,omitempty"`
	ReferenceClose           string     `json:"reference_close,omitempty"`
	ReferenceCloseTime       *time.Time `json:"reference_close_time,omitempty"`
	ReferenceProviderAssetID string     `json:"reference_provider_asset_id,omitempty"`
	TriggeredAt              time.Time  `json:"triggered_at"`
	DetectedAt               time.Time  `json:"detected_at"`
	NotificationStatus       string     `json:"notification_status"`
	NotificationRevision     int64      `json:"notification_revision"`
	DeliveryAttempts         int32      `json:"delivery_attempts"`
	LastAttemptAt            *time.Time `json:"last_attempt_at,omitempty"`
	LastErrorCode            string     `json:"last_error_code,omitempty"`
}

func NewAlertHandler(service AlertService, limiter RateLimiter) *AlertHandler {
	return &AlertHandler{service: service, limiter: limiter}
}

func (h *AlertHandler) RegisterRoutes(mux *http.ServeMux, auth *AuthHandler) {
	protect := func(next http.Handler) http.Handler {
		if auth == nil {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeFault(w, r, apierror.ServiceUnavailable, appalert.ErrUnavailable)
			})
		}
		return auth.RequireAuthentication(next)
	}
	mux.Handle("/api/v1/me/alerts", protect(http.HandlerFunc(h.collection)))
	mux.Handle("/api/v1/me/alerts/", protect(http.HandlerFunc(h.resource)))
}

func (h *AlertHandler) collection(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeFault(w, r, apierror.Unauthenticated, nil)
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, appalert.ErrUnavailable)
		return
	}
	if !h.allow(w, r, principal.UserID) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		limit, offset, err := alertPageParameters(r.URL.RawQuery)
		if err != nil {
			writeFault(w, r, apierror.BadRequest, err)
			return
		}
		rules, total, err := h.service.List(r.Context(), principal.UserID, limit, offset)
		if err != nil {
			writeAlertFault(w, r, err)
			return
		}
		response := alertRulePageResponse{
			Alerts: make([]alertRuleResponse, 0, len(rules)), TotalCount: total,
			Limit: limit, Offset: offset, HasMore: int64(offset)+int64(len(rules)) < total,
		}
		for _, rule := range rules {
			response.Alerts = append(response.Alerts, alertRuleResponseFrom(rule))
		}
		writeAlertJSON(w, r, http.StatusOK, response)
	case http.MethodPost:
		if r.URL.RawQuery != "" {
			writeFault(w, r, apierror.BadRequest, errors.New("alert collection does not accept query parameters for this method"))
			return
		}
		idempotencyKey, ok := alertCreateIdempotencyKey(r)
		if !ok {
			writeFault(w, r, apierror.BadRequest, errors.New("Idempotency-Key must be a UUIDv4"))
			return
		}
		var request createAlertRuleRequest
		if err := decodeJSON(w, r, &request); err != nil {
			writeDecodeError(w, r, err)
			return
		}
		assetID, err := uuid.Parse(request.AssetID)
		if err != nil || assetID == uuid.Nil {
			writeFault(w, r, apierror.BadRequest, appalert.ErrInvalidInput)
			return
		}
		cooldownSeconds := int32(0)
		if request.CooldownSeconds != nil {
			cooldownSeconds = *request.CooldownSeconds
		}
		created, err := h.service.Create(r.Context(), principal.UserID, idempotencyKey, appalert.RuleInput{
			AssetID: assetID, Type: appalert.RuleType(request.RuleType), Threshold: request.Threshold,
			CooldownSeconds: cooldownSeconds,
		})
		if err != nil {
			writeAlertFault(w, r, err)
			return
		}
		writeAlertJSON(w, r, http.StatusCreated, alertRuleResponseFrom(created))
	default:
		writeFault(w, r, apierror.MethodNotAllowed, nil)
	}
}

func (h *AlertHandler) resource(w http.ResponseWriter, r *http.Request) {
	principal, ok := PrincipalFromContext(r.Context())
	if !ok {
		writeFault(w, r, apierror.Unauthenticated, nil)
		return
	}
	if h.service == nil {
		writeFault(w, r, apierror.ServiceUnavailable, appalert.ErrUnavailable)
		return
	}
	if !h.allow(w, r, principal.UserID) {
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/me/alerts/"), "/")
	if len(parts) == 2 && parts[1] == "triggers" && parts[0] != "" {
		if r.Method != http.MethodGet {
			writeFault(w, r, apierror.MethodNotAllowed, nil)
			return
		}
		limit, offset, err := alertPageParameters(r.URL.RawQuery)
		if err != nil {
			writeFault(w, r, apierror.BadRequest, err)
			return
		}
		ruleID, err := uuid.Parse(parts[0])
		if err != nil || ruleID == uuid.Nil {
			writeFault(w, r, apierror.NotFound, nil)
			return
		}
		entries, total, err := h.service.ListTriggerHistory(r.Context(), principal.UserID, ruleID, limit, offset)
		if err != nil {
			writeAlertFault(w, r, err)
			return
		}
		response := alertTriggerHistoryPageResponse{
			Triggers: make([]alertTriggerHistoryResponse, 0, len(entries)), TotalCount: total,
			Limit: limit, Offset: offset, HasMore: int64(offset)+int64(len(entries)) < total,
		}
		for _, entry := range entries {
			response.Triggers = append(response.Triggers, alertTriggerHistoryResponseFrom(entry))
		}
		writeAlertJSON(w, r, http.StatusOK, response)
		return
	}
	if r.URL.RawQuery != "" {
		writeFault(w, r, apierror.BadRequest, errors.New("alert resource does not accept query parameters"))
		return
	}
	if len(parts) != 1 || parts[0] == "" {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	ruleID, err := uuid.Parse(parts[0])
	if err != nil || ruleID == uuid.Nil {
		writeFault(w, r, apierror.NotFound, nil)
		return
	}
	switch r.Method {
	case http.MethodGet:
		rules, _, err := h.service.List(r.Context(), principal.UserID, appalert.MaximumPageSize, 0)
		if err != nil {
			writeAlertFault(w, r, err)
			return
		}
		for _, rule := range rules {
			if rule.ID == ruleID {
				writeAlertJSON(w, r, http.StatusOK, alertRuleResponseFrom(rule))
				return
			}
		}
		writeAlertFault(w, r, appalert.ErrNotFound)
	case http.MethodPatch:
		var request updateAlertRuleRequest
		if err := decodeJSON(w, r, &request); err != nil {
			writeDecodeError(w, r, err)
			return
		}
		if request.CooldownSeconds == nil {
			writeFault(w, r, apierror.BadRequest, appalert.ErrInvalidInput)
			return
		}
		updated, _, err := h.service.Update(r.Context(), principal.UserID, ruleID, appalert.RuleInput{
			Type: appalert.RuleType(request.RuleType), Threshold: request.Threshold, CooldownSeconds: *request.CooldownSeconds,
		})
		if err != nil {
			writeAlertFault(w, r, err)
			return
		}
		writeAlertJSON(w, r, http.StatusOK, alertRuleResponseFrom(updated))
	case http.MethodDelete:
		deleted, err := h.service.Delete(r.Context(), principal.UserID, ruleID)
		if err != nil {
			writeAlertFault(w, r, err)
			return
		}
		if !deleted {
			writeAlertFault(w, r, appalert.ErrNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeFault(w, r, apierror.MethodNotAllowed, nil)
	}
}

func (h *AlertHandler) allow(w http.ResponseWriter, r *http.Request, ownerID uuid.UUID) bool {
	if h.limiter == nil {
		writeFault(w, r, apierror.ServiceUnavailable, appalert.ErrUnavailable)
		return false
	}
	allowed, err := h.limiter.Allow(r.Context(), rateLimitKey("alert-user", ownerID.String()), alertRateLimit, time.Minute)
	if err != nil {
		writeFault(w, r, apierror.ServiceUnavailable, appalert.ErrUnavailable)
		return false
	}
	if !allowed {
		writeFault(w, r, apierror.RateLimited, nil)
		return false
	}
	return true
}

func alertPageParameters(rawQuery string) (int32, int32, error) {
	limit, offset := int64(appalert.DefaultPageSize), int64(0)
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return 0, 0, errors.New("alert pagination query is invalid")
	}
	for key, entries := range values {
		if (key != "limit" && key != "offset") || len(entries) != 1 {
			return 0, 0, errors.New("alert pagination query is invalid")
		}
		value, err := strconv.ParseInt(entries[0], 10, 32)
		if err != nil {
			return 0, 0, errors.New("alert pagination query is invalid")
		}
		switch key {
		case "limit":
			limit = value
		case "offset":
			offset = value
		}
	}
	if limit < 1 || limit > appalert.MaximumPageSize || offset < 0 || offset > appalert.MaximumPageOffset {
		return 0, 0, errors.New("alert pagination query is outside supported bounds")
	}
	return int32(limit), int32(offset), nil
}

func alertCreateIdempotencyKey(r *http.Request) (uuid.UUID, bool) {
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

func writeAlertFault(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, appalert.ErrNotFound), errors.Is(err, appalert.ErrAssetNotFound):
		writeFault(w, r, apierror.NotFound, err)
	case errors.Is(err, appalert.ErrInvalidInput):
		writeFault(w, r, apierror.BadRequest, err)
	case errors.Is(err, appalert.ErrLimitReached):
		writeFault(w, r, apierror.Conflict, err)
	case errors.Is(err, appalert.ErrIdempotencyConflict):
		writeFault(w, r, apierror.Conflict, err)
	case errors.Is(err, appalert.ErrUnavailable):
		writeFault(w, r, apierror.ServiceUnavailable, err)
	default:
		writeFault(w, r, apierror.InternalError, err)
	}
}

func alertRuleResponseFrom(rule appalert.Rule) alertRuleResponse {
	return alertRuleResponse{
		ID: rule.ID.String(), AssetID: rule.AssetID.String(), RuleType: string(rule.Type), Threshold: rule.Threshold,
		QuoteCurrency: rule.QuoteCurrency, CooldownSeconds: rule.CooldownSeconds, Revision: rule.Revision,
		CreatedAt: rule.CreatedAt.UTC(), UpdatedAt: rule.UpdatedAt.UTC(),
	}
}

func alertTriggerHistoryResponseFrom(entry appalert.TriggerHistoryEntry) alertTriggerHistoryResponse {
	trigger, notification := entry.Trigger, entry.Notification
	return alertTriggerHistoryResponse{
		TriggerID: trigger.ID.String(), NotificationID: notification.ID.String(), AlertRuleID: trigger.AlertRuleID.String(),
		AssetID: trigger.AssetID.String(), RuleType: string(trigger.RuleType), RuleRevision: trigger.RuleRevision,
		QuoteCurrency: trigger.QuoteCurrency, ProviderID: trigger.ProviderID, QuoteEventID: trigger.QuoteEventID.String(),
		Threshold: trigger.Threshold, Price: trigger.Price, PercentChange: trigger.PercentChange,
		ReferenceClose: trigger.ReferenceClose, ReferenceCloseTime: trigger.ReferenceCloseTime,
		ReferenceProviderAssetID: trigger.ReferenceProviderAssetID, TriggeredAt: trigger.TriggeredAt.UTC(), DetectedAt: trigger.DetectedAt.UTC(),
		NotificationStatus: string(notification.Status), NotificationRevision: notification.Revision,
		DeliveryAttempts: notification.Attempts, LastAttemptAt: notification.LastAttemptAt, LastErrorCode: notification.LastErrorCode,
	}
}

func writeAlertJSON(w http.ResponseWriter, r *http.Request, status int, response any) {
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(response); err != nil {
		writeFault(w, r, apierror.InternalError, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(body.Bytes()); err != nil {
		slog.WarnContext(r.Context(), "could not write alert response")
	}
}
