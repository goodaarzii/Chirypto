package marketgrpc

import (
	"context"
	"testing"
	"time"

	marketdatav1 "github.com/goodaarzii/Chirypto/api/proto/marketdata/v1"
	"github.com/goodaarzii/Chirypto/internal/app/marketread"
	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestServerTranslatesCanonicalReadResponses(t *testing.T) {
	assetID := uuid.MustParse("e7ae6a94-1b9f-45a3-b2a2-4513aa092c56")
	now := time.Date(2026, time.December, 17, 12, 30, 0, 0, time.UTC)
	service := &readServiceStub{
		overview: marketread.Overview{
			QuoteCurrency: "USD", CanonicalAssetCount: 1, QuotedAssetCount: 1, FreshQuoteCount: 1,
		},
		page:  marketread.AssetPage{Assets: []market.Asset{{ID: assetID, Symbol: "BTC", Name: "Bitcoin", AssetType: market.AssetTypeCrypto}}, TotalCount: 1},
		asset: market.Asset{ID: assetID, Symbol: "BTC", Name: "Bitcoin", AssetType: market.AssetTypeCrypto},
		quote: market.Quote{
			AssetID: assetID, QuoteCurrency: "USD", Price: "123.450000000000000001", ProviderID: "coinlore.v2",
			EventTime: now, ReceivedAt: now.Add(time.Second), ProcessedAt: now.Add(2 * time.Second), Freshness: market.FreshnessFresh,
		},
		candles: marketread.CandlePage{Candles: []market.Candle{{
			AssetID: assetID, QuoteCurrency: "USD", Interval: "1d", Open: "10.00", High: "12.00", Low: "9.00", Close: "11.00", Volume: "100.000",
			OpenTime: now, CloseTime: now.Add(24 * time.Hour), ProviderID: "coinlore.v2", ProviderAssetID: "btc-id",
			ReceivedAt: now.Add(24 * time.Hour), ProcessedAt: now.Add(24*time.Hour + time.Second), Freshness: market.FreshnessStale,
		}}, TotalCount: 1},
		movers: marketread.MoverPage{Movers: []marketread.Mover{{
			Asset:         market.Asset{ID: assetID, Symbol: "BTC", Name: "Bitcoin", AssetType: market.AssetTypeCrypto},
			QuoteCurrency: "USD", Window: marketread.MoverWindow1D, LatestClose: "11.00", ComparisonClose: "10.00",
			PercentChange: "10.000000", ProviderID: "coinlore.v2", ProviderAssetID: "btc-id",
			LatestCandleOpenTime: now.Add(24 * time.Hour), LatestCandleCloseTime: now.Add(48 * time.Hour),
			ComparisonCandleOpenTime: now, ComparisonCandleCloseTime: now.Add(24 * time.Hour),
			ReceivedAt: now.Add(48*time.Hour + time.Second), ProcessedAt: now.Add(48*time.Hour + 2*time.Second), Freshness: market.FreshnessFresh,
		}}, TotalCount: 1},
		staleCache: true,
	}
	client := newServerTestClient(t, service)

	overview, err := client.GetOverview(context.Background(), &marketdatav1.GetOverviewRequest{QuoteCurrency: "USD"})
	if err != nil {
		t.Fatalf("GetOverview: %v", err)
	}
	if overview.GetCanonicalAssetCount() != 1 || overview.GetFreshQuoteCount() != 1 || !overview.GetIsStaleCache() {
		t.Fatalf("overview = %+v", overview)
	}
	page, err := client.ListAssets(context.Background(), &marketdatav1.ListAssetsRequest{PageSize: 1})
	if err != nil {
		t.Fatalf("ListAssets: %v", err)
	}
	if len(page.GetAssets()) != 1 || page.GetAssets()[0].GetId() != assetID.String() || page.GetTotalCount() != 1 || !page.GetIsStaleCache() {
		t.Fatalf("asset page = %+v", page)
	}
	detail, err := client.GetAsset(context.Background(), &marketdatav1.GetAssetRequest{AssetId: assetID.String()})
	if err != nil || detail.GetAsset().GetSymbol() != "BTC" || !detail.GetIsStaleCache() {
		t.Fatalf("GetAsset response/error = %+v/%v", detail, err)
	}
	quote, err := client.GetQuote(context.Background(), &marketdatav1.GetQuoteRequest{AssetId: assetID.String(), QuoteCurrency: "USD"})
	if err != nil {
		t.Fatalf("GetQuote: %v", err)
	}
	if quote.GetQuote().GetPrice() != "123.450000000000000001" || quote.GetQuote().GetFreshness() != marketdatav1.Freshness_FRESHNESS_FRESH || !quote.GetIsStaleCache() {
		t.Fatalf("quote = %+v", quote.GetQuote())
	}
	candlePage, err := client.GetCandles(context.Background(), &marketdatav1.GetCandlesRequest{
		AssetId: assetID.String(), QuoteCurrency: "USD", Interval: "1d",
		StartTime: timestamppb.New(now), EndTime: timestamppb.New(now.Add(48 * time.Hour)), PageSize: 1,
	})
	if err != nil {
		t.Fatalf("GetCandles: %v", err)
	}
	if len(candlePage.GetCandles()) != 1 || candlePage.GetCandles()[0].GetOpen() != "10.00" || !candlePage.GetIsStaleCache() ||
		candlePage.GetCandles()[0].GetProviderAssetId() != "btc-id" || candlePage.GetCandles()[0].GetFreshness() != marketdatav1.Freshness_FRESHNESS_STALE {
		t.Fatalf("candle response = %+v", candlePage)
	}
	moverPage, err := client.GetMovers(context.Background(), &marketdatav1.GetMoversRequest{
		Direction: marketdatav1.MoverDirection_MOVER_DIRECTION_GAINERS, Window: marketdatav1.MoverWindow_MOVER_WINDOW_1D,
		QuoteCurrency: "USD", PageSize: 1,
	})
	if err != nil {
		t.Fatalf("GetMovers: %v", err)
	}
	if len(moverPage.GetMovers()) != 1 || moverPage.GetMovers()[0].GetPercentChange() != "10.000000" || !moverPage.GetIsStaleCache() ||
		moverPage.GetMovers()[0].GetWindow() != marketdatav1.MoverWindow_MOVER_WINDOW_1D ||
		!moverPage.GetMovers()[0].GetComparisonCandleCloseTime().AsTime().Equal(now.Add(24*time.Hour)) {
		t.Fatalf("mover response = %+v", moverPage)
	}
}

func TestServerMapsInvalidAndMissingResources(t *testing.T) {
	service := &readServiceStub{}
	client := newServerTestClient(t, service)
	if _, err := client.GetAsset(context.Background(), &marketdatav1.GetAssetRequest{AssetId: "not-a-uuid"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid asset ID code = %s, want InvalidArgument", status.Code(err))
	}
	service.err = market.ErrAssetNotFound
	if _, err := client.GetAsset(context.Background(), &marketdatav1.GetAssetRequest{AssetId: uuid.NewString()}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing asset code = %s, want NotFound", status.Code(err))
	}
	service.err = marketread.ErrInvalidRequest
	if _, err := client.GetOverview(context.Background(), &marketdatav1.GetOverviewRequest{QuoteCurrency: "EUR"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid request code = %s, want InvalidArgument", status.Code(err))
	}
	if _, err := client.GetMovers(context.Background(), &marketdatav1.GetMoversRequest{QuoteCurrency: "USD"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unspecified mover parameters code = %s, want InvalidArgument", status.Code(err))
	}
}

type readServiceStub struct {
	overview   marketread.Overview
	page       marketread.AssetPage
	asset      market.Asset
	quote      market.Quote
	err        error
	candles    marketread.CandlePage
	movers     marketread.MoverPage
	staleCache bool
}

func (s *readServiceStub) GetOverview(context.Context, string) (marketread.ReadResult[marketread.Overview], error) {
	return marketread.ReadResult[marketread.Overview]{Value: s.overview, IsStaleCache: s.staleCache}, s.err
}

func (s *readServiceStub) ListAssets(context.Context, string, int, int) (marketread.ReadResult[marketread.AssetPage], error) {
	return marketread.ReadResult[marketread.AssetPage]{Value: s.page, IsStaleCache: s.staleCache}, s.err
}

func (s *readServiceStub) GetAsset(context.Context, uuid.UUID) (marketread.ReadResult[market.Asset], error) {
	return marketread.ReadResult[market.Asset]{Value: s.asset, IsStaleCache: s.staleCache}, s.err
}

func (s *readServiceStub) GetQuote(context.Context, uuid.UUID, string) (marketread.ReadResult[market.Quote], error) {
	return marketread.ReadResult[market.Quote]{Value: s.quote, IsStaleCache: s.staleCache}, s.err
}

func (s *readServiceStub) GetCandles(context.Context, uuid.UUID, string, string, time.Time, time.Time, int, int) (marketread.ReadResult[marketread.CandlePage], error) {
	return marketread.ReadResult[marketread.CandlePage]{Value: s.candles, IsStaleCache: s.staleCache}, s.err
}

func (s *readServiceStub) GetMovers(context.Context, marketread.MoverDirection, marketread.MoverWindow, string, int, int) (marketread.ReadResult[marketread.MoverPage], error) {
	return marketread.ReadResult[marketread.MoverPage]{Value: s.movers, IsStaleCache: s.staleCache}, s.err
}

func newServerTestClient(t *testing.T, service ReadService) marketdatav1.MarketDataServiceClient {
	t.Helper()
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	RegisterServer(server, service)
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	connection := dialInProcess(t, listener)
	return marketdatav1.NewMarketDataServiceClient(connection)
}
