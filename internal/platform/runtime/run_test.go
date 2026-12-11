package runtime

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/goodaarzii/Chirypto/internal/platform/config"
)

func TestRunServesHealthAndStopsOnCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve local address: %v", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release local address: %v", err)
	}
	t.Setenv("CHIRYPTO_ENVIRONMENT", "test")
	t.Setenv("CHIRYPTO_API_HTTP_ADDR", address)
	t.Setenv("CHIRYPTO_LOG_LEVEL", "error")
	t.Setenv("CHIRYPTO_API_DATABASE_URL", "")
	t.Setenv("CHIRYPTO_REDIS_URL", "")
	t.Setenv("CHIRYPTO_NATS_URL", "")
	t.Setenv("CHIRYPTO_APP_DB_PASSWORD", "")
	t.Setenv("CHIRYPTO_REDIS_PASSWORD", "")
	t.Setenv("CHIRYPTO_NATS_USER", "")
	t.Setenv("CHIRYPTO_NATS_PASSWORD", "")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runResult := make(chan error, 1)
	go func() {
		runResult <- Run(ctx, config.API)
	}()
	client := &http.Client{Timeout: 500 * time.Millisecond}
	baseURL := "http://" + address

	var liveResponse *http.Response
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		request, requestErr := http.NewRequest(http.MethodGet, baseURL+"/health/live", nil)
		if requestErr != nil {
			t.Fatalf("create liveness request: %v", requestErr)
		}
		request.Header.Set("X-Correlation-ID", "integration-test")
		liveResponse, err = client.Do(request)
		if err == nil {
			break
		}
		select {
		case runErr := <-runResult:
			t.Fatalf("runtime stopped before serving: %v", runErr)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if liveResponse == nil {
		t.Fatal("runtime did not start listening before deadline")
	}
	if liveResponse.StatusCode != http.StatusOK {
		liveResponse.Body.Close()
		t.Fatalf("liveness status = %d, want %d", liveResponse.StatusCode, http.StatusOK)
	}
	if liveResponse.Header.Get("X-Correlation-ID") != "integration-test" || liveResponse.Header.Get("X-Request-ID") == "" {
		liveResponse.Body.Close()
		t.Errorf("missing or incorrect request identifiers: %+v", liveResponse.Header)
	}
	if _, err := io.Copy(io.Discard, liveResponse.Body); err != nil {
		t.Errorf("read liveness response: %v", err)
	}
	if err := liveResponse.Body.Close(); err != nil {
		t.Errorf("close liveness response: %v", err)
	}

	startupResponse, err := client.Get(baseURL + "/health/startup")
	if err != nil {
		t.Fatalf("request startup: %v", err)
	}
	if startupResponse.StatusCode != http.StatusOK {
		t.Errorf("startup status = %d, want %d", startupResponse.StatusCode, http.StatusOK)
	}
	if err := startupResponse.Body.Close(); err != nil {
		t.Errorf("close startup response: %v", err)
	}

	readyResponse, err := client.Get(baseURL + "/health/ready")
	if err != nil {
		t.Fatalf("request readiness: %v", err)
	}
	if readyResponse.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("readiness status = %d, want %d without configured dependency checks", readyResponse.StatusCode, http.StatusServiceUnavailable)
	}
	if _, err := io.Copy(io.Discard, readyResponse.Body); err != nil {
		t.Errorf("read readiness response: %v", err)
	}
	if err := readyResponse.Body.Close(); err != nil {
		t.Errorf("close readiness response: %v", err)
	}

	client.CloseIdleConnections()
	cancel()
	select {
	case err := <-runResult:
		if err != nil {
			t.Fatalf("runtime shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runtime did not stop after context cancellation")
	}
}
