package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	marketdatav1 "github.com/goodaarzii/Chirypto/api/proto/marketdata/v1"
	"github.com/goodaarzii/Chirypto/internal/app/marketread"
	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/platform/apierror"
	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
	"github.com/goodaarzii/Chirypto/internal/transport/marketgrpc"
)

const (
	marketDefaultPageSize = marketread.DefaultPageSize
	marketMaximumPageSize = marketread.MaximumPageSize
	marketMaximumOffset   = marketread.MaximumPageOffset
	marketMaximumSearch   = marketread.MaximumSearchSize
	marketRequestLimit    = 120
	marketRequestWindow   = time.Minute
)

type MarketReadClient interface {
	GetOverview(context.Context, *marketdatav1.GetOverviewRequest) (*marketdatav1.GetOverviewResponse, error)
	ListAssets(context.Context, *marketdatav1.ListAssetsRequest) (*marketdatav1.ListAssetsResponse, error)
	GetAsset(context.Context, *marketdatav1.GetAssetRequest) (*marketdatav1.GetAssetResponse, error)
	GetQuote(context.Context, *marketdatav1.GetQuoteRequest) (*marketdatav1.GetQuoteResponse, error)
	GetCandles(context.Context, *marketdatav1.GetCandlesRequest) (*marketdatav1.GetCandlesResponse, error)
	GetMovers(context.Context, *marketdatav1.GetMoversRequest) (*marketdatav1.GetMoversResponse, error)
}

type MarketHandler struct {
	client               MarketReadClient
	publicDisplayEnabled bool
	limiter              RateLimiter
	trustedProxyCIDRs    []netip.Prefix
}

func NewMarketHandler(client MarketReadClient, publicDisplayEnabled bool, limiter RateLimiter, trustedProxyCIDRs []netip.Prefix) *MarketHandler {
	return &MarketHandler{
		client: client, publicDisplayEnabled: publicDisplayEnabled, limiter: limiter, trustedProxyCIDRs: trustedProxyCIDRs,
	}
}

func (h *MarketHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/market/overview", h.limitRequests(h.overview))
	mux.HandleFunc("/api/v1/market/assets", h.limitRequests(h.assets))
	mux.HandleFunc("/api/v1/market/assets/{asset_id}", h.limitRequests(h.asset))
	mux.HandleFunc("/api/v1/market/assets/{asset_id}/quote", h.limitRequests(h.quote))
	mux.HandleFunc("/api/v1/market/assets/{asset_id}/candles", h.limitRequests(h.candles))
	mux.HandleFunc("/api/v1/market/movers", h.limitRequests(h.movers))
}

func (h *MarketHandler) limitRequests(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			next(w, r)
			return
		}
		if h.limiter == nil {
			writeFault(w, r, apierror.ServiceUnavailable, errors.New("market rate limiter is unavailable"))
			return
		}
		clientIP, ok := httpmiddleware.ClientIP(r.RemoteAddr, r.Header.Values("X-Forwarded-For"), h.trustedProxyCIDRs)
		if !ok {
			writeFault(w, r, apierror.ServiceUnavailable, errors.New("market client address is unavailable"))
			return
		}
		allowed, err := h.limiter.Allow(r.Context(), rateLimitKey("market-ip", clientIP.String()), marketRequestLimit, marketRequestWindow)
		if err != nil {
			writeFault(w, r, apierror.ServiceUnavailable, err)
			return
		}
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(int(marketRequestWindow/time.Second)))
			writeFault(w, r, apierror.RateLimited, nil)
			return
		}
		next(w, r)
	}
}

