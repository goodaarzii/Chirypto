package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	marketdatav1 "github.com/goodaarzii/Chirypto/api/proto/marketdata/v1"
	"github.com/goodaarzii/Chirypto/internal/transport/marketgrpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestMarketOverviewReturnsFreshnessCoverageAndUsesDefaultCurrency(t *testing.T) {
	client := &marketClientStub{overview: &marketdatav1.GetOverviewResponse{
		QuoteCurrency: "USD", CanonicalAssetCount: 12, QuotedAssetCount: 10, FreshQuoteCount: 5,
		DelayedQuoteCount: 3, StaleQuoteCount: 2, UnquotedAssetCount: 2,
	}}
	response := serveMarketRequest(t, client, true, http.MethodGet, "/api/v1/market/overview")
	if response.Code != http.StatusOK {
		t.Fatalf("overview status = %d, want 200: %s", response.Code, response.Body.String())
	}
	if client.overviewRequest == nil || client.overviewRequest.GetQuoteCurrency() != "USD" {
		t.Fatalf("overview request = %+v, want USD", client.overviewRequest)
	}
	var body marketOverviewResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode overview response: %v", err)
	}
	if body.CanonicalAssetCount != 12 || body.FreshQuoteCount != 5 || body.UnquotedAssetCount != 2 {
		t.Fatalf("overview response = %+v", body)
	}
}

func TestMarketAssetListBoundsPaginationAndAllowsDuplicateSymbols(t *testing.T) {
	client := &marketClientStub{assets: &marketdatav1.ListAssetsResponse{
		Assets: []*marketdatav1.Asset{
			{Id: "e7ae6a94-1b9f-45a3-b2a2-4513aa092c56", Symbol: "TST", Name: "Test One", AssetType: "crypto"},
			{Id: "a7ae6a94-1b9f-45a3-b2a2-4513aa092c57", Symbol: "TST", Name: "Test Two", AssetType: "crypto"},
		},
		TotalCount: 2,
	}}
	response := serveMarketRequest(t, client, true, http.MethodGet, "/api/v1/market/assets?search=tst&limit=2&offset=0")
	if response.Code != http.StatusOK {
		t.Fatalf("asset list status = %d, want 200: %s", response.Code, response.Body.String())
	}
	if client.assetListRequest == nil || client.assetListRequest.GetPageSize() != 2 || client.assetListRequest.GetSearch() != "tst" {
		t.Fatalf("asset list request = %+v", client.assetListRequest)
	}
	var body marketAssetPageResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode asset list response: %v", err)
	}
	if len(body.Assets) != 2 || body.Assets[0].Symbol != body.Assets[1].Symbol {
		t.Fatalf("duplicate symbols were not preserved: %+v", body.Assets)
	}
}

func TestMarketHandlersRejectMalformedAndOversizedParameters(t *testing.T) {
	client := &marketClientStub{}
	for _, path := range []string{
		"/api/v1/market/assets?limit=101",
		"/api/v1/market/assets?offset=10001",
		"/api/v1/market/assets?search=a&search=b",
		"/api/v1/market/assets?search=" + strings.Repeat("a", marketMaximumSearch+1),
		"/api/v1/market/assets?search=%FF",
		"/api/v1/market/assets?search=%0A",
		"/api/v1/market/overview?quote_currency=EUR",
		"/api/v1/market/assets/not-a-uuid",
		"/api/v1/market/assets/e7ae6a94-1b9f-45a3-b2a2-4513aa092c56?unexpected=true",
	} {
		response := serveMarketRequest(t, client, true, http.MethodGet, path)
		if response.Code != http.StatusBadRequest {
			t.Errorf("path %q status = %d, want 400: %s", path, response.Code, response.Body.String())
		}
	}
	if client.overviewRequest != nil || client.assetListRequest != nil || client.assetRequest != nil {
		t.Fatal("invalid request reached the gRPC client")
	}
}

