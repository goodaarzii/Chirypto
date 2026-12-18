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
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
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
	connection, err := grpc.NewClient(strings.TrimSpace(address), grpc.WithTransportCredentials(transportCredentials))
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
