package httpmiddleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/trace"
)

const correlationIDHeader = "X-Correlation-ID"
const requestIDHeader = "X-Request-ID"

type idsContextKey struct{}
type loggerContextKey struct{}

type IDs struct {
	Request     string
	Correlation string
}

func Middleware(logger *slog.Logger, next http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID, err := newRequestID()
		if err != nil {
			logger.ErrorContext(r.Context(), "could not generate request ID")
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}

		correlationID := r.Header.Get(correlationIDHeader)
		if !validID(correlationID) {
			correlationID = requestID
		}
		w.Header().Set(requestIDHeader, requestID)
		w.Header().Set(correlationIDHeader, correlationID)

		requestLogger := logger.With("request_id", requestID, "correlation_id", correlationID)
		ctx := context.WithValue(r.Context(), idsContextKey{}, IDs{
			Request:     requestID,
			Correlation: correlationID,
		})
		spanContext := trace.SpanContextFromContext(ctx)
		if spanContext.IsValid() {
			requestLogger = requestLogger.With("trace_id", spanContext.TraceID().String(), "span_id", spanContext.SpanID().String())
		}
		ctx = context.WithValue(ctx, loggerContextKey{}, requestLogger)
		r = r.WithContext(ctx)

		started := time.Now()
		next.ServeHTTP(w, r)
		requestLogger.InfoContext(ctx, "http request completed",
			"method", r.Method,
			"duration_ms", time.Since(started).Milliseconds(),
		)
	})
}

func IDsFromContext(ctx context.Context) (IDs, bool) {
	ids, ok := ctx.Value(idsContextKey{}).(IDs)
	return ids, ok
}

func LoggerFromContext(ctx context.Context, fallback *slog.Logger) *slog.Logger {
	if logger, ok := ctx.Value(loggerContextKey{}).(*slog.Logger); ok {
		return logger
	}
	if fallback != nil {
		return fallback
	}
	return slog.Default()
}

func newRequestID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func validID(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') &&
			(char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') &&
			char != '.' && char != '_' && char != '-' {
			return false
		}
	}
	return true
}