func TestMarketDisplayGateAndTransportErrorsUseStableEnvelope(t *testing.T) {
	client := &marketClientStub{err: marketgrpc.ErrUnavailable}
	response := serveMarketRequest(t, client, false, http.MethodGet, "/api/v1/market/overview")
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled display status = %d, want 503", response.Code)
	}
	if client.overviewRequest != nil {
		t.Fatal("disabled public display reached Market Data")
	}
	assertMarketErrorCode(t, response, "SERVICE_UNAVAILABLE")

	response = serveMarketRequest(t, client, true, http.MethodGet, "/api/v1/market/assets/e7ae6a94-1b9f-45a3-b2a2-4513aa092c56")
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("transport error status = %d, want 503", response.Code)
	}
	assertMarketErrorCode(t, response, "SERVICE_UNAVAILABLE")

	client.err = marketgrpc.ErrNotFound
	response = serveMarketRequest(t, client, true, http.MethodGet, "/api/v1/market/assets/e7ae6a94-1b9f-45a3-b2a2-4513aa092c56")
	if response.Code != http.StatusNotFound {
		t.Fatalf("not-found status = %d, want 404", response.Code)
	}
	assertMarketErrorCode(t, response, "NOT_FOUND")
}

func TestMarketQuotePreservesExactPriceAndProviderTimestamps(t *testing.T) {
	eventTime := time.Date(2026, time.December, 17, 12, 30, 0, 0, time.UTC)
	client := &marketClientStub{quote: &marketdatav1.GetQuoteResponse{Quote: &marketdatav1.Quote{
		AssetId: "e7ae6a94-1b9f-45a3-b2a2-4513aa092c56", QuoteCurrency: "USD", Price: "123.450000000000000001",
		ProviderId: "coinlore.v2", EventTime: timestamppb.New(eventTime), ReceivedAt: timestamppb.New(eventTime.Add(time.Second)),
		ProcessedAt: timestamppb.New(eventTime.Add(2 * time.Second)), Freshness: marketdatav1.Freshness_FRESHNESS_FRESH,
	}}}
	response := serveMarketRequest(t, client, true, http.MethodGet,
		"/api/v1/market/assets/e7ae6a94-1b9f-45a3-b2a2-4513aa092c56/quote?quote_currency=USD")
	if response.Code != http.StatusOK {
		t.Fatalf("quote status = %d, want 200: %s", response.Code, response.Body.String())
	}
	var body marketQuoteDetailResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode quote response: %v", err)
	}
	if body.Quote.Price != "123.450000000000000001" || body.Quote.ProviderID != "coinlore.v2" ||
		body.Quote.Freshness != "fresh" || !body.Quote.EventTime.Equal(eventTime) {
		t.Fatalf("quote response = %+v", body.Quote)
	}
}

