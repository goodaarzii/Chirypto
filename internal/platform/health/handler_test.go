package health

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
)

func TestLivenessDoesNotDependOnReadinessChecks(t *testing.T) {
	handler := NewHandler(testLogger(io.Discard), Check{
		Name: "database",
		Run: func(context.Context) error {
			t.Fatal("liveness must not call dependency checks")
			return nil
		},
	})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health/live", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	if response.Body.String() != `{"status":"ok"}` {
		t.Errorf("body = %q, want liveness status", response.Body.String())
	}
}

func TestStartupProbeReportsStarted(t *testing.T) {
	handler := NewHandler(testLogger(io.Discard))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health/startup", nil))
	if response.Code != http.StatusOK || response.Body.String() != `{"status":"started"}` {
		t.Fatalf("startup response = %d %q", response.Code, response.Body.String())
	}
}

func TestReadinessFailureLogIncludesRequestID(t *testing.T) {
	var logs bytes.Buffer
	logger := testLogger(&logs)
	inner := NewHandler(logger, Check{
		Name: "database",
		Run: func(context.Context) error {
			return errors.New("private connection detail")
		},
	})
	handler := httpmiddleware.Middleware(logger, inner)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	requestID := response.Header().Get("X-Request-ID")
	if requestID == "" || !strings.Contains(logs.String(), requestID) {
		t.Errorf("readiness log does not include request ID %q: %s", requestID, logs.String())
	}
	if strings.Contains(logs.String(), "private connection detail") {
		t.Errorf("readiness log exposed dependency details: %s", logs.String())
	}
}

func TestReadinessRequiresPassingDependencyChecks(t *testing.T) {
	tests := []struct {
		name       string
		checks     []Check
		wantStatus int
		wantBody   string
	}{
		{
			name:       "no dependency checks",
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   `{"status":"not_ready"}`,
		},
		{
			name: "dependency available",
			checks: []Check{{Name: "database", Run: func(context.Context) error {
				return nil
			}}},
			wantStatus: http.StatusOK,
			wantBody:   `{"status":"ready"}`,
		},
		{
			name: "dependency unavailable",
			checks: []Check{{Name: "database", Run: func(context.Context) error {
				return errors.New("sensitive connection details")
			}}},
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   `{"status":"not_ready"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			handler := NewHandler(testLogger(&logs), tt.checks...)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
			if response.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", response.Code, tt.wantStatus)
			}
			if response.Body.String() != tt.wantBody {
				t.Errorf("body = %q, want %q", response.Body.String(), tt.wantBody)
			}
			if strings.Contains(response.Body.String(), "sensitive") || strings.Contains(logs.String(), "sensitive") {
				t.Error("dependency error details must not be exposed")
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", response.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestReadinessCheckUsesRequestDeadline(t *testing.T) {
	handler := NewHandler(testLogger(io.Discard), Check{
		Name: "database",
		Run: func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatal("readiness check context has no deadline")
			}
			if deadline.IsZero() {
				t.Fatal("readiness check deadline is zero")
			}
			return nil
		},
	})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
}

func TestReadinessRejectsCanceledCheckContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	handler := NewHandler(testLogger(io.Discard), Check{
		Name: "database",
		Run: func(context.Context) error {
			return nil
		},
	})
	request := httptest.NewRequest(http.MethodGet, "/health/ready", nil).WithContext(ctx)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
}

func testLogger(output io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(output, nil))
}
