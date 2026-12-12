package apierror

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
)

type Code string

const (
	BadRequest         Code = "BAD_REQUEST"
	Unauthenticated    Code = "UNAUTHENTICATED"
	Forbidden          Code = "FORBIDDEN"
	NotFound           Code = "NOT_FOUND"
	Conflict           Code = "CONFLICT"
	RateLimited        Code = "RATE_LIMITED"
	MethodNotAllowed   Code = "METHOD_NOT_ALLOWED"
	ServiceUnavailable Code = "SERVICE_UNAVAILABLE"
	PayloadTooLarge    Code = "PAYLOAD_TOO_LARGE"
	InternalError      Code = "INTERNAL_ERROR"
)

type fault struct {
	code  Code
	cause error
}

func (f *fault) Error() string {
	return "request failed with " + string(f.code)
}

func (f *fault) Unwrap() error {
	return f.cause
}

func New(code Code, cause error) error {
	if _, _, ok := publicDetails(code); !ok {
		code = InternalError
	}
	return &fault{code: code, cause: cause}
}

type errorEnvelope struct {
	Error publicError `json:"error"`
}

type publicError struct {
	Code      Code   `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func Write(w http.ResponseWriter, r *http.Request, err error) {
	var requestFault *fault
	if !errors.As(err, &requestFault) {
		requestFault = &fault{code: InternalError}
	}
	status, message, ok := publicDetails(requestFault.code)
	if !ok {
		requestFault.code = InternalError
		status, message, _ = publicDetails(InternalError)
	}
	ids, ok := httpmiddleware.IDsFromContext(r.Context())
	if !ok || ids.Request == "" {
		ids.Request = "unknown"
	}
	body, marshalErr := json.Marshal(errorEnvelope{Error: publicError{
		Code:      requestFault.code,
		Message:   message,
		RequestID: ids.Request,
	}})
	if marshalErr != nil {
		slog.ErrorContext(r.Context(), "could not encode API error response")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if _, writeErr := w.Write(append(body, '\n')); writeErr != nil {
		slog.WarnContext(r.Context(), "could not write API error response")
	}
}

func publicDetails(code Code) (status int, message string, ok bool) {
	switch code {
	case BadRequest:
		return http.StatusBadRequest, "invalid request", true
	case Unauthenticated:
		return http.StatusUnauthorized, "authentication required", true
	case Forbidden:
		return http.StatusForbidden, "operation not permitted", true
	case NotFound:
		return http.StatusNotFound, "resource not found", true
	case Conflict:
		return http.StatusConflict, "request conflicts with current state", true
	case RateLimited:
		return http.StatusTooManyRequests, "too many requests", true
	case MethodNotAllowed:
		return http.StatusMethodNotAllowed, "method not allowed", true
	case ServiceUnavailable:
		return http.StatusServiceUnavailable, "service temporarily unavailable", true
	case PayloadTooLarge:
		return http.StatusRequestEntityTooLarge, "request body is too large", true
	case InternalError:
		return http.StatusInternalServerError, "internal server error", true
	default:
		return 0, "", false
	}
}
