package marketgrpc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	marketdatav1 "github.com/goodaarzii/Chirypto/api/proto/marketdata/v1"
	"github.com/goodaarzii/Chirypto/internal/app/marketread"
	"github.com/goodaarzii/Chirypto/internal/market"
)

type ReadService interface {
	GetOverview(context.Context, string) (marketread.ReadResult[marketread.Overview], error)
	ListAssets(context.Context, string, int, int) (marketread.ReadResult[marketread.AssetPage], error)
	GetAsset(context.Context, uuid.UUID) (marketread.ReadResult[market.Asset], error)
	GetQuote(context.Context, uuid.UUID, string) (marketread.ReadResult[market.Quote], error)
	GetCandles(context.Context, uuid.UUID, string, string, time.Time, time.Time, int, int) (marketread.ReadResult[marketread.CandlePage], error)
	GetMovers(context.Context, marketread.MoverDirection, marketread.MoverWindow, string, int, int) (marketread.ReadResult[marketread.MoverPage], error)
}

type server struct {
	marketdatav1.UnimplementedMarketDataServiceServer
	readService ReadService
}

func RegisterServer(registrar grpc.ServiceRegistrar, service ReadService) {
	marketdatav1.RegisterMarketDataServiceServer(registrar, &server{readService: service})
}

func (s *server) GetOverview(ctx context.Context, request *marketdatav1.GetOverviewRequest) (*marketdatav1.GetOverviewResponse, error) {
	if request == nil {
		return nil, status.Error(codes.InvalidArgument, "request is invalid")
	}
	if s.readService == nil {
		return nil, status.Error(codes.Unavailable, "market data service is unavailable")
	}
	result, err := s.readService.GetOverview(ctx, request.GetQuoteCurrency())
	if err != nil {
		return nil, mapServiceError(ctx, err)
	}
	overview := result.Value
	if overview.CanonicalAssetCount < 0 || overview.QuotedAssetCount < 0 || overview.FreshQuoteCount < 0 ||
		overview.DelayedQuoteCount < 0 || overview.StaleQuoteCount < 0 || overview.UnquotedAssetCount < 0 ||
		overview.QuotedAssetCount > overview.CanonicalAssetCount ||
		overview.FreshQuoteCount+overview.DelayedQuoteCount+overview.StaleQuoteCount != overview.QuotedAssetCount ||
		overview.UnquotedAssetCount+overview.QuotedAssetCount != overview.CanonicalAssetCount {
		return nil, status.Error(codes.Internal, "market overview data is invalid")
	}
	return &marketdatav1.GetOverviewResponse{
		QuoteCurrency: overview.QuoteCurrency, CanonicalAssetCount: uint64(overview.CanonicalAssetCount),
		QuotedAssetCount: uint64(overview.QuotedAssetCount), FreshQuoteCount: uint64(overview.FreshQuoteCount),
		DelayedQuoteCount: uint64(overview.DelayedQuoteCount), StaleQuoteCount: uint64(overview.StaleQuoteCount),
		UnquotedAssetCount: uint64(overview.UnquotedAssetCount), IsStaleCache: result.IsStaleCache,
	}, nil
}

func (s *server) ListAssets(ctx context.Context, request *marketdatav1.ListAssetsRequest) (*marketdatav1.ListAssetsResponse, error) {
	if request == nil || request.GetPageSize() > marketread.MaximumPageSize || request.GetOffset() > marketread.MaximumPageOffset {
		return nil, status.Error(codes.InvalidArgument, "request is invalid")
	}
	if s.readService == nil {
		return nil, status.Error(codes.Unavailable, "market data service is unavailable")
	}
	pageSize := int(request.GetPageSize())
	if pageSize == 0 {
		pageSize = marketread.DefaultPageSize
	}
	result, err := s.readService.ListAssets(ctx, request.GetSearch(), int(request.GetPageSize()), int(request.GetOffset()))
	if err != nil {
		return nil, mapServiceError(ctx, err)
	}
	page := result.Value
	if page.TotalCount < 0 || len(page.Assets) > pageSize || int64(len(page.Assets)) > page.TotalCount {
		return nil, status.Error(codes.Internal, "market asset page is invalid")
	}
	assets := make([]*marketdatav1.Asset, 0, len(page.Assets))
	for _, asset := range page.Assets {
		converted, err := assetToProto(asset)
		if err != nil {
			return nil, status.Error(codes.Internal, "market asset data is invalid")
		}
		assets = append(assets, converted)
	}
	return &marketdatav1.ListAssetsResponse{Assets: assets, TotalCount: uint64(page.TotalCount), IsStaleCache: result.IsStaleCache}, nil
}

