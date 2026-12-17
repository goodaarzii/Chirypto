package grpcserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const (
	maxRequestDuration    = 15 * time.Second
	gracefulShutdownLimit = 10 * time.Second
)

func New(options ...grpc.ServerOption) *grpc.Server {
	serverOptions := []grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.MaxConcurrentStreams(100),
		grpc.ChainUnaryInterceptor(deadlineUnaryInterceptor(maxRequestDuration)),
		grpc.ChainStreamInterceptor(deadlineStreamInterceptor(maxRequestDuration)),
	}
	serverOptions = append(serverOptions, options...)
	server := grpc.NewServer(serverOptions...)
	healthServer := health.NewServer()
	healthpb.RegisterHealthServer(server, healthServer)
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	return server
}

func Run(ctx context.Context, address string, server *grpc.Server, logger *slog.Logger) error {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("listen gRPC: %w", err)
	}
	return Serve(ctx, listener, server, logger)
}

func Serve(ctx context.Context, listener net.Listener, server *grpc.Server, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	logger.InfoContext(ctx, "gRPC server started", "address", listener.Addr().String())
	serveResult := make(chan error, 1)
	go func() {
		serveResult <- server.Serve(listener)
	}()

	select {
	case err := <-serveResult:
		if errors.Is(err, grpc.ErrServerStopped) {
			return nil
		}
		return fmt.Errorf("serve gRPC: %w", err)
	case <-ctx.Done():
		stopped := make(chan struct{})
		go func() {
			server.GracefulStop()
			close(stopped)
		}()

		shutdownTimer := time.NewTimer(gracefulShutdownLimit)
		select {
		case <-stopped:
			if !shutdownTimer.Stop() {
				select {
				case <-shutdownTimer.C:
				default:
				}
			}
		case <-shutdownTimer.C:
			server.Stop()
			<-stopped
		}
		serveErr := <-serveResult
		if serveErr != nil && !errors.Is(serveErr, grpc.ErrServerStopped) {
			return fmt.Errorf("serve gRPC during shutdown: %w", serveErr)
		}
		logger.Info("gRPC server stopped")
		return nil
	}
}

func deadlineUnaryInterceptor(limit time.Duration) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		deadlineCtx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		return handler(deadlineCtx, request)
	}
}

func deadlineStreamInterceptor(limit time.Duration) grpc.StreamServerInterceptor {
	return func(server any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		deadlineCtx, cancel := context.WithTimeout(stream.Context(), limit)
		defer cancel()
		return handler(server, &deadlineServerStream{ServerStream: stream, ctx: deadlineCtx})
	}
}

type deadlineServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *deadlineServerStream) Context() context.Context {
	return s.ctx
}