func TestMarketCandlesPreserveExactBarsGapsAndProviderMetadata(t *testing.T) {
	startTime := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	firstOpen := startTime
	thirdOpen := startTime.Add(48 * time.Hour)
	client := &marketClientStub{candles: &marketdatav1.GetCandlesResponse{
		Candles: []*marketdatav1.Candle{
			{
				AssetId: "e7ae6a94-1b9f-45a3-b2a2-4513aa092c56", QuoteCurrency: "USD", Interval: "1d",
				Open: "100.000000000000000001", High: "110.00", Low: "90.00", Close: "105.00", Volume: "123.456",
				OpenTime: timestamppb.New(firstOpen), CloseTime: timestamppb.New(firstOpen.Add(24 * time.Hour)),
				ProviderId: "coinlore.v2", ProviderAssetId: "btc-id", ReceivedAt: timestamppb.New(firstOpen.Add(24 * time.Hour)),
				ProcessedAt: timestamppb.New(firstOpen.Add(24*time.Hour + time.Second)), Freshness: marketdatav1.Freshness_FRESHNESS_FRESH,
			},
			{
				AssetId: "e7ae6a94-1b9f-45a3-b2a2-4513aa092c56", QuoteCurrency: "USD", Interval: "1d",
				Open: "102.00", High: "112.00", Low: "92.00", Close: "107.00", Volume: "456.789",
				OpenTime: timestamppb.New(thirdOpen), CloseTime: timestamppb.New(thirdOpen.Add(24 * time.Hour)),
				ProviderId: "coinlore.v2", ProviderAssetId: "btc-id", ReceivedAt: timestamppb.New(thirdOpen.Add(24 * time.Hour)),
				ProcessedAt: timestamppb.New(thirdOpen.Add(24*time.Hour + time.Second)), Freshness: marketdatav1.Freshness_FRESHNESS_DELAYED,
			},
		},
		TotalCount: 2,
	}}
	path := "/api/v1/market/assets/e7ae6a94-1b9f-45a3-b2a2-4513aa092c56/candles" +
		"?quote_currency=USD&interval=1d&start_time=2026-12-01T00:00:00Z&end_time=2026-12-04T00:00:00Z&limit=100&offset=0"
	response := serveMarketRequest(t, client, true, http.MethodGet, path)
	if response.Code != http.StatusOK {
		t.Fatalf("candle status = %d, want 200: %s", response.Code, response.Body.String())
	}
	if client.candleRequest == nil || client.candleRequest.GetPageSize() != 100 || client.candleRequest.GetInterval() != "1d" {
		t.Fatalf("candle request = %+v, want bounded daily query", client.candleRequest)
	}
	var body marketCandlePageResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode candle response: %v", err)
	}
	if len(body.Candles) != 2 || body.Candles[0].Open != "100.000000000000000001" ||
		body.Candles[0].ProviderID != "coinlore.v2" || body.Candles[0].ProviderAssetID != "btc-id" ||
		body.Candles[0].Freshness != "fresh" || body.Candles[1].OpenTime.Sub(body.Candles[0].OpenTime) != 48*time.Hour {
		t.Fatalf("candle response = %+v", body)
	}
}

func TestMarketCandlesRejectInvalidOrOversizedRanges(t *testing.T) {
	client := &marketClientStub{}
	base := "/api/v1/market/assets/e7ae6a94-1b9f-45a3-b2a2-4513aa092c56/candles?"
	valid := "quote_currency=USD&interval=1d&start_time=2026-01-01T00:00:00Z&end_time=2026-01-02T00:00:00Z"
	for _, query := range []string{
		"quote_currency=USD&interval=1d&end_time=2026-01-02T00:00:00Z",
		"quote_currency=USD&interval=1d&start_time=2026-01-02T00:00:00Z&end_time=2026-01-01T00:00:00Z",
		"quote_currency=USD&interval=1d&start_time=2026-01-01T00:00:00%2B00:00&end_time=2026-01-02T00:00:00Z",
		"quote_currency=USD&interval=1d&start_time=2026-01-01T00:00:00Z&end_time=2027-01-02T00:00:00Z",
		"quote_currency=EUR&interval=1d&start_time=2026-01-01T00:00:00Z&end_time=2026-01-02T00:00:00Z",
		"quote_currency=USD&interval=1h&start_time=2026-01-01T00:00:00Z&end_time=2026-01-02T00:00:00Z",
		valid + "&limit=101",
		valid + "&offset=10001",
	} {
		response := serveMarketRequest(t, client, true, http.MethodGet, base+query)
		if response.Code != http.StatusBadRequest {
			t.Errorf("query %q status = %d, want 400: %s", query, response.Code, response.Body.String())
		}
	}
	if client.candleRequest != nil {
		t.Fatal("invalid candle range reached Market Data")
	}
}

