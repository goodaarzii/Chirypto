package coinlore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/quota"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestMetadataAndCapabilities(t *testing.T) {
	adapter := New()
	if got := adapter.Metadata(); got.ID != ProviderID || got.Name != "CoinLore" || got.Attribution != "Data provided by CoinLore" || got.Synthetic {
		t.Fatalf("metadata = %+v", got)
	}
	if got := adapter.Capabilities(); !got.Assets || !got.Quotes || !got.Candles {
		t.Fatalf("capabilities = %+v", got)
	}
	if got := adapter.Health(); got.CircuitState != ProviderCircuitClosed || got.ConsecutiveFailures != 0 {
		t.Fatalf("initial provider health = %+v", got)
	}
}

func TestRequestBudgetCanBeSharedAcrossAdapters(t *testing.T) {
	budget := quota.NewIntervalBudget(time.Hour)
	var requests int
	transport := func(*http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(http.StatusOK, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin"}]}`), nil
	}
	firstAdapter, err := NewWithBudget(budget)
	if err != nil {
		t.Fatalf("create first adapter: %v", err)
	}
	secondAdapter, err := NewWithBudget(budget)
	if err != nil {
		t.Fatalf("create second adapter: %v", err)
	}
	firstAdapter.client.Transport = roundTripFunc(transport)
	secondAdapter.client.Transport = roundTripFunc(transport)

	if _, err := firstAdapter.FetchAssets(context.Background()); err != nil {
		t.Fatalf("first adapter fetch: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := secondAdapter.FetchAssets(ctx); err == nil {
		t.Fatal("second adapter bypassed the shared provider request budget")
	}
	if requests != 1 {
		t.Fatalf("provider requests = %d, want only the first adapter request", requests)
	}
}

func TestCoinLoreRequestSpanPropagatesTraceWithoutRecordingURL(t *testing.T) {
	previousProvider := otel.GetTracerProvider()
	previousPropagator := otel.GetTextMapPropagator()
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(exporter)))
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Errorf("shutdown test tracer provider: %v", err)
		}
		otel.SetTracerProvider(previousProvider)
		otel.SetTextMapPropagator(previousPropagator)
	})

	adapter := newTestAdapterWithTransport(t, func(request *http.Request) (*http.Response, error) {
		if request.Header.Get("traceparent") == "" {
			t.Error("CoinLore request did not propagate W3C trace context")
		}
		return jsonResponse(http.StatusOK, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin"}]}`), nil
	})
	ctx, parent := otel.Tracer("coinlore-test").Start(context.Background(), "market data collection")
	parentSpanContext := parent.SpanContext()
	if _, err := adapter.FetchAssets(ctx); err != nil {
		t.Fatalf("fetch provider assets: %v", err)
	}
	parent.End()

	spans := exporter.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("recorded spans = %d, want parent and provider request", len(spans))
	}
	var requestSpan *tracetest.SpanStub
	for index := range spans {
		if spans[index].Name == "CoinLore HTTP request" {
			requestSpan = &spans[index]
		}
	}
	if requestSpan == nil || requestSpan.Parent.SpanID() != parentSpanContext.SpanID() || requestSpan.SpanContext.TraceID() != parentSpanContext.TraceID() {
		t.Fatalf("provider span is not connected to its caller: %+v", spans)
	}
	for _, attribute := range requestSpan.Attributes {
		if strings.HasPrefix(string(attribute.Key), "url.") {
			t.Errorf("provider span unexpectedly records URL attribute %q", attribute.Key)
		}
	}
}

func TestNewWithBudgetRequiresBudget(t *testing.T) {
	if _, err := NewWithBudget(nil); err == nil {
		t.Fatal("expected nil request budget to be rejected")
	}
}

