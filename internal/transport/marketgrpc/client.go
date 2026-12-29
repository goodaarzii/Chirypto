package marketgrpc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	marketdatav1 "github.com/goodaarzii/Chirypto/api/proto/marketdata/v1"
	"github.com/goodaarzii/Chirypto/internal/platform/config"
	"github.com/goodaarzii/Chirypto/internal/platform/grpcsecurity"
	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/goodaarzii/Chirypto/internal/app/marketread"
	"github.com/goodaarzii/Chirypto/internal/market"
)

const defaultRequestDeadline = 3 * time.Second

var (
	ErrInvalidRequest = errors.New("market data request is invalid")
	ErrNotFound       = errors.New("market data resource not found")
	ErrUnavailable    = errors.New("market data service is unavailable")
)

type Client struct {
	connection *grpc.ClientConn
	service    marketdatav1.MarketDataServiceClient
	deadline   time.Duration
}

func NewClient(address string, environment config.Environment, tlsConfig config.GRPCClientTLSConfig) (*Client, error) {
	if strings.TrimSpace(address) == "" {
		return nil, errors.New("Market Data gRPC address is required")
	}
	if environment == config.Production && !tlsConfig.Enabled() {
		return nil, errors.New("Market Data gRPC mutual TLS is required in production")
	}
	if !tlsConfig.Enabled() && (tlsConfig.RootCAFile != "" || tlsConfig.CertificateFile != "" || tlsConfig.PrivateKeyFile != "") {
		return nil, errors.New("Market Data gRPC mutual TLS configuration is incomplete")
	}
	transportCredentials := insecure.NewCredentials()
	if tlsConfig.Enabled() {
		credentials, err := grpcsecurity.ClientCredentials(tlsConfig)
		if err != nil {
			return nil, fmt.Errorf("load Market Data gRPC mutual TLS credentials: %w", err)
		}
		transportCredentials = credentials
	}
	connection, err := grpc.NewClient(strings.TrimSpace(address),
		grpc.WithTransportCredentials(transportCredentials),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()),
	)
	if err != nil {
		return nil, fmt.Errorf("initialize Market Data gRPC client: %w", err)
	}
	return newClient(connection, defaultRequestDeadline), nil
}

func newClient(connection *grpc.ClientConn, deadline time.Duration) *Client {
	if deadline <= 0 {
		deadline = defaultRequestDeadline
	}
	return &Client{
		connection: connection,
		service:    marketdatav1.NewMarketDataServiceClient(connection),
		deadline:   deadline,
	}
}

func (c *Client) Close() error {
	if c == nil || c.connection == nil {
		return nil
	}
	return c.connection.Close()
}

func (c *Client) Check(ctx context.Context) error {
	if ctx == nil {
		return ErrInvalidRequest
	}
	if c == nil || c.connection == nil {
		return ErrUnavailable
	}
	callCtx, cancel := context.WithTimeout(ctx, c.deadline)
	defer cancel()
	response, err := healthpb.NewHealthClient(c.connection).Check(callCtx, &healthpb.HealthCheckRequest{})
	if err != nil {
		return mapRPCError(callCtx, err)
	}
	if response.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return ErrUnavailable
	}
	return nil
}

func (c *Client) GetOverview(ctx context.Context, request *marketdatav1.GetOverviewRequest) (*marketdatav1.GetOverviewResponse, error) {
	return invoke(c, ctx, func(callCtx context.Context) (*marketdatav1.GetOverviewResponse, error) {
		return c.service.GetOverview(callCtx, request)
	})
}

func (c *Client) ListAssets(ctx context.Context, request *marketdatav1.ListAssetsRequest) (*marketdatav1.ListAssetsResponse, error) {
	return invoke(c, ctx, func(callCtx context.Context) (*marketdatav1.ListAssetsResponse, error) {
		return c.service.ListAssets(callCtx, request)
	})
}

func (c *Client) GetAsset(ctx context.Context, request *marketdatav1.GetAssetRequest) (*marketdatav1.GetAssetResponse, error) {
	return invoke(c, ctx, func(callCtx context.Context) (*marketdatav1.GetAssetResponse, error) {
		return c.service.GetAsset(callCtx, request)
	})
}

func (c *Client) AssetExists(ctx context.Context, assetID string) (bool, error) {
	response, err := c.GetAsset(ctx, &marketdatav1.GetAssetRequest{AssetId: assetID})
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if response == nil || response.GetAsset() == nil || response.GetAsset().GetId() != assetID {
		return false, ErrUnavailable
	}
	return true, nil
}

func (c *Client) GetQuote(ctx context.Context, request *marketdatav1.GetQuoteRequest) (*marketdatav1.GetQuoteResponse, error) {
	return invoke(c, ctx, func(callCtx context.Context) (*marketdatav1.GetQuoteResponse, error) {
		return c.service.GetQuote(callCtx, request)
	})
}

func (c *Client) GetCandles(ctx context.Context, request *marketdatav1.GetCandlesRequest) (*marketdatav1.GetCandlesResponse, error) {
	return invoke(c, ctx, func(callCtx context.Context) (*marketdatav1.GetCandlesResponse, error) {
		return c.service.GetCandles(callCtx, request)
	})
}