func (s *server) GetAsset(ctx context.Context, request *marketdatav1.GetAssetRequest) (*marketdatav1.GetAssetResponse, error) {
	if request == nil {
		return nil, status.Error(codes.InvalidArgument, "request is invalid")
	}
	assetID, err := uuid.Parse(request.GetAssetId())
	if err != nil || assetID == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "asset ID is invalid")
	}
	if s.readService == nil {
		return nil, status.Error(codes.Unavailable, "market data service is unavailable")
	}
	result, err := s.readService.GetAsset(ctx, assetID)
	if err != nil {
		return nil, mapServiceError(ctx, err)
	}
	asset := result.Value
	responseAsset, err := assetToProto(asset)
	if err != nil {
		return nil, status.Error(codes.Internal, "market asset data is invalid")
	}
	return &marketdatav1.GetAssetResponse{Asset: responseAsset, IsStaleCache: result.IsStaleCache}, nil
}

func (s *server) GetQuote(ctx context.Context, request *marketdatav1.GetQuoteRequest) (*marketdatav1.GetQuoteResponse, error) {
	if request == nil {
		return nil, status.Error(codes.InvalidArgument, "request is invalid")
	}
	assetID, err := uuid.Parse(request.GetAssetId())
	if err != nil || assetID == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "asset ID is invalid")
	}
	if s.readService == nil {
		return nil, status.Error(codes.Unavailable, "market data service is unavailable")
	}
	result, err := s.readService.GetQuote(ctx, assetID, request.GetQuoteCurrency())
	if err != nil {
		return nil, mapServiceError(ctx, err)
	}
	quote := result.Value
	if err := quote.Validate(); err != nil || quote.AssetID != assetID || quote.QuoteCurrency != request.GetQuoteCurrency() {
		return nil, status.Error(codes.Internal, "market quote data is invalid")
	}
	freshness, err := freshnessToProto(quote.Freshness)
	if err != nil {
		return nil, status.Error(codes.Internal, "market quote freshness is invalid")
	}
	return &marketdatav1.GetQuoteResponse{Quote: &marketdatav1.Quote{
		AssetId: quote.AssetID.String(), QuoteCurrency: quote.QuoteCurrency, Price: string(quote.Price),
		ProviderId: string(quote.ProviderID), EventTime: timestamppb.New(quote.EventTime.UTC()),
		ReceivedAt: timestamppb.New(quote.ReceivedAt.UTC()), ProcessedAt: timestamppb.New(quote.ProcessedAt.UTC()),
		IsStale: quote.Freshness == market.FreshnessStale, Freshness: freshness,
	}, IsStaleCache: result.IsStaleCache}, nil
}

func (s *server) GetCandles(ctx context.Context, request *marketdatav1.GetCandlesRequest) (*marketdatav1.GetCandlesResponse, error) {
	if request == nil || request.GetStartTime() == nil || request.GetEndTime() == nil ||
		request.GetStartTime().CheckValid() != nil || request.GetEndTime().CheckValid() != nil ||
		request.GetPageSize() > marketread.MaximumPageSize || request.GetOffset() > marketread.MaximumPageOffset {
		return nil, status.Error(codes.InvalidArgument, "request is invalid")
	}
	assetID, err := uuid.Parse(request.GetAssetId())
	if err != nil || assetID == uuid.Nil {
		return nil, status.Error(codes.InvalidArgument, "asset ID is invalid")
	}
	if s.readService == nil {
		return nil, status.Error(codes.Unavailable, "market data service is unavailable")
	}
	result, err := s.readService.GetCandles(ctx, assetID, request.GetQuoteCurrency(), request.GetInterval(),
		request.GetStartTime().AsTime().UTC(), request.GetEndTime().AsTime().UTC(), int(request.GetPageSize()), int(request.GetOffset()))
	if err != nil {
		return nil, mapServiceError(ctx, err)
	}
	page := result.Value
	pageSize := int(request.GetPageSize())
	if pageSize == 0 {
		pageSize = marketread.DefaultCandlePageSize
	}
	if page.TotalCount < 0 || len(page.Candles) > pageSize || int64(len(page.Candles)) > page.TotalCount {
		return nil, status.Error(codes.Internal, "market candle page is invalid")
	}
	candles := make([]*marketdatav1.Candle, 0, len(page.Candles))
	for _, candle := range page.Candles {
		converted, err := candleToProto(candle)
		if err != nil || candle.AssetID != assetID || candle.QuoteCurrency != request.GetQuoteCurrency() || candle.Interval != request.GetInterval() {
			return nil, status.Error(codes.Internal, "market candle data is invalid")
		}
		candles = append(candles, converted)
	}
	return &marketdatav1.GetCandlesResponse{Candles: candles, TotalCount: uint64(page.TotalCount), IsStaleCache: result.IsStaleCache}, nil
}