func TestFetchAssetsPreservesProviderIDsAndDuplicateSymbols(t *testing.T) {
	adapter := newTestAdapter(t, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin","nameid":"bitcoin","rank":1},{"id":"123","symbol":"BTC","name":"Bitcoin Wrapped","nameid":"bitcoin-wrapped","rank":2}]}`)
	assets, err := adapter.FetchAssets(context.Background())
	if err != nil {
		t.Fatalf("fetch assets: %v", err)
	}
	if len(assets) != 2 || assets[0].ProviderAssetID != "90" || assets[1].ProviderAssetID != "123" {
		t.Fatalf("assets = %+v", assets)
	}
	if assets[0].Symbol != assets[1].Symbol {
		t.Fatalf("duplicate provider symbols were unexpectedly changed: %+v", assets)
	}
}

func TestFetchAssetsSkipsIndividuallyInvalidProviderAssets(t *testing.T) {
	qualityCounters := market.NewQualityCounters()
	adapter := NewWithQualityObserver(qualityCounters)
	adapter.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin"},{"id":"91","symbol":"BAD/SYMBOL","name":"Invalid Symbol"},{"id":"not-numeric","symbol":"BADID","name":"Invalid ID"},{"id":"92","symbol":"NONAME","name":""}]}`), nil
	})

	assets, err := adapter.FetchAssets(context.Background())
	if err != nil {
		t.Fatalf("fetch assets with invalid individual records: %v", err)
	}
	if len(assets) != 1 || assets[0].ProviderAssetID != "90" {
		t.Fatalf("assets = %+v, want only valid provider asset 90", assets)
	}
	if got := qualityCounters.Snapshot()[ProviderID][market.RejectionInvalidProviderAsset]; got != 3 {
		t.Fatalf("invalid provider asset rejections = %d, want 3", got)
	}
}

func TestFetchAssetsUsesFixedAssetsEndpoint(t *testing.T) {
	adapter := newTestAdapterWithTransport(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Scheme != "https" || request.URL.Host != "api.coinlore.net" || request.URL.Path != "/api/v2/assets/" {
			t.Fatalf("asset request destination = %s", request.URL)
		}
		if request.Method != http.MethodGet {
			t.Fatalf("asset request method = %s", request.Method)
		}
		return jsonResponse(http.StatusOK, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin"}]}`), nil
	})
	if _, err := adapter.FetchAssets(context.Background()); err != nil {
		t.Fatalf("fetch assets: %v", err)
	}
}

func TestFetchQuotesUsesSnapshotTimeAndExactUSDValues(t *testing.T) {
	adapter := newTestAdapter(t, `{"data":{"bitcoin":{"id":"90","symbol":"BTC","name":"Bitcoin","nameid":"bitcoin","prices":{"USD":"47641.443684211"}},"ethereum":{"id":"80","symbol":"ETH","name":"Ethereum","nameid":"ethereum","prices":{"USD":"1455.4959961105"}}},"meta":{"synced_at":"2026-12-14T20:44:01Z","vs":["USD"],"not_found":[]}}`)
	quotes, err := adapter.FetchQuotes(context.Background(), []string{"90", "80", "90"}, "USD")
	if err != nil {
		t.Fatalf("fetch quotes: %v", err)
	}
	if len(quotes) != 2 || quotes[0].ProviderAssetID != "90" || quotes[1].ProviderAssetID != "80" {
		t.Fatalf("quotes = %+v", quotes)
	}
	if quotes[0].Price != "47641.443684211" || quotes[1].Price != "1455.4959961105" {
		t.Fatalf("quote prices lost provider precision: %+v", quotes)
	}
	for _, quote := range quotes {
		if quote.QuoteCurrency != "USD" || quote.EventTime != "2026-12-14T20:44:01Z" {
			t.Fatalf("quote did not preserve USD and CoinLore snapshot time: %+v", quote)
		}
	}
}

func TestFetchQuotesValidatesResponseAndSupportedCurrency(t *testing.T) {
	called := false
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		called = true
		return jsonResponse(http.StatusOK, `{"data":{"bitcoin":{"id":"90","prices":{"USD":"1"}}},"meta":{"synced_at":"2026-12-14T20:44:01Z"}}`), nil
	})
	if _, err := adapter.FetchQuotes(context.Background(), []string{"90"}, "EUR"); err == nil {
		t.Fatal("expected unsupported currency to be rejected")
	}
	if called {
		t.Fatal("unsupported currency caused an outbound request")
	}
	if _, err := adapter.FetchQuotes(context.Background(), []string{"90", "91"}, "USD"); err == nil {
		t.Fatal("expected a partial provider response to fail")
	}
}

