package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestRunSmokeRegistersOnceThenLogsInAndCompletesAuthenticatedWSS(t *testing.T) {
	var registered atomic.Bool
	var logins atomic.Int32
	var registrations atomic.Int32
	var tickets atomic.Int32
	var upgrades atomic.Int32
	var logouts atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/browser/login":
			logins.Add(1)
			if !validSmokeCredentials(t, r, server.URL) {
				http.Error(w, "invalid test request", http.StatusBadRequest)
				return
			}
			if !registered.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"test-access-token"}`)
		case "/api/v1/auth/browser/register":
			registrations.Add(1)
			if !validSmokeCredentials(t, r, server.URL) {
				http.Error(w, "invalid test request", http.StatusBadRequest)
				return
			}
			registered.Store(true)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"access_token":"test-access-token"}`)
		case "/api/v1/me/realtime/ticket":
			tickets.Add(1)
			if r.Header.Get("Authorization") != "Bearer test-access-token" || r.Header.Get("Origin") != server.URL {
				http.Error(w, "invalid ticket request", http.StatusUnauthorized)
				return
			}
			_, _ = fmt.Fprintf(w, `{"ticket":"ticket-%d"}`, tickets.Load())
		case "/ws":
			upgrades.Add(1)
			protocols := strings.Join(r.Header.Values("Sec-WebSocket-Protocol"), ",")
			if r.Header.Get("Origin") != server.URL || !strings.Contains(protocols, "chirypto.v1") || !strings.Contains(protocols, "chirypto-ticket.ticket-") {
				http.Error(w, "invalid websocket request", http.StatusUnauthorized)
				return
			}
			connection, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"chirypto.v1"}})
			if err != nil {
				return
			}
			defer connection.CloseNow()
			_, _, _ = connection.Read(r.Context())
		case "/api/v1/auth/logout":
			logouts.Add(1)
			if r.Header.Get("Authorization") != "Bearer test-access-token" {
				http.Error(w, "invalid logout request", http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	certificatePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := runSmoke(ctx, server.URL, "local-smoke-test-password", certificatePEM)
		cancel()
		if err != nil {
			t.Fatalf("run authenticated WSS smoke check: %v", err)
		}
	}
	if got := logins.Load(); got != 2 {
		t.Fatalf("login attempts = %d, want 2", got)
	}
	if got := registrations.Load(); got != 1 {
		t.Fatalf("registrations = %d, want 1", got)
	}
	if got := tickets.Load(); got != 2 || upgrades.Load() != 2 || logouts.Load() != 2 {
		t.Fatalf("tickets/upgrades/logouts = %d/%d/%d, want 2/2/2", tickets.Load(), upgrades.Load(), logouts.Load())
	}
}

func TestParseLocalBaseURLRejectsRemoteAndInsecureURLs(t *testing.T) {
	for _, value := range []string{"http://localhost:8443", "https://example.com", "https://localhost:8443/path", "https://user@localhost:8443"} {
		t.Run(value, func(t *testing.T) {
			if _, err := parseLocalBaseURL(value); err == nil {
				t.Fatal("parseLocalBaseURL accepted a non-local HTTPS origin")
			}
		})
	}
}

func validSmokeCredentials(t *testing.T, request *http.Request, origin string) bool {
	t.Helper()
	if request.Header.Get("Origin") != origin {
		return false
	}
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
		return false
	}
	return body.Email == smokeEmail && body.Password == "local-smoke-test-password"
}
