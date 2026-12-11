package grpcserver

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func TestServeHealthAndGracefulShutdown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveResult := make(chan error, 1)
	go func() {
		serveResult <- Serve(ctx, listener, New(), testLogger())
	}()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dialCancel()
	connection, err := grpc.DialContext(dialCtx, listener.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithBlock())
	if err != nil {
		cancel()
		t.Fatalf("dial gRPC server: %v", err)
	}
	response, err := healthpb.NewHealthClient(connection).Check(dialCtx, &healthpb.HealthCheckRequest{})
	if err != nil {
		_ = connection.Close()
		cancel()
		t.Fatalf("health check: %v", err)
	}
	if response.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Errorf("health status = %s, want SERVING", response.GetStatus())
	}
	if err := connection.Close(); err != nil {
		t.Errorf("close client: %v", err)
	}
	cancel()
	select {
	case err := <-serveResult:
		if err != nil {
			t.Fatalf("serve after cancellation: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("gRPC server did not stop after cancellation")
	}
}

func TestUnaryInterceptorAddsDeadline(t *testing.T) {
	interceptor := deadlineUnaryInterceptor(100 * time.Millisecond)
	called := false
	_, err := interceptor(context.Background(), nil, &grpc.UnaryServerInfo{}, func(ctx context.Context, _ any) (any, error) {
		called = true
		if _, ok := ctx.Deadline(); !ok {
			t.Error("handler context has no deadline")
		}
		return nil, nil
	})
	if err != nil || !called {
		t.Fatalf("interceptor result = %v, called = %t", err, called)
	}
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