func (s *server) GetMovers(ctx context.Context, request *marketdatav1.GetMoversRequest) (*marketdatav1.GetMoversResponse, error) {
	if request == nil || request.GetPageSize() > marketread.MaximumPageSize || request.GetOffset() > marketread.MaximumPageOffset {
		return nil, status.Error(codes.InvalidArgument, "request is invalid")
	}
	direction, ok := moverDirectionFromProto(request.GetDirection())
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "mover direction is invalid")
	}
	window, ok := moverWindowFromProto(request.GetWindow())
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "mover window is invalid")
	}
	if s.readService == nil {
		return nil, status.Error(codes.Unavailable, "market data service is unavailable")
	}
	result, err := s.readService.GetMovers(ctx, direction, window, request.GetQuoteCurrency(), int(request.GetPageSize()), int(request.GetOffset()))
	if err != nil {
		return nil, mapServiceError(ctx, err)
	}
	page := result.Value
	pageSize := int(request.GetPageSize())
	if pageSize == 0 {
		pageSize = marketread.DefaultPageSize
	}
	if page.TotalCount < 0 || len(page.Movers) > pageSize || int64(len(page.Movers)) > page.TotalCount {
		return nil, status.Error(codes.Internal, "market mover page is invalid")
	}
	movers := make([]*marketdatav1.Mover, 0, len(page.Movers))
	for _, mover := range page.Movers {
		converted, err := moverToProto(mover)
		if err != nil || mover.Window != window {
			return nil, status.Error(codes.Internal, "market mover data is invalid")
		}
		movers = append(movers, converted)
	}
	return &marketdatav1.GetMoversResponse{Movers: movers, TotalCount: uint64(page.TotalCount), IsStaleCache: result.IsStaleCache}, nil
}

func assetToProto(asset market.Asset) (*marketdatav1.Asset, error) {
	if err := asset.Validate(); err != nil {
		return nil, fmt.Errorf("validate market asset: %w", err)
	}
	return &marketdatav1.Asset{Id: asset.ID.String(), Symbol: asset.Symbol, Name: asset.Name, AssetType: string(asset.AssetType)}, nil
}

func candleToProto(candle market.Candle) (*marketdatav1.Candle, error) {
	if err := candle.Validate(); err != nil {
		return nil, fmt.Errorf("validate market candle: %w", err)
	}
	freshness, err := freshnessToProto(candle.Freshness)
	if err != nil {
		return nil, err
	}
	return &marketdatav1.Candle{
		AssetId: candle.AssetID.String(), QuoteCurrency: candle.QuoteCurrency, Interval: candle.Interval,
		Open: string(candle.Open), High: string(candle.High), Low: string(candle.Low), Close: string(candle.Close), Volume: string(candle.Volume),
		OpenTime: timestamppb.New(candle.OpenTime.UTC()), CloseTime: timestamppb.New(candle.CloseTime.UTC()),
		ProviderId: string(candle.ProviderID), ProviderAssetId: candle.ProviderAssetID,
		ReceivedAt: timestamppb.New(candle.ReceivedAt.UTC()), ProcessedAt: timestamppb.New(candle.ProcessedAt.UTC()), Freshness: freshness,
	}, nil
}

