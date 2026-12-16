package coinlore

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/goodaarzii/Chirypto/internal/market/quota"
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
	adapter := newTestAdapterWithTransport(t, func(*http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusTooManyRequests, `sensitive provider response body`), nil
	})
	_, err := adapter.FetchAssets(context.Background())
	if err == nil || strings.Contains(err.Error(), "sensitive provider response body") {
		t.Fatalf("provider error should be safe and include failure: %v", err)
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

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json; charset=utf-8"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}