func (h *MarketHandler) overview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if !h.available(w, r) {
		return
	}
	query, err := marketQuery(r, "quote_currency")
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	currency, err := marketCurrency(query)
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	response, err := h.client.GetOverview(r.Context(), &marketdatav1.GetOverviewRequest{QuoteCurrency: currency})
	if err != nil {
		writeMarketFault(w, r, err)
		return
	}
	if response == nil || response.GetQuoteCurrency() != currency {
		writeFault(w, r, apierror.InternalError, errors.New("market overview response is invalid"))
		return
	}
	writeMarketJSON(w, marketOverviewResponse{
		QuoteCurrency: response.GetQuoteCurrency(), CanonicalAssetCount: response.GetCanonicalAssetCount(),
		QuotedAssetCount: response.GetQuotedAssetCount(), FreshQuoteCount: response.GetFreshQuoteCount(),
		DelayedQuoteCount: response.GetDelayedQuoteCount(), StaleQuoteCount: response.GetStaleQuoteCount(),
		UnquotedAssetCount: response.GetUnquotedAssetCount(), IsStaleCache: response.GetIsStaleCache(),
	})
}

func (h *MarketHandler) assets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if !h.available(w, r) {
		return
	}
	query, err := marketQuery(r, "search", "limit", "offset")
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	search := query.Get("search")
	if !marketread.ValidAssetSearch(search) {
		writeFault(w, r, apierror.BadRequest, errors.New("market search is invalid"))
		return
	}
	limit, offset, err := marketPagination(query)
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	response, err := h.client.ListAssets(r.Context(), &marketdatav1.ListAssetsRequest{
		Search: search, PageSize: uint32(limit), Offset: uint32(offset),
	})
	if err != nil {
		writeMarketFault(w, r, err)
		return
	}
	if response == nil || len(response.GetAssets()) > limit || response.GetTotalCount() < uint64(len(response.GetAssets())) {
		writeFault(w, r, apierror.InternalError, errors.New("market asset response is invalid"))
		return
	}
	assets := make([]marketAssetResponse, 0, len(response.GetAssets()))
	for _, asset := range response.GetAssets() {
		converted, err := marketAssetFromProto(asset)
		if err != nil {
			writeFault(w, r, apierror.InternalError, err)
			return
		}
		assets = append(assets, converted)
	}
	writeMarketJSON(w, marketAssetPageResponse{
		Assets: assets, TotalCount: response.GetTotalCount(), Limit: limit, Offset: offset,
		IsStaleCache: response.GetIsStaleCache(),
	})
}

func (h *MarketHandler) asset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if !h.available(w, r) {
		return
	}
	if _, err := marketQuery(r); err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	assetID, err := parseMarketAssetID(r.PathValue("asset_id"))
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	response, err := h.client.GetAsset(r.Context(), &marketdatav1.GetAssetRequest{AssetId: assetID.String()})
	if err != nil {
		writeMarketFault(w, r, err)
		return
	}
	if response == nil {
		writeFault(w, r, apierror.InternalError, errors.New("market asset response is invalid"))
		return
	}
	asset, err := marketAssetFromProto(response.GetAsset())
	if err != nil {
		writeFault(w, r, apierror.InternalError, err)
		return
	}
	if asset.ID != assetID.String() {
		writeFault(w, r, apierror.InternalError, errors.New("market asset response identity is invalid"))
		return
	}
	writeMarketJSON(w, marketAssetDetailResponse{Asset: asset, IsStaleCache: response.GetIsStaleCache()})
}

func (h *MarketHandler) quote(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if !h.available(w, r) {
		return
	}
	query, err := marketQuery(r, "quote_currency")
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	assetID, err := parseMarketAssetID(r.PathValue("asset_id"))
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	currency, err := marketCurrency(query)
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	response, err := h.client.GetQuote(r.Context(), &marketdatav1.GetQuoteRequest{AssetId: assetID.String(), QuoteCurrency: currency})
	if err != nil {
		writeMarketFault(w, r, err)
		return
	}
	if response == nil || response.GetQuote() == nil {
		writeFault(w, r, apierror.InternalError, errors.New("market quote response is invalid"))
		return
	}
	quote, err := marketQuoteFromProto(response.GetQuote())
	if err != nil || quote.AssetID != assetID.String() || quote.QuoteCurrency != currency {
		writeFault(w, r, apierror.InternalError, errors.New("market quote response is invalid"))
		return
	}
	writeMarketJSON(w, marketQuoteDetailResponse{Quote: quote, IsStaleCache: response.GetIsStaleCache()})
}

