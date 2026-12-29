package runtime

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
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
	t.Setenv("CHIRYPTO_API_NATS_URL", "")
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

func TestMarketFixtureRouteIsDevelopmentOnly(t *testing.T) {
	for _, test := range []struct {
		environment string
		wantStatus  int
	}{
		{environment: "development", wantStatus: http.StatusOK},
		{environment: "test", wantStatus: http.StatusNotFound},
	} {
		t.Run(test.environment, func(t *testing.T) {
			httpAddress := reserveAddress(t)
			grpcAddress := reserveAddress(t)
			t.Setenv("CHIRYPTO_ENVIRONMENT", test.environment)
			t.Setenv("CHIRYPTO_MARKETDATA_HTTP_ADDR", httpAddress)
			t.Setenv("CHIRYPTO_MARKETDATA_METRICS_ADDR", reserveAddress(t))
			t.Setenv("CHIRYPTO_MARKETDATA_GRPC_ADDR", grpcAddress)
			t.Setenv("CHIRYPTO_MARKETDATA_DATABASE_URL", "")
			t.Setenv("CHIRYPTO_REDIS_URL", "")
			t.Setenv("CHIRYPTO_MARKETDATA_NATS_URL", "")
			t.Setenv("CHIRYPTO_MARKET_DB_PASSWORD", "")
			t.Setenv("CHIRYPTO_REDIS_PASSWORD", "")
			t.Setenv("CHIRYPTO_NATS_USER", "")
			t.Setenv("CHIRYPTO_NATS_PASSWORD", "")
			t.Setenv("CHIRYPTO_LOG_LEVEL", "error")

			ctx, cancel := context.WithCancel(context.Background())
			runResult := make(chan error, 1)
			go func() {
				runResult <- Run(ctx, config.MarketData)
			}()
			client := &http.Client{Timeout: 500 * time.Millisecond}
			baseURL := "http://" + httpAddress + "/dev/marketdata/fixtures"
			var response *http.Response
			var requestErr error
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				response, requestErr = client.Get(baseURL)
				if requestErr == nil {
					break
				}
				select {
				case runErr := <-runResult:
					cancel()
					t.Fatalf("Market Data runtime stopped before serving: %v", runErr)
				default:
				}
				time.Sleep(10 * time.Millisecond)
			}
			if response == nil {
				cancel()
				t.Fatalf("Market Data runtime did not start listening: %v", requestErr)
			}
			body, readErr := io.ReadAll(response.Body)
			if readErr != nil {
				t.Errorf("read fixture route response: %v", readErr)
			}
			if err := response.Body.Close(); err != nil {
				t.Errorf("close fixture route response: %v", err)
			}
			if response.StatusCode != test.wantStatus {
				t.Errorf("fixture route status = %d, want %d", response.StatusCode, test.wantStatus)
			}
			if test.environment == "development" && !strings.Contains(string(body), `"synthetic":true`) {
				t.Errorf("development fixture response does not identify synthetic data: %s", body)
			}
			client.CloseIdleConnections()
			cancel()
			select {
			case err := <-runResult:
				if err != nil {
					t.Errorf("Market Data runtime shutdown: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Market Data runtime did not stop after context cancellation")
			}
		})
	}
}