func TestFetchCandlesSupportsDailyUSDAndRequestedWindow(t *testing.T) {
	adapter := newTestAdapter(t, `{"data":[{"time":"2026-12-13T00:00:00Z","open":"10.00","high":"12.00","low":"9.00","close":"11.00","volume":"123.456"},{"time":"2026-12-11T00:00:00Z","open":"8.00","high":"11.00","low":"7.00","close":"10.00","volume":"100"}]}`)
	start := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	candles, err := adapter.FetchCandles(context.Background(), []string{"90"}, "USD", "1d", start, end)
	if err != nil {
		t.Fatalf("fetch candles: %v", err)
	}
	if len(candles) != 1 {
		t.Fatalf("candles = %+v, want only the candle in the requested [start,end) window", candles)
	}
	candle := candles[0]
	if candle.ProviderAssetID != "90" || candle.Interval != "1d" || candle.QuoteCurrency != "USD" || candle.Open != "10.00" || candle.Close != "11.00" || candle.Volume != "123.456" {
		t.Fatalf("candle did not preserve provider values: %+v", candle)
	}
	if candle.OpenTime != "2026-12-13T00:00:00Z" || candle.CloseTime != "2026-12-14T00:00:00Z" {
		t.Fatalf("daily UTC boundaries = %s through %s", candle.OpenTime, candle.CloseTime)
	}
}

func TestFetchCandlesRequestsProviderDailyHistoryBound(t *testing.T) {
	adapter := newTestAdapterWithTransport(t, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if request.URL.Path != "/api/v2/coin/ohlcv/" || query.Get("coin") != "90" || query.Get("limit") != "365" {
			t.Fatalf("candle request path/query = %s?%s", request.URL.Path, request.URL.RawQuery)
		}
		return jsonResponse(http.StatusOK, `{"data":[]}`), nil
	})
	start := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	if _, err := adapter.FetchCandles(context.Background(), []string{"90"}, "USD", "1d", start, start.Add(24*time.Hour)); err != nil {
		t.Fatalf("fetch candles: %v", err)
	}
}

func TestFetchCandlesRejectsUnsupportedRequestsBeforeNetwork(t *testing.T) {
	called := false
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		called = true
		return jsonResponse(http.StatusOK, `{"data":[]}`), nil
	})
	start := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	for _, request := range []struct {
		ids      []string
		currency string
		interval string
	}{
		{ids: []string{"90"}, currency: "EUR", interval: "1d"},
		{ids: []string{"90"}, currency: "USD", interval: "1h"},
		{ids: []string{"90", "80"}, currency: "USD", interval: "1d"},
	} {
		if _, err := adapter.FetchCandles(context.Background(), request.ids, request.currency, request.interval, start, end); err == nil {
			t.Fatalf("expected unsupported candle request to fail: %+v", request)
		}
	}
	if called {
		t.Fatal("unsupported candle request caused an outbound request")
	}
}

func TestRequestsUseFixedHTTPSDestinationAndBoundedHTTPBehavior(t *testing.T) {
	var requests int
	adapter := newTestAdapterWithTransport(t, func(request *http.Request) (*http.Response, error) {
		requests++
		if request.URL.Scheme != "https" || request.URL.Host != "api.coinlore.net" {
			t.Fatalf("request destination = %s", request.URL)
		}
		if request.Method != http.MethodGet || request.Header.Get("Accept") != "application/json" {
			t.Fatalf("request method/headers = %s / %v", request.Method, request.Header)
		}
		query := request.URL.Query()
		if request.URL.Path != "/api/v2/price/" || query.Get("ids") != "90,80" || query.Get("vs") != "usd" {
			t.Fatalf("request path/query = %s?%s", request.URL.Path, request.URL.RawQuery)
		}
		return jsonResponse(http.StatusOK, `{"data":{"bitcoin":{"id":"90","prices":{"USD":"1"}},"ethereum":{"id":"80","prices":{"USD":"2"}}},"meta":{"synced_at":"2026-12-14T20:44:01Z"}}`), nil
	})
	if _, err := adapter.FetchQuotes(context.Background(), []string{"90", "80"}, "USD"); err != nil {
		t.Fatalf("fetch quotes: %v", err)
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want one batched request", requests)
	}
}