func (h *MarketHandler) candles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if !h.available(w, r) {
		return
	}
	query, err := marketQuery(r, "quote_currency", "interval", "start_time", "end_time", "limit", "offset")
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	assetID, err := parseMarketAssetID(r.PathValue("asset_id"))
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	currency, err := marketCurrency(query)
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	interval := market.CandleIntervalDaily
	if value, ok := query["interval"]; ok {
		interval = value[0]
	}
	if interval != market.CandleIntervalDaily {
		writeFault(w, r, apierror.BadRequest, errors.New("candle interval is unsupported"))
		return
	}
	startTime, err := parseUTCMarketTimestamp(query.Get("start_time"))
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	endTime, err := parseUTCMarketTimestamp(query.Get("end_time"))
	if err != nil || !startTime.Before(endTime) || endTime.Sub(startTime) > marketread.MaximumCandleHistory {
		writeFault(w, r, apierror.BadRequest, errors.New("candle time range is invalid"))
		return
	}
	limit, offset, err := marketPaginationWithDefault(query, marketread.DefaultCandlePageSize)
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	response, err := h.client.GetCandles(r.Context(), &marketdatav1.GetCandlesRequest{
		AssetId: assetID.String(), QuoteCurrency: currency, Interval: interval,
		StartTime: timestamppb.New(startTime), EndTime: timestamppb.New(endTime), PageSize: uint32(limit), Offset: uint32(offset),
	})
	if err != nil {
		writeMarketFault(w, r, err)
		return
	}
	if response == nil || len(response.GetCandles()) > limit || response.GetTotalCount() < uint64(len(response.GetCandles())) {
		writeFault(w, r, apierror.InternalError, errors.New("market candle response is invalid"))
		return
	}
	candles := make([]marketCandleResponse, 0, len(response.GetCandles()))
	for _, candle := range response.GetCandles() {
		converted, err := marketCandleFromProto(candle)
		if err != nil || converted.AssetID != assetID.String() || converted.QuoteCurrency != currency || converted.Interval != interval ||
			converted.OpenTime.Before(startTime) || !converted.OpenTime.Before(endTime) {
			writeFault(w, r, apierror.InternalError, errors.New("market candle response is invalid"))
			return
		}
		if len(candles) > 0 {
			previous := candles[len(candles)-1]
			if converted.OpenTime.Before(previous.OpenTime) ||
				(converted.OpenTime.Equal(previous.OpenTime) && (converted.ProviderID < previous.ProviderID ||
					(converted.ProviderID == previous.ProviderID && converted.ProviderAssetID <= previous.ProviderAssetID))) {
				writeFault(w, r, apierror.InternalError, errors.New("market candle order is invalid"))
				return
			}
		}
		candles = append(candles, converted)
	}
	writeMarketJSON(w, marketCandlePageResponse{
		Candles: candles, TotalCount: response.GetTotalCount(), Limit: limit, Offset: offset,
		IsStaleCache: response.GetIsStaleCache(),
	})
}