func moverToProto(mover marketread.Mover) (*marketdatav1.Mover, error) {
	asset, err := assetToProto(mover.Asset)
	if err != nil || mover.QuoteCurrency != market.QuoteCurrencyUSD || !mover.ProviderID.Valid() || !market.ValidProviderAssetID(mover.ProviderAssetID) {
		return nil, errors.New("market mover identity is invalid")
	}
	freshness, err := freshnessToProto(mover.Freshness)
	if err != nil {
		return nil, err
	}
	window, ok := moverWindowToProto(mover.Window)
	if !ok {
		return nil, errors.New("market mover window is invalid")
	}
	for _, value := range []time.Time{
		mover.LatestCandleOpenTime, mover.LatestCandleCloseTime, mover.ComparisonCandleOpenTime,
		mover.ComparisonCandleCloseTime, mover.ReceivedAt, mover.ProcessedAt,
	} {
		if value.IsZero() {
			return nil, errors.New("market mover timestamp is missing")
		}
	}
	if _, err := market.ParseDecimal(string(mover.LatestClose)); err != nil {
		return nil, errors.New("market mover latest close is invalid")
	}
	if _, err := market.ParseDecimal(string(mover.ComparisonClose)); err != nil {
		return nil, errors.New("market mover comparison close is invalid")
	}
	if _, err := market.ParseDecimal(string(mover.PercentChange)); err != nil {
		return nil, errors.New("market mover percentage is invalid")
	}
	return &marketdatav1.Mover{
		Asset: asset, QuoteCurrency: mover.QuoteCurrency, Window: window,
		LatestClose: string(mover.LatestClose), ComparisonClose: string(mover.ComparisonClose), PercentChange: string(mover.PercentChange),
		ProviderId: string(mover.ProviderID), ProviderAssetId: mover.ProviderAssetID,
		LatestCandleOpenTime: timestamppb.New(mover.LatestCandleOpenTime.UTC()), LatestCandleCloseTime: timestamppb.New(mover.LatestCandleCloseTime.UTC()),
		ComparisonCandleOpenTime: timestamppb.New(mover.ComparisonCandleOpenTime.UTC()),
		ReceivedAt:               timestamppb.New(mover.ReceivedAt.UTC()), ProcessedAt: timestamppb.New(mover.ProcessedAt.UTC()), Freshness: freshness,
		ComparisonCandleCloseTime: timestamppb.New(mover.ComparisonCandleCloseTime.UTC()),
	}, nil
}

func moverDirectionFromProto(direction marketdatav1.MoverDirection) (marketread.MoverDirection, bool) {
	switch direction {
	case marketdatav1.MoverDirection_MOVER_DIRECTION_GAINERS:
		return marketread.MoverGainers, true
	case marketdatav1.MoverDirection_MOVER_DIRECTION_LOSERS:
		return marketread.MoverLosers, true
	default:
		return "", false
	}
}

func moverWindowFromProto(window marketdatav1.MoverWindow) (marketread.MoverWindow, bool) {
	switch window {
	case marketdatav1.MoverWindow_MOVER_WINDOW_1D:
		return marketread.MoverWindow1D, true
	case marketdatav1.MoverWindow_MOVER_WINDOW_7D:
		return marketread.MoverWindow7D, true
	case marketdatav1.MoverWindow_MOVER_WINDOW_30D:
		return marketread.MoverWindow30D, true
	default:
		return "", false
	}
}

func moverWindowToProto(window marketread.MoverWindow) (marketdatav1.MoverWindow, bool) {
	switch window {
	case marketread.MoverWindow1D:
		return marketdatav1.MoverWindow_MOVER_WINDOW_1D, true
	case marketread.MoverWindow7D:
		return marketdatav1.MoverWindow_MOVER_WINDOW_7D, true
	case marketread.MoverWindow30D:
		return marketdatav1.MoverWindow_MOVER_WINDOW_30D, true
	default:
		return marketdatav1.MoverWindow_MOVER_WINDOW_UNSPECIFIED, false
	}
}

func freshnessToProto(freshness market.Freshness) (marketdatav1.Freshness, error) {
	switch freshness {
	case market.FreshnessFresh:
		return marketdatav1.Freshness_FRESHNESS_FRESH, nil
	case market.FreshnessDelayed:
		return marketdatav1.Freshness_FRESHNESS_DELAYED, nil
	case market.FreshnessStale:
		return marketdatav1.Freshness_FRESHNESS_STALE, nil
	default:
		return marketdatav1.Freshness_FRESHNESS_UNSPECIFIED, errors.New("market freshness is unsupported")
	}
}

func mapServiceError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, marketread.ErrInvalidRequest):
		return status.Error(codes.InvalidArgument, "request is invalid")
	case errors.Is(err, market.ErrAssetNotFound), errors.Is(err, market.ErrQuoteNotFound):
		return status.Error(codes.NotFound, "market resource not found")
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "request canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "request deadline exceeded")
	default:
		if ctx.Err() == context.Canceled {
			return status.Error(codes.Canceled, "request canceled")
		}
		if ctx.Err() == context.DeadlineExceeded {
			return status.Error(codes.DeadlineExceeded, "request deadline exceeded")
		}
		return status.Error(codes.Unavailable, "market data service is unavailable")
	}
}
