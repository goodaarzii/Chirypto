package health

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
	"github.com/goodaarzii/Chirypto/internal/platform/logging"
)

const readinessTimeout = 2 * time.Second

type Check struct {
	Name string
	Run  func(context.Context) error
}

func NewHandler(logger *slog.Logger, checks ...Check) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/startup", func(w http.ResponseWriter, r *http.Request) {
		writeResponse(httpmiddleware.LoggerFromContext(r.Context(), logger), w, http.StatusOK, `{"status":"started"}`)
	})
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		writeResponse(httpmiddleware.LoggerFromContext(r.Context(), logger), w, http.StatusOK, `{"status":"ok"}`)
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		requestLogger := httpmiddleware.LoggerFromContext(r.Context(), logger)
		if len(checks) == 0 {
			writeResponse(requestLogger, w, http.StatusServiceUnavailable, `{"status":"not_ready"}`)
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), readinessTimeout)
		defer cancel()
		for _, check := range checks {
			if check.Name == "" || check.Run == nil {
				requestLogger.WarnContext(ctx, "readiness check is not configured", "dependency", check.Name)
				writeResponse(requestLogger, w, http.StatusServiceUnavailable, `{"status":"not_ready"}`)
				return
			}
			if err := check.Run(ctx); err != nil || ctx.Err() != nil {
				requestLogger.WarnContext(ctx, "dependency readiness check failed", "dependency", check.Name)
				writeResponse(requestLogger, w, http.StatusServiceUnavailable, `{"status":"not_ready"}`)
				return
			}
		}
		writeResponse(requestLogger, w, http.StatusOK, `{"status":"ready"}`)
	})
	return mux
}

func writeResponse(logger *slog.Logger, w http.ResponseWriter, status int, body string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write([]byte(body)); err != nil {
		logger.Warn("could not write health response", "error_category", logging.SafeErrorCategory(err))
	}
}