func (h *MarketHandler) movers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeFault(w, r, apierror.MethodNotAllowed, nil)
		return
	}
	if !h.available(w, r) {
		return
	}
	query, err := marketQuery(r, "direction", "window", "quote_currency", "limit", "offset")
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	direction, err := marketMoverDirection(query.Get("direction"))
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	window, err := marketMoverWindow(query.Get("window"))
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	currency, err := marketCurrency(query)
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	limit, offset, err := marketPagination(query)
	if err != nil {
		writeFault(w, r, apierror.BadRequest, err)
		return
	}
	response, err := h.client.GetMovers(r.Context(), &marketdatav1.GetMoversRequest{
		Direction: direction, Window: window, QuoteCurrency: currency, PageSize: uint32(limit), Offset: uint32(offset),
	})
	if err != nil {
		writeMarketFault(w, r, err)
		return
	}
	if response == nil || len(response.GetMovers()) > limit || response.GetTotalCount() < uint64(len(response.GetMovers())) {
		writeFault(w, r, apierror.InternalError, errors.New("market mover response is invalid"))
		return
	}
	movers := make([]marketMoverResponse, 0, len(response.GetMovers()))
	for _, mover := range response.GetMovers() {
		converted, err := marketMoverFromProto(mover)
		if err != nil || converted.QuoteCurrency != currency || converted.Window != moverWindowString(window) {
			writeFault(w, r, apierror.InternalError, errors.New("market mover response is invalid"))
			return
		}
		movers = append(movers, converted)
	}
	writeMarketJSON(w, marketMoverPageResponse{
		Movers: movers, TotalCount: response.GetTotalCount(), Limit: limit, Offset: offset,
		IsStaleCache: response.GetIsStaleCache(),
	})
}

func (h *MarketHandler) available(w http.ResponseWriter, r *http.Request) bool {
	if !h.publicDisplayEnabled || h.client == nil {
		writeFault(w, r, apierror.ServiceUnavailable, nil)
		return false
	}
	return true
}

func marketQuery(r *http.Request, allowed ...string) (url.Values, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, errors.New("market query string is invalid")
	}
	allowlist := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		allowlist[name] = struct{}{}
	}
	for name, values := range query {
		if _, ok := allowlist[name]; !ok || len(values) != 1 {
			return nil, errors.New("market query parameters are invalid")
		}
	}
	return query, nil
}

func marketCurrency(query url.Values) (string, error) {
	currency := market.QuoteCurrencyUSD
	if values, ok := query["quote_currency"]; ok {
		currency = values[0]
	}
	if currency != market.QuoteCurrencyUSD {
		return "", errors.New("quote currency is unsupported")
	}
	return currency, nil
}

func marketPagination(query url.Values) (int, int, error) {
	return marketPaginationWithDefault(query, marketDefaultPageSize)
}

func marketPaginationWithDefault(query url.Values, defaultLimit int) (int, int, error) {
	limit := defaultLimit
	offset := 0
	if value, ok := query["limit"]; ok {
		parsed, err := strconv.Atoi(value[0])
		if err != nil {
			return 0, 0, errors.New("market page limit is invalid")
		}
		limit = parsed
	}
	if value, ok := query["offset"]; ok {
		parsed, err := strconv.Atoi(value[0])
		if err != nil {
			return 0, 0, errors.New("market page offset is invalid")
		}
		offset = parsed
	}
	if limit < 1 || limit > marketMaximumPageSize || offset < 0 || offset > marketMaximumOffset {
		return 0, 0, errors.New("market pagination is out of bounds")
	}
	return limit, offset, nil
}

func parseUTCMarketTimestamp(value string) (time.Time, error) {
	if value == "" || len(value) > 64 || !strings.HasSuffix(value, "Z") {
		return time.Time{}, errors.New("candle timestamp must be a UTC RFC3339 value ending in Z")
	}
	parsed, err := market.ParseTimestamp(value)
	if err != nil || parsed.IsZero() {
		return time.Time{}, errors.New("candle timestamp is invalid")
	}
	return parsed.UTC(), nil
}

func marketMoverDirection(value string) (marketdatav1.MoverDirection, error) {
	switch marketread.MoverDirection(value) {
	case marketread.MoverGainers:
		return marketdatav1.MoverDirection_MOVER_DIRECTION_GAINERS, nil
	case marketread.MoverLosers:
		return marketdatav1.MoverDirection_MOVER_DIRECTION_LOSERS, nil
	default:
		return marketdatav1.MoverDirection_MOVER_DIRECTION_UNSPECIFIED, errors.New("mover direction is invalid")
	}
}

