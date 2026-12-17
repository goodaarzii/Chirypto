package marketgrpc

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	marketdatav1 "github.com/goodaarzii/Chirypto/api/proto/marketdata/v1"
	"github.com/goodaarzii/Chirypto/internal/platform/config"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestClientRoundTripsExactQuoteMetadata(t *testing.T) {
	eventTime := time.Date(2026, time.December, 17, 12, 30, 0, 0, time.UTC)
	receivedAt := eventTime.Add(time.Second)
	processedAt := receivedAt.Add(time.Second)
	deadlines := make(chan time.Duration, 1)
	client := newInProcessClient(t, &roundTripServer{
		quote: &marketdatav1.Quote{
			AssetId:       "e7ae6a94-1b9f-45a3-b2a2-4513aa092c56",
			QuoteCurrency: "USD",
			Price:         "123.450000000000000001",
			ProviderId:    "coinlore.v2",
			EventTime:     timestamppb.New(eventTime),
			ReceivedAt:    timestamppb.New(receivedAt),
			ProcessedAt:   timestamppb.New(processedAt),
			IsStale:       true,
			Freshness:     marketdatav1.Freshness_FRESHNESS_STALE,
		},
		isStaleCache: true,
		deadlines:    deadlines,
	})

	response, err := client.GetQuote(context.Background(), &marketdatav1.GetQuoteRequest{
		AssetId:       "e7ae6a94-1b9f-45a3-b2a2-4513aa092c56",
		QuoteCurrency: "USD",
	})
	if err != nil {
		t.Fatalf("GetQuote: %v", err)
	}
	if response.GetQuote().GetPrice() != "123.450000000000000001" {
		t.Errorf("price = %q, want exact decimal string", response.GetQuote().GetPrice())
	}
	if response.GetQuote().GetProviderId() != "coinlore.v2" || response.GetQuote().GetFreshness() != marketdatav1.Freshness_FRESHNESS_STALE {
		t.Errorf("provider/freshness = %q/%s", response.GetQuote().GetProviderId(), response.GetQuote().GetFreshness())
	}
	if !response.GetIsStaleCache() || !response.GetQuote().GetIsStale() {
		t.Error("quote or response did not preserve stale state")
	}
	if !response.GetQuote().GetEventTime().AsTime().Equal(eventTime) ||
		!response.GetQuote().GetReceivedAt().AsTime().Equal(receivedAt) ||
		!response.GetQuote().GetProcessedAt().AsTime().Equal(processedAt) {
		t.Error("quote source timestamps did not round-trip")
	}
	select {
	case remaining := <-deadlines:
		if remaining <= 0 || remaining > defaultRequestDeadline {
			t.Errorf("remaining request deadline = %s, want a positive value no greater than %s", remaining, defaultRequestDeadline)
		}
	default:
		t.Fatal("server did not observe a bounded client deadline")
	}
}

func TestClientUsesBoundedDeadlineAndMapsFailures(t *testing.T) {
	client := newInProcessClient(t, &deadlineServer{})
	client.deadline = 25 * time.Millisecond

	started := time.Now()
	_, err := client.GetOverview(context.Background(), &marketdatav1.GetOverviewRequest{QuoteCurrency: "USD"})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("GetOverview error = %v, want stable unavailable error", err)
	}
	if time.Since(started) > time.Second {
		t.Fatalf("bounded query took %s, want less than 1s", time.Since(started))
	}
}

func TestMapRPCErrorUsesStableErrors(t *testing.T) {
	tests := []struct {
		name string
		code codes.Code
		want error
	}{
		{name: "invalid argument", code: codes.InvalidArgument, want: ErrInvalidRequest},
		{name: "not found", code: codes.NotFound, want: ErrNotFound},
		{name: "unavailable", code: codes.Unavailable, want: ErrUnavailable},
		{name: "internal", code: codes.Internal, want: ErrUnavailable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := mapRPCError(context.Background(), status.Error(test.code, "sensitive infrastructure details"))
			if !errors.Is(got, test.want) {
				t.Fatalf("mapped error = %v, want %v", got, test.want)
			}
			if strings.Contains(got.Error(), "sensitive infrastructure details") {
				t.Fatalf("mapped error exposed gRPC details: %v", got)
			}
		})
	}
}

func TestNewClientRejectsProductionPlaintext(t *testing.T) {
	if _, err := NewClient("marketdata:9090", config.Production, config.GRPCClientTLSConfig{}); err == nil {
		t.Fatal("production client accepted plaintext gRPC transport")
	}
}

func TestRegisterServerRegistersReadService(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	RegisterServer(server, nil)
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	connection := dialInProcess(t, listener)
	response, err := marketdatav1.NewMarketDataServiceClient(connection).GetOverview(context.Background(), &marketdatav1.GetOverviewRequest{})
	if response != nil || status.Code(err) != codes.Unavailable {
		t.Fatalf("registered service without a repository response/error = %v/%v, want unavailable", response, err)
	}
}

type roundTripServer struct {
	marketdatav1.UnimplementedMarketDataServiceServer
	quote        *marketdatav1.Quote
	isStaleCache bool
	deadlines    chan time.Duration
}

func (s *roundTripServer) GetQuote(ctx context.Context, _ *marketdatav1.GetQuoteRequest) (*marketdatav1.GetQuoteResponse, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil, status.Error(codes.Internal, "request deadline missing")
	}
	s.deadlines <- time.Until(deadline)
	return &marketdatav1.GetQuoteResponse{Quote: s.quote, IsStaleCache: s.isStaleCache}, nil
}

type deadlineServer struct {
	marketdatav1.UnimplementedMarketDataServiceServer
}

func (deadlineServer) GetOverview(ctx context.Context, _ *marketdatav1.GetOverviewRequest) (*marketdatav1.GetOverviewResponse, error) {
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

func newInProcessClient(t *testing.T, implementation marketdatav1.MarketDataServiceServer) *Client {
	t.Helper()
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	marketdatav1.RegisterMarketDataServiceServer(server, implementation)
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	connection := dialInProcess(t, listener)
	client := newClient(connection, defaultRequestDeadline)
	t.Cleanup(func() {
		_ = client.Close()
	})
	return client
}

func dialInProcess(t *testing.T, listener *bufconn.Listener) *grpc.ClientConn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	connection, err := grpc.DialContext(ctx, "passthrough:///in-process",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
	if err != nil {
		t.Fatalf("dial in-process gRPC service: %v", err)
	}
	t.Cleanup(func() {
		_ = connection.Close()
	})
	return connection
}
