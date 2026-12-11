package apierror

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
)

func TestWriteUsesStableErrorContractAndHidesCause(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	response := httptest.NewRecorder()
	handler := httpmiddleware.Middleware(slog.New(slog.NewJSONHandler(io.Discard, nil)), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Write(w, r, New(BadRequest, errors.New("database password=secret")))
	}))
	handler.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
	}
	body := response.Body.String()
	requestID := response.Header().Get("X-Request-ID")
	if len(requestID) != 32 {
		t.Fatalf("request ID header = %q, want a generated 32-character ID", requestID)
	}
	for _, expected := range []string{`"code":"BAD_REQUEST"`, `"message":"invalid request"`, `"request_id":"req-123"`} {
		if expected == `"request_id":"req-123"` {
			expected = `"request_id":"` + requestID + `"`
		}
		if !strings.Contains(body, expected) {
			t.Errorf("response %q does not contain %q", body, expected)
		}
	}
	if strings.Contains(body, "secret") || strings.Contains(body, "database") {
		t.Errorf("response exposed internal error details: %s", body)
	}
}

func TestWriteMapsUnknownErrorsToInternalError(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	response := httptest.NewRecorder()
	Write(response, request, errors.New("sensitive stack details"))
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusInternalServerError)
	}
	if strings.Contains(response.Body.String(), "sensitive") || !strings.Contains(response.Body.String(), `"code":"INTERNAL_ERROR"`) {
		t.Errorf("unexpected error response: %s", response.Body.String())
	}
}

func TestNewRejectsUnknownCodeSafely(t *testing.T) {
	err := New(Code("UNKNOWN"), nil)
	response := httptest.NewRecorder()
	Write(response, httptest.NewRequest(http.MethodGet, "/", nil), err)
	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), `"code":"INTERNAL_ERROR"`) {
		t.Errorf("unknown code did not map to internal error: status=%d body=%s", response.Code, response.Body.String())
	}
}