func marketMoverWindow(value string) (marketdatav1.MoverWindow, error) {
	switch marketread.MoverWindow(value) {
	case marketread.MoverWindow1D:
		return marketdatav1.MoverWindow_MOVER_WINDOW_1D, nil
	case marketread.MoverWindow7D:
		return marketdatav1.MoverWindow_MOVER_WINDOW_7D, nil
	case marketread.MoverWindow30D:
		return marketdatav1.MoverWindow_MOVER_WINDOW_30D, nil
	default:
		return marketdatav1.MoverWindow_MOVER_WINDOW_UNSPECIFIED, errors.New("mover window is invalid")
	}
}

func moverWindowString(value marketdatav1.MoverWindow) string {
	switch value {
	case marketdatav1.MoverWindow_MOVER_WINDOW_1D:
		return string(marketread.MoverWindow1D)
	case marketdatav1.MoverWindow_MOVER_WINDOW_7D:
		return string(marketread.MoverWindow7D)
	case marketdatav1.MoverWindow_MOVER_WINDOW_30D:
		return string(marketread.MoverWindow30D)
	default:
		return ""
	}
}

func parseMarketAssetID(value string) (uuid.UUID, error) {
	assetID, err := uuid.Parse(value)
	if err != nil || assetID == uuid.Nil {
		return uuid.Nil, errors.New("asset ID is invalid")
	}
	return assetID, nil
}

func marketAssetFromProto(asset *marketdatav1.Asset) (marketAssetResponse, error) {
	if asset == nil {
		return marketAssetResponse{}, errors.New("market asset response is missing")
	}
	assetID, err := parseMarketAssetID(asset.GetId())
	if err != nil {
		return marketAssetResponse{}, errors.New("market asset response is invalid")
	}
	domainAsset := market.Asset{ID: assetID, Symbol: asset.GetSymbol(), Name: asset.GetName(), AssetType: market.AssetType(asset.GetAssetType())}
	if err := domainAsset.Validate(); err != nil {
		return marketAssetResponse{}, errors.New("market asset response is invalid")
	}
	return marketAssetResponse{ID: assetID.String(), Symbol: asset.GetSymbol(), Name: asset.GetName(), AssetType: asset.GetAssetType()}, nil
}

func marketQuoteFromProto(quote *marketdatav1.Quote) (marketQuoteResponse, error) {
	assetID, err := parseMarketAssetID(quote.GetAssetId())
	if err != nil || quote.GetQuoteCurrency() != market.QuoteCurrencyUSD || quote.GetPrice() == "" || quote.GetProviderId() == "" {
		return marketQuoteResponse{}, errors.New("market quote response is invalid")
	}
	eventTime, err := marketTimestamp(quote.GetEventTime())
	if err != nil {
		return marketQuoteResponse{}, err
	}
	receivedAt, err := marketTimestamp(quote.GetReceivedAt())
	if err != nil {
		return marketQuoteResponse{}, err
	}
	processedAt, err := marketTimestamp(quote.GetProcessedAt())
	if err != nil {
		return marketQuoteResponse{}, err
	}
	freshness, err := publicFreshness(quote.GetFreshness())
	if err != nil {
		return marketQuoteResponse{}, err
	}
	domainQuote := market.Quote{
		AssetID: assetID, QuoteCurrency: quote.GetQuoteCurrency(), Price: market.Decimal(quote.GetPrice()),
		ProviderID: market.ProviderID(quote.GetProviderId()), EventTime: eventTime, ReceivedAt: receivedAt,
		ProcessedAt: processedAt, Freshness: market.Freshness(freshness),
	}
	if err := domainQuote.Validate(); err != nil || quote.GetIsStale() != (domainQuote.Freshness == market.FreshnessStale) {
		return marketQuoteResponse{}, errors.New("market quote response is invalid")
	}
	return marketQuoteResponse{
		AssetID: assetID.String(), QuoteCurrency: quote.GetQuoteCurrency(), Price: quote.GetPrice(), ProviderID: quote.GetProviderId(),
		EventTime: eventTime, ReceivedAt: receivedAt, ProcessedAt: processedAt, Freshness: freshness,
	}, nil
}

