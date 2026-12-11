package runtime

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/goodaarzii/Chirypto/internal/platform/config"
	"github.com/goodaarzii/Chirypto/internal/platform/grpcserver"
	"github.com/goodaarzii/Chirypto/internal/platform/health"
	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
	"github.com/goodaarzii/Chirypto/internal/platform/httpserver"
	"github.com/goodaarzii/Chirypto/internal/platform/logging"
	"github.com/goodaarzii/Chirypto/internal/platform/messaging"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres"
	"github.com/goodaarzii/Chirypto/internal/platform/rediscache"
	"github.com/goodaarzii/Chirypto/internal/platform/telemetry"
)

func Run(ctx context.Context, service config.Service) (runErr error) {
	cfg, err := config.LoadFor(service)
	if err != nil {
		return err
	}

	logger := logging.New(string(service), cfg)
	logger.InfoContext(ctx, "service starting", "http_address", cfg.HTTPAddress)
	provider, err := telemetry.Setup(ctx, string(service), string(cfg.Environment))
	if err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := provider.Shutdown(shutdownCtx); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("shutdown OpenTelemetry provider: %w", err))
		}
	}()

	checks := make([]health.Check, 0, 3)
	closers := make([]func() error, 0, 3)
	defer func() {
		for i := len(closers) - 1; i >= 0; i-- {
			if err := closers[i](); err != nil {
				runErr = errors.Join(runErr, err)
			}
		}
	}()

	if cfg.DatabaseURL != "" {
		pool, err := postgres.NewPool(ctx, cfg.DatabaseURL, postgres.DefaultSettings())
		if err != nil {
			return fmt.Errorf("initialize PostgreSQL dependency: %w", err)
		}
		closers = append(closers, func() error {
			pool.Close()
			return nil
		})
		checks = append(checks, health.Check{Name: "postgresql", Run: pool.Ping})
	} else if service != config.Realtime {
		checks = append(checks, unconfiguredDependencyCheck("postgresql"))
	}
	if cfg.RedisURL != "" {
		client, err := rediscache.NewClient(ctx, cfg.RedisURL, rediscache.DefaultSettings())
		if err != nil {
			return fmt.Errorf("initialize Redis dependency: %w", err)
		}
		closers = append(closers, client.Close)
		checks = append(checks, health.Check{Name: "redis", Run: client.Check})
	} else if service == config.API || service == config.MarketData {
		checks = append(checks, unconfiguredDependencyCheck("redis"))
	}
	if cfg.NATSURL != "" {
		client, err := messaging.NewNATSClient(ctx, string(service), cfg.NATSURL, messaging.DefaultSettings())
		if err != nil {
			return fmt.Errorf("initialize NATS dependency: %w", err)
		}
		closers = append(closers, client.Close)
		checks = append(checks, health.Check{Name: "nats", Run: client.Check})
	} else {
		checks = append(checks, unconfiguredDependencyCheck("nats"))
	}

	handler := otelhttp.NewHandler(
		httpmiddleware.Middleware(logger, health.NewHandler(logger, checks...)),
		"http.server",
	)
	servers := []func(context.Context) error{
		func(serverCtx context.Context) error {
			return httpserver.Run(serverCtx, cfg.HTTPAddress, handler, logger)
		},
	}
	if service == config.MarketData {
		grpc := grpcserver.New()
		servers = append(servers, func(serverCtx context.Context) error {
			return grpcserver.Run(serverCtx, cfg.GRPCAddress, grpc, logger)
		})
	}
	return serveConcurrently(ctx, servers)
}

func unconfiguredDependencyCheck(name string) health.Check {
	return health.Check{
		Name: name,
		Run: func(context.Context) error {
			return fmt.Errorf("%s connection is not configured", name)
		},
	}
}

func serveConcurrently(ctx context.Context, servers []func(context.Context) error) error {
	serverCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan error, len(servers))
	for _, serve := range servers {
		go func(serve func(context.Context) error) {
			results <- serve(serverCtx)
		}(serve)
	}

	var resultErr error
	for range servers {
		err := <-results
		if err != nil {
			resultErr = errors.Join(resultErr, err)
		} else if ctx.Err() == nil {
			resultErr = errors.Join(resultErr, errors.New("service server stopped unexpectedly"))
		}
		cancel()
	}
	return resultErr
}