func TestMarketMoversPreserveProviderAndRoundedPercentage(t *testing.T) {
	currentOpen := time.Date(2026, time.December, 17, 0, 0, 0, 0, time.UTC)
	comparisonOpen := currentOpen.Add(-7 * 24 * time.Hour)
	client := &marketClientStub{movers: &marketdatav1.GetMoversResponse{
		Movers: []*marketdatav1.Mover{{
			Asset:         &marketdatav1.Asset{Id: "e7ae6a94-1b9f-45a3-b2a2-4513aa092c56", Symbol: "BTC", Name: "Bitcoin", AssetType: "crypto"},
			QuoteCurrency: "USD", Window: marketdatav1.MoverWindow_MOVER_WINDOW_7D,
			LatestClose: "107.00", ComparisonClose: "100.00", PercentChange: "7.000000",
			ProviderId: "coinlore.v2", ProviderAssetId: "btc-id",
			LatestCandleOpenTime: timestamppb.New(currentOpen), LatestCandleCloseTime: timestamppb.New(currentOpen.Add(24 * time.Hour)),
			ComparisonCandleOpenTime: timestamppb.New(comparisonOpen), ComparisonCandleCloseTime: timestamppb.New(comparisonOpen.Add(24 * time.Hour)),
			ReceivedAt:  timestamppb.New(currentOpen.Add(24*time.Hour + time.Second)),
			ProcessedAt: timestamppb.New(currentOpen.Add(24*time.Hour + 2*time.Second)), Freshness: marketdatav1.Freshness_FRESHNESS_STALE,
		}},
		TotalCount: 1,
	}}
	response := serveMarketRequest(t, client, true, http.MethodGet,
		"/api/v1/market/movers?direction=gainers&window=7d&quote_currency=USD&limit=1&offset=0")
	if response.Code != http.StatusOK {
		t.Fatalf("movers status = %d, want 200: %s", response.Code, response.Body.String())
	}
	if client.moverRequest == nil || client.moverRequest.GetDirection() != marketdatav1.MoverDirection_MOVER_DIRECTION_GAINERS ||
		client.moverRequest.GetWindow() != marketdatav1.MoverWindow_MOVER_WINDOW_7D {
		t.Fatalf("movers request = %+v", client.moverRequest)
	}
	var body marketMoverPageResponse
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode movers response: %v", err)
	}
	if len(body.Movers) != 1 || body.Movers[0].PercentChange != "7.000000" || body.Movers[0].Window != "7d" ||
		body.Movers[0].ProviderID != "coinlore.v2" || body.Movers[0].ProviderAssetID != "btc-id" ||
		body.Movers[0].Freshness != "stale" || !body.Movers[0].ComparisonCandleCloseTime.Equal(comparisonOpen.Add(24*time.Hour)) {
		t.Fatalf("mover response = %+v", body)
	}
}

func TestMarketMoversRejectInvalidFiltersAndPagination(t *testing.T) {
	client := &marketClientStub{}
	for _, query := range []string{
		"window=7d&quote_currency=USD",
		"direction=sideways&window=7d&quote_currency=USD",
		"direction=gainers&window=90d&quote_currency=USD",
		"direction=losers&window=1d&quote_currency=EUR",
		"direction=gainers&window=1d&quote_currency=USD&limit=101",
		"direction=losers&window=30d&quote_currency=USD&offset=10001",
	} {
		response := serveMarketRequest(t, client, true, http.MethodGet, "/api/v1/market/movers?"+query)
		if response.Code != http.StatusBadRequest {
			t.Errorf("query %q status = %d, want 400: %s", query, response.Code, response.Body.String())
		}
	}
	if client.moverRequest != nil {
		t.Fatal("invalid mover request reached Market Data")
	}
}

func TestMarketHandlersRejectNonGetMethods(t *testing.T) {
	response := serveMarketRequest(t, &marketClientStub{}, true, http.MethodPost, "/api/v1/market/overview")
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method status = %d, want 405", response.Code)
	}
}

