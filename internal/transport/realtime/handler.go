package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/goodaarzii/Chirypto/internal/platform/authjwt"
)

const (
	maxClientMessageBytes = 64 << 10
	maxRequestIDLength    = 128
	websocketWriteTimeout = 5 * time.Second
)

type pingMessage struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
}

type pongMessage struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id"`
}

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

		connection.SetReadLimit(maxClientMessageBytes)
		connectionContext, cancel := context.WithDeadline(ctx, verified.ExpiresAt)
		defer cancel()
		for {
			messageType, payload, err := connection.Read(connectionContext)
			if err != nil {
				return
			}
			requestID, ok := decodePing(payload)
			if messageType != websocket.MessageText || !ok {
				_ = connection.Close(websocket.StatusPolicyViolation, "invalid or unsupported message")
				return
			}

			response, err := json.Marshal(pongMessage{Type: "pong", RequestID: requestID})
			if err != nil {
				_ = connection.Close(websocket.StatusInternalError, "failed to encode response")
				return
			}
			writeContext, cancelWrite := context.WithTimeout(connectionContext, websocketWriteTimeout)
			err = connection.Write(writeContext, websocket.MessageText, response)
			cancelWrite()
			if err != nil {
				return
			}
		}
	})
}

func decodePing(payload []byte) (string, bool) {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var message pingMessage
	if err := decoder.Decode(&message); err != nil {
		return "", false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return "", false
	}
	if message.Type != "ping" || utf8.RuneCountInString(message.RequestID) < 1 ||
		utf8.RuneCountInString(message.RequestID) > maxRequestIDLength {
		return "", false
	}
	return message.RequestID, true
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