func (c *Client) GetDailyReferenceCandle(ctx context.Context, assetID uuid.UUID, providerID market.ProviderID, quoteEventTime time.Time) (market.Candle, bool, error) {
	if assetID == uuid.Nil || !providerID.Valid() || quoteEventTime.IsZero() {
		return market.Candle{}, false, ErrInvalidRequest
	}
	if ctx == nil {
		return market.Candle{}, false, ErrInvalidRequest
	}
	endTime := quoteEventTime.UTC()
	startTime := endTime.Add(-marketread.MaximumCandleHistory)
	request := &marketdatav1.GetCandlesRequest{
		AssetId: assetID.String(), QuoteCurrency: market.QuoteCurrencyUSD, Interval: market.CandleIntervalDaily,
		StartTime: timestamppb.New(startTime), EndTime: timestamppb.New(endTime), PageSize: marketread.MaximumPageSize,
	}
	response, err := c.GetCandles(ctx, request)
	if errors.Is(err, ErrNotFound) {
		return market.Candle{}, false, nil
	}
	if err != nil {
		return market.Candle{}, false, err
	}
	if response == nil || response.GetIsStaleCache() {
		return market.Candle{}, false, nil
	}
	totalCount := response.GetTotalCount()
	page := response
	if totalCount > uint64(len(page.GetCandles())) {
		offset := totalCount - uint64(marketread.MaximumPageSize)
		if totalCount <= uint64(marketread.MaximumPageSize) || offset > uint64(marketread.MaximumPageOffset) {
			return market.Candle{}, false, ErrUnavailable
		}
		request.Offset = uint32(offset)
		page, err = c.GetCandles(ctx, request)
		if err != nil {
			return market.Candle{}, false, err
		}
		if page == nil || page.GetIsStaleCache() {
			return market.Candle{}, false, nil
		}
		if page.GetTotalCount() != totalCount {
			return market.Candle{}, false, ErrUnavailable
		}
	}
	if len(page.GetCandles()) > marketread.MaximumPageSize {
		return market.Candle{}, false, ErrUnavailable
	}
	var selected *market.Candle
	for _, item := range page.GetCandles() {
		candle, err := candleFromProto(item)
		if err != nil || candle.AssetID != assetID || candle.QuoteCurrency != market.QuoteCurrencyUSD ||
			candle.Interval != market.CandleIntervalDaily {
			return market.Candle{}, false, ErrUnavailable
		}
		if candle.ProviderID != providerID || candle.OpenTime.Before(startTime) || candle.OpenTime.After(endTime) || candle.CloseTime.After(endTime) {
			continue
		}
		if selected == nil || candle.CloseTime.After(selected.CloseTime) {
			selected = &candle
			continue
		}
		if candle.CloseTime.Equal(selected.CloseTime) && candle.ProviderAssetID != selected.ProviderAssetID {
			return market.Candle{}, false, nil
		}
	}
	if selected == nil {
		return market.Candle{}, false, nil
	}
	return *selected, true, nil
}

func candleFromProto(value *marketdatav1.Candle) (market.Candle, error) {
	if value == nil || value.GetOpenTime() == nil || value.GetCloseTime() == nil ||
		value.GetReceivedAt() == nil || value.GetProcessedAt() == nil ||
		value.GetOpenTime().CheckValid() != nil || value.GetCloseTime().CheckValid() != nil ||
		value.GetReceivedAt().CheckValid() != nil || value.GetProcessedAt().CheckValid() != nil {
		return market.Candle{}, ErrUnavailable
	}
	freshness, err := freshnessFromProto(value.GetFreshness())
	if err != nil {
		return market.Candle{}, err
	}
	assetID, err := uuid.Parse(value.GetAssetId())
	if err != nil {
		return market.Candle{}, ErrUnavailable
	}
	candle := market.Candle{
		AssetID: assetID, QuoteCurrency: value.GetQuoteCurrency(), Interval: value.GetInterval(),
		Open: market.Decimal(value.GetOpen()), High: market.Decimal(value.GetHigh()), Low: market.Decimal(value.GetLow()),
		Close: market.Decimal(value.GetClose()), Volume: market.Decimal(value.GetVolume()),
		OpenTime: value.GetOpenTime().AsTime().UTC(), CloseTime: value.GetCloseTime().AsTime().UTC(),
		ProviderID: market.ProviderID(value.GetProviderId()), ProviderAssetID: value.GetProviderAssetId(),
		ReceivedAt: value.GetReceivedAt().AsTime().UTC(), ProcessedAt: value.GetProcessedAt().AsTime().UTC(),
		Freshness: freshness,
	}
	if err := candle.Validate(); err != nil {
		return market.Candle{}, ErrUnavailable
	}
	return candle, nil
}

func freshnessFromProto(value marketdatav1.Freshness) (market.Freshness, error) {
	switch value {
	case marketdatav1.Freshness_FRESHNESS_FRESH:
		return market.FreshnessFresh, nil
	case marketdatav1.Freshness_FRESHNESS_DELAYED:
		return market.FreshnessDelayed, nil
	case marketdatav1.Freshness_FRESHNESS_STALE:
		return market.FreshnessStale, nil
	default:
		return "", ErrUnavailable
	}
}

func (c *Client) GetMovers(ctx context.Context, request *marketdatav1.GetMoversRequest) (*marketdatav1.GetMoversResponse, error) {
	return invoke(c, ctx, func(callCtx context.Context) (*marketdatav1.GetMoversResponse, error) {
		return c.service.GetMovers(callCtx, request)
	})
}

func invoke[T any](c *Client, ctx context.Context, call func(context.Context) (T, error)) (T, error) {
	var zero T
	if ctx == nil {
		return zero, ErrInvalidRequest
	}
	if c == nil || c.service == nil {
		return zero, ErrUnavailable
	}
	callCtx, cancel := context.WithTimeout(ctx, c.deadline)
	defer cancel()
	response, err := call(callCtx)
	if err != nil {
		return zero, mapRPCError(callCtx, err)
	}
	return response, nil
}

func mapRPCError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	switch status.Code(err) {
	case codes.InvalidArgument:
		return ErrInvalidRequest
	case codes.NotFound:
		return ErrNotFound
	default:
		return ErrUnavailable
	}
}