func TestHTTPFailuresDoNotExposeResponsePayload(t *testing.T) {
	var requests int
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(http.StatusTooManyRequests, `sensitive provider response body`), nil
	})
	adapter.retryWait = func(context.Context, time.Duration) error { return nil }
	adapter.jitter = func(time.Duration) time.Duration { return 0 }
	_, err := adapter.FetchAssets(context.Background())
	if err == nil || strings.Contains(err.Error(), "sensitive provider response body") {
		t.Fatalf("provider error should be safe and include failure: %v", err)
	}
	if requests != maxHTTPAttempts {
		t.Fatalf("requests = %d, want the bounded maximum of %d", requests, maxHTTPAttempts)
	}
}

func TestTransientHTTPFailuresRetryWithJitterAndQuotaAdmission(t *testing.T) {
	var requests int
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		requests++
		if requests < 3 {
			return jsonResponse(http.StatusServiceUnavailable, `{}`), nil
		}
		return jsonResponse(http.StatusOK, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin"}]}`), nil
	})
	var waits []time.Duration
	adapter.retryWait = func(ctx context.Context, delay time.Duration) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		waits = append(waits, delay)
		return nil
	}
	var jitterBounds []time.Duration
	adapter.jitter = func(maxDelay time.Duration) time.Duration {
		jitterBounds = append(jitterBounds, maxDelay)
		return maxDelay / 2
	}
	budget := &countingBudget{}
	adapter.budget = budget

	assets, err := adapter.FetchAssets(context.Background())
	if err != nil {
		t.Fatalf("fetch assets after transient failures: %v", err)
	}
	if len(assets) != 1 || assets[0].ProviderAssetID != "90" {
		t.Fatalf("assets = %+v, want the successful provider response", assets)
	}
	if requests != 3 || budget.calls != requests {
		t.Fatalf("requests/budget admissions = %d/%d, want 3/3", requests, budget.calls)
	}
	if len(jitterBounds) != 2 || jitterBounds[0] != initialRetryBackoff || jitterBounds[1] != 2*initialRetryBackoff {
		t.Fatalf("jitter bounds = %v, want exponential bounds [%s %s]", jitterBounds, initialRetryBackoff, 2*initialRetryBackoff)
	}
	if len(waits) != 2 || waits[0] != initialRetryBackoff/2 || waits[1] != initialRetryBackoff {
		t.Fatalf("retry waits = %v, want full-jitter sample delays [%s %s]", waits, initialRetryBackoff/2, initialRetryBackoff)
	}
}

func TestTransportFailureRetriesThenRecovers(t *testing.T) {
	var requests int
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		requests++
		if requests == 1 {
			return nil, errors.New("temporary transport failure")
		}
		return jsonResponse(http.StatusOK, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin"}]}`), nil
	})
	adapter.retryWait = func(context.Context, time.Duration) error { return nil }
	adapter.jitter = func(time.Duration) time.Duration { return 0 }

	assets, err := adapter.FetchAssets(context.Background())
	if err != nil {
		t.Fatalf("fetch assets after temporary transport failure: %v", err)
	}
	if requests != 2 || len(assets) != 1 || assets[0].ProviderAssetID != "90" {
		t.Fatalf("requests/assets = %d/%+v, want two requests and recovered asset", requests, assets)
	}
}

func TestRetryAfterHeaderOverridesJitterWithinBound(t *testing.T) {
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	tests := []struct {
		name        string
		header      string
		wantDelay   time.Duration
		wantRetries bool
	}{
		{name: "delta seconds", header: "3", wantDelay: 3 * time.Second, wantRetries: true},
		{name: "HTTP date", header: now.Add(5 * time.Second).Format(http.TimeFormat), wantDelay: 5 * time.Second, wantRetries: true},
		{name: "past HTTP date", header: now.Add(-time.Second).Format(http.TimeFormat), wantRetries: true},
		{name: "delay beyond retry bound", header: "31", wantRetries: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var requests int
			adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
				requests++
				if requests == 1 {
					response := jsonResponse(http.StatusTooManyRequests, `{}`)
					response.Header.Set("Retry-After", test.header)
					return response, nil
				}
				return jsonResponse(http.StatusOK, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin"}]}`), nil
			})
			adapter.clock = func() time.Time { return now }
			var waits []time.Duration
			adapter.retryWait = func(_ context.Context, delay time.Duration) error {
				waits = append(waits, delay)
				return nil
			}
			adapter.jitter = func(time.Duration) time.Duration {
				t.Fatal("valid Retry-After unexpectedly used jitter")
				return 0
			}

			_, err := adapter.FetchAssets(context.Background())
			if test.wantRetries {
				if err != nil {
					t.Fatalf("fetch assets after Retry-After: %v", err)
				}
				if requests != 2 || len(waits) != 1 || waits[0] != test.wantDelay {
					t.Fatalf("requests/waits = %d/%v, want 2/%v", requests, waits, test.wantDelay)
				}
				return
			}
			if err == nil || requests != 1 || len(waits) != 0 {
				t.Fatalf("over-bound Retry-After result = err %v, requests %d, waits %v", err, requests, waits)
			}
		})
	}
}