func marketCandleFromProto(candle *marketdatav1.Candle) (marketCandleResponse, error) {
	if candle == nil {
		return marketCandleResponse{}, errors.New("market candle response is missing")
	}
	assetID, err := parseMarketAssetID(candle.GetAssetId())
	if err != nil {
		return marketCandleResponse{}, errors.New("market candle response is invalid")
	}
	openTime, err := marketTimestamp(candle.GetOpenTime())
	if err != nil {
		return marketCandleResponse{}, err
	}
	closeTime, err := marketTimestamp(candle.GetCloseTime())
	if err != nil {
		return marketCandleResponse{}, err
	}
	receivedAt, err := marketTimestamp(candle.GetReceivedAt())
	if err != nil {
		return marketCandleResponse{}, err
	}
	processedAt, err := marketTimestamp(candle.GetProcessedAt())
	if err != nil {
		return marketCandleResponse{}, err
	}
	freshness, err := publicFreshness(candle.GetFreshness())
	if err != nil {
		return marketCandleResponse{}, err
	}
	domainCandle := market.Candle{
		AssetID: assetID, QuoteCurrency: candle.GetQuoteCurrency(), Interval: candle.GetInterval(),
		Open: market.Decimal(candle.GetOpen()), High: market.Decimal(candle.GetHigh()), Low: market.Decimal(candle.GetLow()),
		Close: market.Decimal(candle.GetClose()), Volume: market.Decimal(candle.GetVolume()),
		OpenTime: openTime, CloseTime: closeTime, ProviderID: market.ProviderID(candle.GetProviderId()),
		ProviderAssetID: candle.GetProviderAssetId(), ReceivedAt: receivedAt, ProcessedAt: processedAt,
		Freshness: market.Freshness(freshness),
	}
	if err := domainCandle.Validate(); err != nil {
		return marketCandleResponse{}, errors.New("market candle response is invalid")
	}
	return marketCandleResponse{
		AssetID: assetID.String(), QuoteCurrency: candle.GetQuoteCurrency(), Interval: candle.GetInterval(),
		Open: candle.GetOpen(), High: candle.GetHigh(), Low: candle.GetLow(), Close: candle.GetClose(), Volume: candle.GetVolume(),
		OpenTime: openTime, CloseTime: closeTime, ProviderID: candle.GetProviderId(), ProviderAssetID: candle.GetProviderAssetId(),
		ReceivedAt: receivedAt, ProcessedAt: processedAt, Freshness: freshness,
	}, nil
}