func TestMarketDataRuntimeServesMetricsEndpoint(t *testing.T) {
	httpAddress := reserveAddress(t)
	metricsAddress := reserveAddress(t)
	grpcAddress := reserveAddress(t)
	t.Setenv("CHIRYPTO_ENVIRONMENT", "test")
	t.Setenv("CHIRYPTO_MARKETDATA_HTTP_ADDR", httpAddress)
	t.Setenv("CHIRYPTO_MARKETDATA_METRICS_ADDR", metricsAddress)
	t.Setenv("CHIRYPTO_MARKETDATA_GRPC_ADDR", grpcAddress)
	t.Setenv("CHIRYPTO_MARKETDATA_DATABASE_URL", "")
	t.Setenv("CHIRYPTO_REDIS_URL", "")
	t.Setenv("CHIRYPTO_MARKETDATA_NATS_URL", "")
	t.Setenv("CHIRYPTO_MARKET_DB_PASSWORD", "")
	t.Setenv("CHIRYPTO_REDIS_PASSWORD", "")
	t.Setenv("CHIRYPTO_NATS_USER", "")
	t.Setenv("CHIRYPTO_NATS_PASSWORD", "")
	t.Setenv("CHIRYPTO_LOG_LEVEL", "error")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runResult := make(chan error, 1)
	go func() {
		runResult <- Run(ctx, config.MarketData)
	}()
	client := &http.Client{Timeout: 500 * time.Millisecond}
	defer client.CloseIdleConnections()
	metricsURL := "http://" + metricsAddress + "/metrics"
	var response *http.Response
	var requestErr error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		response, requestErr = client.Get(metricsURL)
		if requestErr == nil {
			break
		}
		select {
		case runErr := <-runResult:
			t.Fatalf("Market Data runtime stopped before metrics became available: %v", runErr)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if response == nil {
		t.Fatalf("Market Data metrics listener did not start: %v", requestErr)
	}
	body, readErr := io.ReadAll(response.Body)
	if readErr != nil {
		t.Errorf("read metrics response: %v", readErr)
	}
	if err := response.Body.Close(); err != nil {
		t.Errorf("close metrics response: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Errorf("metrics status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	if !strings.Contains(response.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("metrics content type = %q, want Prometheus text format", response.Header.Get("Content-Type"))
	}
	if strings.Contains(string(body), "provider_asset_id") || strings.Contains(string(body), "event_body") {
		t.Errorf("metrics response exposed market payload details: %s", body)
	}

	cancel()
	select {
	case err := <-runResult:
		if err != nil {
			t.Fatalf("Market Data runtime shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Market Data runtime did not stop after cancellation")
	}
}

func TestMarketDataRuntimeStartsWhenDatabaseIsUnavailable(t *testing.T) {
	httpAddress := reserveAddress(t)
	metricsAddress := reserveAddress(t)
	grpcAddress := reserveAddress(t)
	t.Setenv("CHIRYPTO_ENVIRONMENT", "test")
	t.Setenv("CHIRYPTO_MARKETDATA_HTTP_ADDR", httpAddress)
	t.Setenv("CHIRYPTO_MARKETDATA_METRICS_ADDR", metricsAddress)
	t.Setenv("CHIRYPTO_MARKETDATA_GRPC_ADDR", grpcAddress)
	t.Setenv("CHIRYPTO_MARKETDATA_DATABASE_URL", "postgres://market:secret@127.0.0.1:1/market?sslmode=disable")
	t.Setenv("CHIRYPTO_MARKETDATA_POLL_ENABLED", "false")
	t.Setenv("CHIRYPTO_REDIS_URL", "")
	t.Setenv("CHIRYPTO_MARKETDATA_NATS_URL", "")
	t.Setenv("CHIRYPTO_MARKET_DB_PASSWORD", "")
	t.Setenv("CHIRYPTO_REDIS_PASSWORD", "")
	t.Setenv("CHIRYPTO_NATS_USER", "")
	t.Setenv("CHIRYPTO_NATS_PASSWORD", "")
	t.Setenv("CHIRYPTO_LOG_LEVEL", "error")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runResult := make(chan error, 1)
	go func() {
		runResult <- Run(ctx, config.MarketData)
	}()
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	liveURL := "http://" + httpAddress + "/health/live"
	var response *http.Response
	var requestErr error
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		response, requestErr = client.Get(liveURL)
		if requestErr == nil {
			break
		}
		select {
		case runErr := <-runResult:
			t.Fatalf("Market Data runtime stopped before serving health: %v", runErr)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if response == nil {
		t.Fatalf("Market Data runtime did not start with PostgreSQL unavailable: %v", requestErr)
	}
	if response.StatusCode != http.StatusOK {
		t.Errorf("liveness status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	if err := response.Body.Close(); err != nil {
		t.Errorf("close liveness response: %v", err)
	}

	readyResponse, err := client.Get("http://" + httpAddress + "/health/ready")
	if err != nil {
		t.Fatalf("request readiness with PostgreSQL unavailable: %v", err)
	}
	readyBody, readErr := io.ReadAll(readyResponse.Body)
	if readErr != nil {
		t.Errorf("read readiness response: %v", readErr)
	}
	if err := readyResponse.Body.Close(); err != nil {
		t.Errorf("close readiness response: %v", err)
	}
	if readyResponse.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(readyBody), `"status":"not_ready"`) {
		t.Errorf("readiness response = %d %s, want unavailable and not_ready", readyResponse.StatusCode, readyBody)
	}

	client.CloseIdleConnections()
	cancel()
	select {
	case err := <-runResult:
		if err != nil {
			t.Fatalf("Market Data runtime shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Market Data runtime did not stop after cancellation")
	}
}

func TestRealtimeRuntimeServesMetricsOnDedicatedListener(t *testing.T) {
	httpAddress := reserveAddress(t)
	metricsAddress := reserveAddress(t)
	t.Setenv("CHIRYPTO_ENVIRONMENT", "test")
	t.Setenv("CHIRYPTO_REALTIME_HTTP_ADDR", httpAddress)
	t.Setenv("CHIRYPTO_REALTIME_METRICS_ADDR", metricsAddress)
	t.Setenv("CHIRYPTO_MARKETDATA_GRPC_TARGET", "127.0.0.1:1")
	t.Setenv("CHIRYPTO_REDIS_URL", "")
	t.Setenv("CHIRYPTO_REDIS_PASSWORD", "")
	t.Setenv("CHIRYPTO_REALTIME_NATS_URL", "")
	t.Setenv("CHIRYPTO_LOG_LEVEL", "error")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runResult := make(chan error, 1)
	go func() {
		runResult <- Run(ctx, config.Realtime)
	}()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	metricsURL := "http://" + metricsAddress + "/metrics"
	deadline := time.Now().Add(3 * time.Second)
	var response *http.Response
	var requestErr error
	for time.Now().Before(deadline) {
		response, requestErr = client.Get(metricsURL)
		if requestErr == nil {
			break
		}
		select {
		case runErr := <-runResult:
			t.Fatalf("Realtime runtime stopped before serving metrics: %v", runErr)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if response == nil {
		t.Fatalf("Realtime metrics listener did not start: %v", requestErr)
	}
	if response.StatusCode != http.StatusOK {
		t.Errorf("metrics status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	if err := response.Body.Close(); err != nil {
		t.Errorf("close metrics response: %v", err)
	}

	publicResponse, err := client.Get("http://" + httpAddress + "/metrics")
	if err != nil {
		t.Fatalf("request metrics from public listener: %v", err)
	}
	if publicResponse.StatusCode != http.StatusNotFound {
		t.Errorf("public /metrics status = %d, want %d", publicResponse.StatusCode, http.StatusNotFound)
	}
	if err := publicResponse.Body.Close(); err != nil {
		t.Errorf("close public metrics response: %v", err)
	}

	cancel()
	select {
	case err := <-runResult:
		if err != nil {
			t.Fatalf("Realtime runtime shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Realtime runtime did not stop after cancellation")
	}
}

func TestAPIRuntimeAndAlertWorkerServeMetricsOnDedicatedListeners(t *testing.T) {
	for _, service := range []config.Service{config.API, config.AlertWorker} {
		t.Run(string(service), func(t *testing.T) {
			httpAddress := reserveAddress(t)
			metricsAddress := reserveAddress(t)
			t.Setenv("CHIRYPTO_ENVIRONMENT", "test")
			t.Setenv("CHIRYPTO_LOG_LEVEL", "error")
			t.Setenv("CHIRYPTO_REDIS_URL", "")
			t.Setenv("CHIRYPTO_REDIS_PASSWORD", "")
			t.Setenv("CHIRYPTO_MARKETDATA_GRPC_TARGET", "127.0.0.1:1")
			t.Setenv("CHIRYPTO_MARKET_DB_PASSWORD", "")
			t.Setenv("CHIRYPTO_APP_DB_PASSWORD", "")
			t.Setenv("CHIRYPTO_NATS_USER", "")
			t.Setenv("CHIRYPTO_NATS_PASSWORD", "")
			if service == config.API {
				t.Setenv("CHIRYPTO_API_HTTP_ADDR", httpAddress)
				t.Setenv("CHIRYPTO_API_METRICS_ADDR", metricsAddress)
				t.Setenv("CHIRYPTO_API_DATABASE_URL", "")
				t.Setenv("CHIRYPTO_API_NATS_URL", "")
			} else {
				t.Setenv("CHIRYPTO_ALERTWORKER_HTTP_ADDR", httpAddress)
				t.Setenv("CHIRYPTO_ALERTWORKER_METRICS_ADDR", metricsAddress)
				t.Setenv("CHIRYPTO_ALERTWORKER_DATABASE_URL", "")
				t.Setenv("CHIRYPTO_ALERTWORKER_NATS_URL", "")
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			runResult := make(chan error, 1)
			go func() {
				runResult <- Run(ctx, service)
			}()
			client := &http.Client{Timeout: time.Second}
			defer client.CloseIdleConnections()

			liveURL := "http://" + httpAddress + "/health/live"
			deadline := time.Now().Add(3 * time.Second)
			var liveResponse *http.Response
			var requestErr error
			for time.Now().Before(deadline) {
				liveResponse, requestErr = client.Get(liveURL)
				if requestErr == nil {
					break
				}
				select {
				case runErr := <-runResult:
					t.Fatalf("%s runtime stopped before serving HTTP: %v", service, runErr)
				default:
				}
				time.Sleep(10 * time.Millisecond)
			}
			if liveResponse == nil {
				t.Fatalf("%s HTTP listener did not start: %v", service, requestErr)
			}
			if liveResponse.StatusCode != http.StatusOK {
				t.Errorf("%s liveness status = %d, want %d", service, liveResponse.StatusCode, http.StatusOK)
			}
			if err := liveResponse.Body.Close(); err != nil {
				t.Errorf("close %s liveness response: %v", service, err)
			}

			metricsResponse, err := client.Get("http://" + metricsAddress + "/metrics")
			if err != nil {
				t.Fatalf("request %s private metrics listener: %v", service, err)
			}
			metricsBody, readErr := io.ReadAll(metricsResponse.Body)
			if readErr != nil {
				t.Errorf("read %s metrics response: %v", service, readErr)
			}
			if err := metricsResponse.Body.Close(); err != nil {
				t.Errorf("close %s metrics response: %v", service, err)
			}
			if metricsResponse.StatusCode != http.StatusOK {
				t.Errorf("%s metrics status = %d, want %d", service, metricsResponse.StatusCode, http.StatusOK)
			}
			if !strings.Contains(metricsResponse.Header.Get("Content-Type"), "text") {
				t.Errorf("%s metrics content type = %q, want Prometheus text format", service, metricsResponse.Header.Get("Content-Type"))
			}
			if service == config.API && (!strings.Contains(string(metricsBody), "api_http_requests_total") || !strings.Contains(string(metricsBody), `status_class="2xx"`)) {
				t.Errorf("API metrics did not record the health request:\n%s", metricsBody)
			}

			publicMetricsResponse, err := client.Get("http://" + httpAddress + "/metrics")
			if err != nil {
				t.Fatalf("request %s public listener metrics path: %v", service, err)
			}
			if publicMetricsResponse.StatusCode != http.StatusNotFound {
				t.Errorf("%s public /metrics status = %d, want %d", service, publicMetricsResponse.StatusCode, http.StatusNotFound)
			}
			if err := publicMetricsResponse.Body.Close(); err != nil {
				t.Errorf("close %s public metrics response: %v", service, err)
			}

			cancel()
			select {
			case err := <-runResult:
				if err != nil {
					t.Fatalf("%s runtime shutdown: %v", service, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s runtime did not stop after cancellation", service)
			}
		})
	}
}

func reserveAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve local address: %v", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("release local address: %v", err)
	}
	return address
}