func TestPermanentHTTPFailureIsNotRetried(t *testing.T) {
	var requests int
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(http.StatusBadRequest, `{}`), nil
	})
	if _, err := adapter.FetchAssets(context.Background()); err == nil {
		t.Fatal("expected permanent provider failure")
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want one attempt for a permanent HTTP error", requests)
	}
}

func TestCanceledRetryWaitStopsFurtherRequests(t *testing.T) {
	var requests int
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(http.StatusServiceUnavailable, `{}`), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	adapter.retryWait = func(ctx context.Context, _ time.Duration) error {
		cancel()
		return ctx.Err()
	}
	if _, err := adapter.FetchAssets(ctx); err == nil {
		t.Fatal("expected canceled retry wait to return an error")
	}
	if requests != 1 {
		t.Fatalf("requests = %d, cancellation allowed another provider request", requests)
	}
	if health := adapter.Health(); health.CircuitState != ProviderCircuitClosed || health.ConsecutiveFailures != 0 {
		t.Fatalf("canceled operation changed provider health: %+v", health)
	}
}

func TestCircuitOpensAfterConsecutiveProviderFailuresAndRejectsRequests(t *testing.T) {
	var requests int
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(http.StatusServiceUnavailable, `{}`), nil
	})
	adapter.retryWait = func(context.Context, time.Duration) error { return nil }
	adapter.jitter = func(time.Duration) time.Duration { return 0 }
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	adapter.clock = func() time.Time { return now }

	for i := 0; i < circuitFailureThreshold; i++ {
		if _, err := adapter.FetchAssets(context.Background()); err == nil {
			t.Fatalf("failed provider operation %d unexpectedly succeeded", i+1)
		}
	}

	health := adapter.Health()
	if health.CircuitState != ProviderCircuitOpen || health.ConsecutiveFailures != circuitFailureThreshold || !health.RetryAt.Equal(now.Add(circuitCooldown)) {
		t.Fatalf("provider health after failures = %+v", health)
	}
	if _, err := adapter.FetchAssets(context.Background()); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("request while circuit open returned %v, want ErrCircuitOpen", err)
	}
	if requests != circuitFailureThreshold*maxHTTPAttempts {
		t.Fatalf("provider requests = %d, open circuit allowed an outbound request", requests)
	}
}

func TestCircuitHalfOpenProbeSuccessClosesCircuit(t *testing.T) {
	var requests int
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		requests++
		if requests <= circuitFailureThreshold*maxHTTPAttempts {
			return jsonResponse(http.StatusServiceUnavailable, `{}`), nil
		}
		return jsonResponse(http.StatusOK, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin"}]}`), nil
	})
	adapter.retryWait = func(context.Context, time.Duration) error { return nil }
	adapter.jitter = func(time.Duration) time.Duration { return 0 }
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	adapter.clock = func() time.Time { return now }
	for i := 0; i < circuitFailureThreshold; i++ {
		if _, err := adapter.FetchAssets(context.Background()); err == nil {
			t.Fatalf("failed provider operation %d unexpectedly succeeded", i+1)
		}
	}

	now = now.Add(circuitCooldown)
	if health := adapter.Health(); health.CircuitState != ProviderCircuitHalfOpen {
		t.Fatalf("provider health after cooldown = %+v, want half-open", health)
	}
	if _, err := adapter.FetchAssets(context.Background()); err != nil {
		t.Fatalf("half-open probe: %v", err)
	}
	if health := adapter.Health(); health.CircuitState != ProviderCircuitClosed || health.ConsecutiveFailures != 0 {
		t.Fatalf("provider health after successful probe = %+v", health)
	}
	if requests != circuitFailureThreshold*maxHTTPAttempts+1 {
		t.Fatalf("provider requests after probe = %d", requests)
	}
}