func marketMoverFromProto(mover *marketdatav1.Mover) (marketMoverResponse, error) {
	if mover == nil {
		return marketMoverResponse{}, errors.New("market mover response is missing")
	}
	asset, err := marketAssetFromProto(mover.GetAsset())
	if err != nil {
		return marketMoverResponse{}, err
	}
	if mover.GetQuoteCurrency() != market.QuoteCurrencyUSD || mover.GetProviderId() == "" ||
		!market.ProviderID(mover.GetProviderId()).Valid() || !market.ValidProviderAssetID(mover.GetProviderAssetId()) {
		return marketMoverResponse{}, errors.New("market mover response is invalid")
	}
	window := moverWindowString(mover.GetWindow())
	windowDays := 0
	switch window {
	case string(marketread.MoverWindow1D):
		windowDays = 1
	case string(marketread.MoverWindow7D):
		windowDays = 7
	case string(marketread.MoverWindow30D):
		windowDays = 30
	default:
		return marketMoverResponse{}, errors.New("market mover window is invalid")
	}
	latestClose := market.Decimal(mover.GetLatestClose())
	comparisonClose := market.Decimal(mover.GetComparisonClose())
	percentChange := market.Decimal(mover.GetPercentChange())
	for _, value := range []market.Decimal{latestClose, comparisonClose, percentChange} {
		if _, err := market.ParseDecimal(string(value)); err != nil {
			return marketMoverResponse{}, errors.New("market mover decimal is invalid")
		}
	}
	latestOpen, err := marketTimestamp(mover.GetLatestCandleOpenTime())
	if err != nil {
		return marketMoverResponse{}, err
	}
	latestCloseTime, err := marketTimestamp(mover.GetLatestCandleCloseTime())
	if err != nil {
		return marketMoverResponse{}, err
	}
	comparisonOpen, err := marketTimestamp(mover.GetComparisonCandleOpenTime())
	if err != nil {
		return marketMoverResponse{}, err
	}
	comparisonCloseTime, err := marketTimestamp(mover.GetComparisonCandleCloseTime())
	if err != nil {
		return marketMoverResponse{}, err
	}
	receivedAt, err := marketTimestamp(mover.GetReceivedAt())
	if err != nil {
		return marketMoverResponse{}, err
	}
	processedAt, err := marketTimestamp(mover.GetProcessedAt())
	if err != nil {
		return marketMoverResponse{}, err
	}
	freshness, err := publicFreshness(mover.GetFreshness())
	if err != nil {
		return marketMoverResponse{}, err
	}
	if latestCloseTime.Sub(latestOpen) != 24*time.Hour || comparisonCloseTime.Sub(comparisonOpen) != 24*time.Hour ||
		latestOpen.Sub(comparisonOpen) != time.Duration(windowDays)*24*time.Hour || processedAt.Before(receivedAt) {
		return marketMoverResponse{}, errors.New("market mover timestamps are inconsistent")
	}
	return marketMoverResponse{
		Asset: asset, QuoteCurrency: mover.GetQuoteCurrency(), Window: window,
		LatestClose: string(latestClose), ComparisonClose: string(comparisonClose), PercentChange: string(percentChange),
		ProviderID: mover.GetProviderId(), ProviderAssetID: mover.GetProviderAssetId(),
		LatestCandleOpenTime: latestOpen, LatestCandleCloseTime: latestCloseTime,
		ComparisonCandleOpenTime: comparisonOpen, ComparisonCandleCloseTime: comparisonCloseTime,
		ReceivedAt: receivedAt, ProcessedAt: processedAt, Freshness: freshness,
	}, nil
}

func marketTimestamp(value *timestamppb.Timestamp) (time.Time, error) {
	if value == nil || value.CheckValid() != nil {
		return time.Time{}, errors.New("market response timestamp is invalid")
	}
	parsed := value.AsTime().UTC()
	if parsed.IsZero() {
		return time.Time{}, errors.New("market response timestamp is invalid")
	}
	return parsed, nil
}

func publicFreshness(value marketdatav1.Freshness) (string, error) {
	switch value {
	case marketdatav1.Freshness_FRESHNESS_FRESH:
		return string(market.FreshnessFresh), nil
	case marketdatav1.Freshness_FRESHNESS_DELAYED:
		return string(market.FreshnessDelayed), nil
	case marketdatav1.Freshness_FRESHNESS_STALE:
		return string(market.FreshnessStale), nil
	default:
		return "", errors.New("market response freshness is invalid")
	}
}

func writeMarketFault(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, marketgrpc.ErrInvalidRequest):
		writeFault(w, r, apierror.BadRequest, err)
	case errors.Is(err, marketgrpc.ErrNotFound):
		writeFault(w, r, apierror.NotFound, err)
	case errors.Is(err, marketgrpc.ErrUnavailable):
		writeFault(w, r, apierror.ServiceUnavailable, err)
	default:
		writeFault(w, r, apierror.InternalError, err)
	}
}