func TestMarketRequestBudgetIsSharedAndFailsClosed(t *testing.T) {
	client := &marketClientStub{}
	limiter := &fakeRateLimiter{allowed: false}
	response := serveMarketRequestWithLimiter(t, client, limiter, true, http.MethodGet, "/api/v1/market/overview", "198.51.100.8:4000", nil)
	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("limited market status = %d, want 429: %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Retry-After") != "60" {
		t.Fatalf("Retry-After = %q, want 60", response.Header().Get("Retry-After"))
	}
	if client.overviewRequest != nil || len(limiter.keys) != 1 || !strings.Contains(limiter.keys[0], "market-ip") || strings.Contains(limiter.keys[0], "198.51.100.8") {
		t.Fatalf("limited request reached client=%t or limiter keys=%v", client.overviewRequest != nil, limiter.keys)
	}

	limiter = &fakeRateLimiter{err: context.DeadlineExceeded}
	response = serveMarketRequestWithLimiter(t, client, limiter, true, http.MethodGet, "/api/v1/market/overview", "198.51.100.8:4000", nil)
	if response.Code != http.StatusServiceUnavailable || client.overviewRequest != nil {
		t.Fatalf("unavailable limiter status = %d, request reached client=%t", response.Code, client.overviewRequest != nil)
	}
}

func serveMarketRequest(t *testing.T, client *marketClientStub, enabled bool, method, target string) *httptest.ResponseRecorder {
	return serveMarketRequestWithLimiter(t, client, &fakeRateLimiter{allowed: true}, enabled, method, target, "192.0.2.10:1234", nil)
}

func serveMarketRequestWithLimiter(t *testing.T, client *marketClientStub, limiter RateLimiter, enabled bool, method, target, remoteAddr string, trustedProxies []netip.Prefix) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, nil)
	request.RemoteAddr = remoteAddr
	response := httptest.NewRecorder()
	mux := http.NewServeMux()
	NewMarketHandler(client, enabled, limiter, trustedProxies).RegisterRoutes(mux)
	mux.ServeHTTP(response, request)
	return response
}

func assertMarketErrorCode(t *testing.T, response *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	if body.Error.Code != want {
		t.Fatalf("error code = %q, want %q", body.Error.Code, want)
	}
}

type marketClientStub struct {
	overview         *marketdatav1.GetOverviewResponse
	assets           *marketdatav1.ListAssetsResponse
	asset            *marketdatav1.GetAssetResponse
	quote            *marketdatav1.GetQuoteResponse
	candles          *marketdatav1.GetCandlesResponse
	movers           *marketdatav1.GetMoversResponse
	err              error
	overviewRequest  *marketdatav1.GetOverviewRequest
	assetListRequest *marketdatav1.ListAssetsRequest
	assetRequest     *marketdatav1.GetAssetRequest
	quoteRequest     *marketdatav1.GetQuoteRequest
	candleRequest    *marketdatav1.GetCandlesRequest
	moverRequest     *marketdatav1.GetMoversRequest
}

func (c *marketClientStub) GetOverview(_ context.Context, request *marketdatav1.GetOverviewRequest) (*marketdatav1.GetOverviewResponse, error) {
	c.overviewRequest = request
	return c.overview, c.err
}

func (c *marketClientStub) ListAssets(_ context.Context, request *marketdatav1.ListAssetsRequest) (*marketdatav1.ListAssetsResponse, error) {
	c.assetListRequest = request
	return c.assets, c.err
}

func (c *marketClientStub) GetAsset(_ context.Context, request *marketdatav1.GetAssetRequest) (*marketdatav1.GetAssetResponse, error) {
	c.assetRequest = request
	if c.asset == nil && c.err == nil {
		return &marketdatav1.GetAssetResponse{Asset: &marketdatav1.Asset{
			Id: request.GetAssetId(), Symbol: "BTC", Name: "Bitcoin", AssetType: "crypto",
		}}, nil
	}
	return c.asset, c.err
}

func (c *marketClientStub) GetQuote(_ context.Context, request *marketdatav1.GetQuoteRequest) (*marketdatav1.GetQuoteResponse, error) {
	c.quoteRequest = request
	return c.quote, c.err
}

func (c *marketClientStub) GetCandles(_ context.Context, request *marketdatav1.GetCandlesRequest) (*marketdatav1.GetCandlesResponse, error) {
	c.candleRequest = request
	return c.candles, c.err
}

func (c *marketClientStub) GetMovers(_ context.Context, request *marketdatav1.GetMoversRequest) (*marketdatav1.GetMoversResponse, error) {
	c.moverRequest = request
	return c.movers, c.err
}
