package httpserver

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestNewSetsProtectiveTimeouts(t *testing.T) {
	server := New(http.NotFoundHandler())
	if server.ReadHeaderTimeout <= 0 || server.ReadTimeout <= 0 || server.WriteTimeout <= 0 || server.IdleTimeout <= 0 {
		t.Fatalf("server timeouts must all be positive: %+v", server)
	}
	if server.MaxHeaderBytes <= 0 {
		t.Errorf("MaxHeaderBytes = %d, want a positive limit", server.MaxHeaderBytes)
	}
}

func TestNewWebSocketAllowsLongLivedConnections(t *testing.T) {
	server := NewWebSocket(http.NotFoundHandler())
	if server.ReadTimeout != 0 || server.WriteTimeout != 0 {
		t.Fatalf("WebSocket server read/write timeouts = %s/%s, want zero for upgraded connections", server.ReadTimeout, server.WriteTimeout)
	}
	if server.ReadHeaderTimeout <= 0 || server.IdleTimeout <= 0 || server.MaxHeaderBytes <= 0 {
		t.Fatalf("WebSocket server must retain protective header/idle limits: %+v", server)
	}
}

func TestServeGracefullyShutsDownAfterContextCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	server := New(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	serveResult := make(chan error, 1)
	go func() {
		serveResult <- Serve(ctx, listener, server, testLogger())
	}()

	responseResult := make(chan error, 1)
	go func() {
		response, requestErr := http.Get("http://" + listener.Addr().String())
		if requestErr != nil {
			responseResult <- requestErr
			return
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusNoContent {
			responseResult <- &statusError{status: response.StatusCode}
			return
		}
		responseResult <- nil
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("request did not reach the handler")
	}
	cancel()
	close(release)

	select {
	case err := <-serveResult:
		if err != nil {
			t.Fatalf("serve after shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not stop after cancellation")
	}
	select {
	case err := <-responseResult:
		if err != nil {
			t.Fatalf("complete in-flight request: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight request did not complete")
	}
}

func TestServeReturnsUnexpectedListenerError(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	if err := Serve(context.Background(), listener, New(http.NotFoundHandler()), testLogger()); err == nil {
		t.Fatal("Serve returned nil for a closed listener")
	}
}

type statusError struct {
	status int
}

func (e *statusError) Error() string {
	return "unexpected HTTP status " + http.StatusText(e.status)
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