func TestCircuitAllowsOnlyOneHalfOpenProbe(t *testing.T) {
	breaker := &circuitBreaker{}
	now := time.Date(2026, 12, 16, 20, 0, 0, 0, time.UTC)
	for i := 0; i < circuitFailureThreshold; i++ {
		breaker.complete(false, false, now)
	}

	probe, err := breaker.allow(now.Add(circuitCooldown))
	if err != nil || !probe {
		t.Fatalf("first half-open admission = probe %t, error %v", probe, err)
	}
	if anotherProbe, err := breaker.allow(now.Add(circuitCooldown)); anotherProbe || !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("concurrent half-open admission = probe %t, error %v", anotherProbe, err)
	}
	breaker.abandon(probe)
	if health := breaker.health(now.Add(circuitCooldown)); health.CircuitState != ProviderCircuitHalfOpen {
		t.Fatalf("provider health after abandoned probe = %+v, want half-open", health)
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var requests int
	adapter := New()
	redirectPolicy := adapter.client.CheckRedirect
	adapter.client = &http.Client{
		Timeout:       adapter.client.Timeout,
		CheckRedirect: redirectPolicy,
		Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
			requests++
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": []string{"https://example.invalid/redirect"}, "Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Request:    request,
			}, nil
		}),
	}
	adapter.budget = quota.NewIntervalBudget(0)
	if _, err := adapter.FetchAssets(context.Background()); err == nil {
		t.Fatal("expected redirect response to fail")
	}
	if requests != 1 {
		t.Fatalf("requests = %d, redirect was followed", requests)
	}
}

func TestCanceledContextDoesNotRequestProvider(t *testing.T) {
	called := false
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		called = true
		return jsonResponse(http.StatusOK, `{"data":[]}`), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := adapter.FetchAssets(ctx); err == nil {
		t.Fatal("expected canceled context error")
	}
	if called {
		t.Fatal("canceled context caused an outbound request")
	}
}

func TestRequestPacingIsCancelable(t *testing.T) {
	var requests int
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		requests++
		return jsonResponse(http.StatusOK, `{"data":[{"id":"90","symbol":"BTC","name":"Bitcoin"}]}`), nil
	})
	adapter.budget = quota.NewIntervalBudget(time.Hour)
	if _, err := adapter.FetchAssets(context.Background()); err != nil {
		t.Fatalf("first asset request: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := adapter.FetchAssets(ctx); err == nil {
		t.Fatal("expected context deadline while waiting for provider pacing")
	}
	if requests != 1 {
		t.Fatalf("requests = %d, canceled wait made an outbound request", requests)
	}
}

func TestFetchAssetsRejectsMalformedIdentityAndOversizedResponse(t *testing.T) {
	for _, body := range []string{
		`{"data":[{"id":"90 OR 1=1","symbol":"BTC","name":"Bitcoin"}]}`,
		strings.Repeat("x", int(maxResponseBytes+1)),
	} {
		adapter := newTestAdapter(t, body)
		if _, err := adapter.FetchAssets(context.Background()); err == nil {
			t.Fatal("expected malformed or oversized provider response to fail")
		}
	}
}

func newTestAdapter(t *testing.T, body string) *Adapter {
	t.Helper()
	return newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, body), nil
	})
}

func newTestAdapterWithTransport(t *testing.T, transport roundTripFunc) *Adapter {
	t.Helper()
	adapter := New()
	adapter.client = &http.Client{
		Timeout:       adapter.client.Timeout,
		CheckRedirect: adapter.client.CheckRedirect,
		Transport:     transport,
	}
	adapter.clock = func() time.Time { return time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC) }
	adapter.budget = quota.NewIntervalBudget(0)
	return adapter
}

type countingBudget struct {
	calls int
}

func (b *countingBudget) Wait(ctx context.Context) error {
	b.calls++
	return ctx.Err()
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}