func writeMarketJSON(w http.ResponseWriter, response any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

type marketOverviewResponse struct {
	QuoteCurrency       string `json:"quote_currency"`
	CanonicalAssetCount uint64 `json:"canonical_asset_count"`
	QuotedAssetCount    uint64 `json:"quoted_asset_count"`
	FreshQuoteCount     uint64 `json:"fresh_quote_count"`
	DelayedQuoteCount   uint64 `json:"delayed_quote_count"`
	StaleQuoteCount     uint64 `json:"stale_quote_count"`
	UnquotedAssetCount  uint64 `json:"unquoted_asset_count"`
	IsStaleCache        bool   `json:"is_stale_cache"`
}

type marketAssetResponse struct {
	ID        string `json:"id"`
	Symbol    string `json:"symbol"`
	Name      string `json:"name"`
	AssetType string `json:"asset_type"`
}

type marketAssetPageResponse struct {
	Assets       []marketAssetResponse `json:"assets"`
	TotalCount   uint64                `json:"total_count"`
	Limit        int                   `json:"limit"`
	Offset       int                   `json:"offset"`
	IsStaleCache bool                  `json:"is_stale_cache"`
}

type marketAssetDetailResponse struct {
	Asset        marketAssetResponse `json:"asset"`
	IsStaleCache bool                `json:"is_stale_cache"`
}

type marketQuoteResponse struct {
	AssetID       string    `json:"asset_id"`
	QuoteCurrency string    `json:"quote_currency"`
	Price         string    `json:"price"`
	ProviderID    string    `json:"provider_id"`
	EventTime     time.Time `json:"event_time"`
	ReceivedAt    time.Time `json:"received_at"`
	ProcessedAt   time.Time `json:"processed_at"`
	Freshness     string    `json:"freshness"`
}

type marketQuoteDetailResponse struct {
	Quote        marketQuoteResponse `json:"quote"`
	IsStaleCache bool                `json:"is_stale_cache"`
}

type marketCandleResponse struct {
	AssetID         string    `json:"asset_id"`
	QuoteCurrency   string    `json:"quote_currency"`
	Interval        string    `json:"interval"`
	Open            string    `json:"open"`
	High            string    `json:"high"`
	Low             string    `json:"low"`
	Close           string    `json:"close"`
	Volume          string    `json:"volume"`
	OpenTime        time.Time `json:"open_time"`
	CloseTime       time.Time `json:"close_time"`
	ProviderID      string    `json:"provider_id"`
	ProviderAssetID string    `json:"provider_asset_id"`
	ReceivedAt      time.Time `json:"received_at"`
	ProcessedAt     time.Time `json:"processed_at"`
	Freshness       string    `json:"freshness"`
}

type marketCandlePageResponse struct {
	Candles      []marketCandleResponse `json:"candles"`
	TotalCount   uint64                 `json:"total_count"`
	Limit        int                    `json:"limit"`
	Offset       int                    `json:"offset"`
	IsStaleCache bool                   `json:"is_stale_cache"`
}

type marketMoverResponse struct {
	Asset                     marketAssetResponse `json:"asset"`
	QuoteCurrency             string              `json:"quote_currency"`
	Window                    string              `json:"window"`
	LatestClose               string              `json:"latest_close"`
	ComparisonClose           string              `json:"comparison_close"`
	PercentChange             string              `json:"percent_change"`
	ProviderID                string              `json:"provider_id"`
	ProviderAssetID           string              `json:"provider_asset_id"`
	LatestCandleOpenTime      time.Time           `json:"latest_candle_open_time"`
	LatestCandleCloseTime     time.Time           `json:"latest_candle_close_time"`
	ComparisonCandleOpenTime  time.Time           `json:"comparison_candle_open_time"`
	ComparisonCandleCloseTime time.Time           `json:"comparison_candle_close_time"`
	ReceivedAt                time.Time           `json:"received_at"`
	ProcessedAt               time.Time           `json:"processed_at"`
	Freshness                 string              `json:"freshness"`
}

type marketMoverPageResponse struct {
	Movers       []marketMoverResponse `json:"movers"`
	TotalCount   uint64                `json:"total_count"`
	Limit        int                   `json:"limit"`
	Offset       int                   `json:"offset"`
	IsStaleCache bool                  `json:"is_stale_cache"`
}
