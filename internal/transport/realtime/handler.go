package realtime

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/goodaarzii/Chirypto/internal/platform/authjwt"
)

func NewHandler(ctx context.Context, verifier *authjwt.Verifier) http.Handler {
	if ctx == nil {
		ctx = context.Background()
	}
	if verifier == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "realtime authentication is not configured", http.StatusServiceUnavailable)
		})
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			http.Error(w, "query parameters are not supported", http.StatusBadRequest)
			return
		}
		if len(r.Header.Values("Origin")) > 0 {
			http.Error(w, "origin is not allowed", http.StatusForbidden)
			return
		}
		rawToken, ok := bearerToken(r)
		if !ok {
			writeUnauthorized(w)
			return
		}
		verified, err := verifier.Verify(rawToken, time.Now().UTC())
		if err != nil || !verified.ExpiresAt.After(time.Now().UTC()) {
			writeUnauthorized(w)
			return
		}

		connection, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}

		connectionContext, cancel := context.WithDeadline(ctx, verified.ExpiresAt)
		defer cancel()
		if _, _, err := connection.Read(connectionContext); err != nil {
			return
		}
		if err := connection.Close(websocket.StatusPolicyViolation, "message handling is not enabled"); err != nil {
			return
		}
	})
}

func bearerToken(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	parts := strings.Fields(values[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || len(parts[1]) > 4096 {
		return "", false
	}
	return parts[1], true
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="realtime"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}
