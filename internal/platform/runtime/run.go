package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"

	appalert "github.com/goodaarzii/Chirypto/internal/app/alert"
	appalertworker "github.com/goodaarzii/Chirypto/internal/app/alertworker"
	appidentity "github.com/goodaarzii/Chirypto/internal/app/identity"
	"github.com/goodaarzii/Chirypto/internal/app/identity/password"
	"github.com/goodaarzii/Chirypto/internal/app/marketread"
	realtimeapp "github.com/goodaarzii/Chirypto/internal/app/realtime"
	appwatchlist "github.com/goodaarzii/Chirypto/internal/app/watchlist"
	"github.com/goodaarzii/Chirypto/internal/market"
	"github.com/goodaarzii/Chirypto/internal/market/coinlore"
	"github.com/goodaarzii/Chirypto/internal/market/ingest"
	"github.com/goodaarzii/Chirypto/internal/platform/authjwt"
	"github.com/goodaarzii/Chirypto/internal/platform/config"
	"github.com/goodaarzii/Chirypto/internal/platform/grpcsecurity"
	"github.com/goodaarzii/Chirypto/internal/platform/grpcserver"
	"github.com/goodaarzii/Chirypto/internal/platform/health"
	"github.com/goodaarzii/Chirypto/internal/platform/httpmiddleware"
	"github.com/goodaarzii/Chirypto/internal/platform/httpserver"
	"github.com/goodaarzii/Chirypto/internal/platform/logging"
	"github.com/goodaarzii/Chirypto/internal/platform/messaging"
	"github.com/goodaarzii/Chirypto/internal/platform/observability"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/alertrepo"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/alertworkerrepo"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/identityrepo"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/marketleader"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/marketrepo"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/watchlistrepo"
	"github.com/goodaarzii/Chirypto/internal/platform/rediscache"
	"github.com/goodaarzii/Chirypto/internal/platform/refreshtoken"
	"github.com/goodaarzii/Chirypto/internal/platform/telemetry"
	apprealtime "github.com/goodaarzii/Chirypto/internal/realtime"
	"github.com/goodaarzii/Chirypto/internal/transport/httpapi"
	"github.com/goodaarzii/Chirypto/internal/transport/marketgrpc"
	transportrealtime "github.com/goodaarzii/Chirypto/internal/transport/realtime"
)

func Run(ctx context.Context, service config.Service) (runErr error) {
	cfg, err := config.LoadFor(service)
	if err != nil {
		return err
	}

	logger := logging.New(string(service), cfg)
	logger.InfoContext(ctx, "service starting", "http_address", cfg.HTTPAddress)
	provider, err := telemetry.Setup(ctx, string(service), string(cfg.Environment), cfg.OTLPTraceEndpoint)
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
	var apiMetrics *observability.API
	var apiMetricsHandler http.Handler
	var alertWorkerMetrics *observability.AlertWorker
	var alertWorkerMetricsHandler http.Handler
	var marketMetrics *observability.MarketData
	var marketMetricsHandler http.Handler
	var realtimeMetrics *observability.Realtime
	var realtimeMetricsHandler http.Handler
	var identityRepository appidentity.Repository
	var alertRepository *alertrepo.Repository
	var alertWorkerRepository *alertworkerrepo.Repository
	var watchlistRepository *watchlistrepo.Repository
	var marketReadService *marketread.Service
	var marketReadCache marketread.Cache
	var marketOutboxRepository *marketrepo.Repository
	var marketPollLeader *marketleader.Leader
	var natsClient *messaging.Client
	var realtimeMarketDataClient *marketgrpc.Client
	var alertWorkerMarketDataClient *marketgrpc.Client
	var realtimeUserAssetLimiter transportrealtime.UserAssetLimiter
	var browserTicketStore realtimeapp.BrowserTicketStore
	var browserTicketService *realtimeapp.BrowserTicketService
	var browserCSRFStore httpapi.BrowserCSRFStore
	var realtimeHub *apprealtime.Hub
	var rateLimiter httpapi.RateLimiter
	if service == config.Realtime {
		realtimeHub = apprealtime.NewHub()
	}
	defer func() {
		for i := len(closers) - 1; i >= 0; i-- {
			if err := closers[i](); err != nil {
				runErr = errors.Join(runErr, err)
			}
		}
	}()
	if service == config.MarketData {
		marketMetrics, marketMetricsHandler, err = observability.NewMarketData()
		if err != nil {
			return fmt.Errorf("initialize Market Data metrics: %w", err)
		}
		closers = append(closers, func() error {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := marketMetrics.Shutdown(shutdownCtx); err != nil {
				return fmt.Errorf("shutdown Market Data metrics: %w", err)
			}
			return nil
		})
	}
	if service == config.API {
		apiMetrics, apiMetricsHandler, err = observability.NewAPI()
		if err != nil {
			return fmt.Errorf("initialize API metrics: %w", err)
		}
		closers = append(closers, func() error {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := apiMetrics.Shutdown(shutdownCtx); err != nil {
				return fmt.Errorf("shutdown API metrics: %w", err)
			}
			return nil
		})
	}
	if service == config.AlertWorker {
		alertWorkerMetrics, alertWorkerMetricsHandler, err = observability.NewAlertWorker()
		if err != nil {
			return fmt.Errorf("initialize Alert Worker metrics: %w", err)
		}
		closers = append(closers, func() error {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := alertWorkerMetrics.Shutdown(shutdownCtx); err != nil {
				return fmt.Errorf("shutdown Alert Worker metrics: %w", err)
			}
			return nil
		})
	}
	if service == config.Realtime {
		realtimeMetrics, realtimeMetricsHandler, err = observability.NewRealtime()
		if err != nil {
			return fmt.Errorf("initialize Realtime metrics: %w", err)
		}
		closers = append(closers, func() error {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := realtimeMetrics.Shutdown(shutdownCtx); err != nil {
				return fmt.Errorf("shutdown Realtime metrics: %w", err)
			}
			return nil
		})
	}

	if cfg.DatabaseURL != "" {
		var pool *pgxpool.Pool
		if service == config.MarketData {
			pool, err = postgres.NewPoolWithoutPing(ctx, cfg.DatabaseURL, postgres.DefaultSettings())
		} else {
			pool, err = postgres.NewPool(ctx, cfg.DatabaseURL, postgres.DefaultSettings())
		}
		if err != nil {
			return fmt.Errorf("initialize PostgreSQL dependency: %w", err)
		}
		closers = append(closers, func() error {
			pool.Close()
			return nil
		})
		checks = append(checks, health.Check{Name: "postgresql", Run: pool.Ping})
		if service == config.API {
			identityRepository, err = identityrepo.New(pool)
			if err != nil {
				return fmt.Errorf("initialize identity repository: %w", err)
			}
			watchlistRepository, err = watchlistrepo.New(pool)
			if err != nil {
				return fmt.Errorf("initialize watchlist repository: %w", err)
			}
			alertRepository, err = alertrepo.New(pool)
			if err != nil {
				return fmt.Errorf("initialize alert repository: %w", err)
			}
		}
		if service == config.AlertWorker {
			alertWorkerRepository, err = alertworkerrepo.New(pool)
			if err != nil {
				return fmt.Errorf("initialize Alert Worker repository: %w", err)
			}
		}
		if service == config.MarketData {
			marketOutboxRepository, err = marketrepo.New(pool)
			if err != nil {
				return fmt.Errorf("initialize market data repository: %w", err)
			}
			if cfg.MarketDataPollEnabled {
				marketPollLeader, err = marketleader.New(pool)
				if err != nil {
					return fmt.Errorf("initialize market data poll leadership: %w", err)
				}
			}
		}
	} else if service != config.Realtime {
		checks = append(checks, unconfiguredDependencyCheck("postgresql"))
	}
	if cfg.RedisURL != "" {
		var client *rediscache.Client
		if service == config.MarketData {
			client, err = rediscache.NewClientWithoutPing(cfg.RedisURL, rediscache.DefaultSettings())
		} else {
			client, err = rediscache.NewClient(ctx, cfg.RedisURL, rediscache.DefaultSettings())
		}
		if err != nil {
			return fmt.Errorf("initialize Redis dependency: %w", err)
		}
		closers = append(closers, client.Close)
		checks = append(checks, health.Check{Name: "redis", Run: client.Check})
		if service == config.API {
			rateLimiter = client
			browserTicketStore = client
			browserCSRFStore = client
		} else if service == config.MarketData {
			marketReadCache = client
		} else if service == config.Realtime {
			realtimeUserAssetLimiter = client
			browserTicketStore = client
		}
	} else if service == config.API || service == config.MarketData || service == config.Realtime {
		checks = append(checks, unconfiguredDependencyCheck("redis"))
	}
	if browserTicketStore != nil {
		browserTicketService, err = realtimeapp.NewBrowserTicketService(browserTicketStore, time.Now)
		if err != nil {
			return fmt.Errorf("initialize browser WebSocket ticket service: %w", err)
		}
	}
	if service == config.MarketData && marketOutboxRepository != nil {
		marketReadService, err = marketread.New(marketOutboxRepository, time.Now, marketReadCache, marketMetrics)
		if err != nil {
			return fmt.Errorf("initialize market read service: %w", err)
		}
	}
	if cfg.NATSURL != "" {
		var natsObserver messaging.NATSObserver
		switch service {
		case config.API:
			natsObserver = apiMetrics
		case config.MarketData:
			natsObserver = marketMetrics
		case config.Realtime:
			natsObserver = realtimeMetrics
		case config.AlertWorker:
			natsObserver = alertWorkerMetrics
		}
		client, err := messaging.NewNATSClient(ctx, string(service), cfg.NATSURL, messaging.DefaultSettings(), natsObserver)
		if err != nil {
			return fmt.Errorf("initialize NATS dependency: %w", err)
		}
		natsClient = client
		closers = append(closers, client.Close)
		checks = append(checks, health.Check{Name: "nats", Run: client.Check})
	} else {
		checks = append(checks, unconfiguredDependencyCheck("nats"))
	}
	if service == config.Realtime && natsClient != nil {
		unsubscribe, err := natsClient.Subscribe(ctx, messaging.MarketQuoteUpdatedSubject, func(messageCtx context.Context, body []byte) {
			quote, err := apprealtime.DecodeQuoteEvent(body)
			if err != nil {
				logger.WarnContext(messageCtx, "discarding invalid market quote event", "error_category", logging.SafeErrorCategory(err))
				return
			}
			if err := realtimeHub.Publish(quote); err != nil {
				logger.WarnContext(messageCtx, "discarding market quote event", "error_category", logging.SafeErrorCategory(err))
			}
		})
		if err != nil {
			return fmt.Errorf("initialize realtime quote subscription: %w", err)
		}
		closers = append(closers, unsubscribe)
	}
	if service == config.Realtime {
		realtimeMarketDataClient, err = marketgrpc.NewClient(cfg.MarketDataGRPCAddress, cfg.Environment, cfg.MarketDataGRPCClientTLS)
		if err != nil {
			return fmt.Errorf("initialize Realtime Market Data gRPC client: %w", err)
		}
		closers = append(closers, realtimeMarketDataClient.Close)
		checks = append(checks, health.Check{Name: "marketdata", Run: realtimeMarketDataClient.Check})
	}
	if service == config.AlertWorker {
		alertWorkerMarketDataClient, err = marketgrpc.NewClient(cfg.MarketDataGRPCAddress, cfg.Environment, cfg.MarketDataGRPCClientTLS)
		if err != nil {
			return fmt.Errorf("initialize Alert Worker Market Data gRPC client: %w", err)
		}
		closers = append(closers, alertWorkerMarketDataClient.Close)
		checks = append(checks, health.Check{Name: "marketdata", Run: alertWorkerMarketDataClient.Check})
	}

	router := http.NewServeMux()
	router.Handle("/health/", health.NewHandler(logger, checks...))
	if service == config.API {
		marketDataClient, err := marketgrpc.NewClient(cfg.MarketDataGRPCAddress, cfg.Environment, cfg.MarketDataGRPCClientTLS)
		if err != nil {
			return fmt.Errorf("initialize Market Data gRPC client: %w", err)
		}
		closers = append(closers, marketDataClient.Close)
		httpapi.NewMarketHandler(marketDataClient, cfg.MarketDataPublicDisplayEnabled, rateLimiter, cfg.TrustedProxyCIDRs).RegisterRoutes(router)
		var authService httpapi.AuthService
		var alertService httpapi.AlertService
		var watchlistService httpapi.WatchlistService
		if identityRepository != nil {
			var accessTokens appidentity.AccessTokens
			if len(cfg.AuthJWT.SigningKey) > 0 {
				manager, err := authjwt.New(cfg.AuthJWT.ActiveKeyID, cfg.AuthJWT.SigningKey, cfg.AuthJWT.VerificationKeys)
				if err != nil {
					return fmt.Errorf("initialize JWT manager: %w", err)
				}
				accessTokens = manager
			} else {
				manager, err := authjwt.NewEphemeral()
				if err != nil {
					return err
				}
				accessTokens = manager
			}
			var refreshDeriver appidentity.RefreshTokenDeriver
			if len(cfg.RefreshTokenKeys.Keys) > 0 {
				deriver, err := refreshtoken.New(cfg.RefreshTokenKeys.ActiveKeyID, cfg.RefreshTokenKeys.Keys)
				if err != nil {
					return fmt.Errorf("initialize refresh-token derivation keys: %w", err)
				}
				refreshDeriver = deriver
			} else {
				deriver, err := refreshtoken.NewEphemeral()
				if err != nil {
					return err
				}
				refreshDeriver = deriver
			}
			hasher, err := password.New(password.DefaultParameters())
			if err != nil {
				return fmt.Errorf("initialize password hasher: %w", err)
			}
			service, err := appidentity.NewService(identityRepository, hasher, accessTokens, refreshDeriver, time.Now)
			if err != nil {
				return fmt.Errorf("initialize identity service: %w", err)
			}
			authService = service
		}
		if watchlistRepository != nil {
			service, err := appwatchlist.NewService(watchlistRepository, time.Now)
			if err != nil {
				return fmt.Errorf("initialize watchlist service: %w", err)
			}
			watchlistService = service
		}
		if alertRepository != nil {
			service, err := appalert.NewService(alertRepository, marketDataClient, time.Now)
			if err != nil {
				return fmt.Errorf("initialize alert service: %w", err)
			}
			alertService = service
		}
		authHandler := httpapi.NewAuthHandlerWithBrowserSessionsAndTrustedProxies(
			authService, rateLimiter, browserTicketService, cfg.BrowserAllowedOrigins, browserCSRFStore, cfg.TrustedProxyCIDRs,
		)
		authHandler.RegisterRoutes(router)
		httpapi.NewWatchlistHandler(watchlistService, marketDataClient, rateLimiter).RegisterRoutes(router, authHandler)
		httpapi.NewAlertHandler(alertService, rateLimiter).RegisterRoutes(router, authHandler)
	}
	if service == config.MarketData && cfg.Environment == config.Development {
		httpapi.NewMarketFixturesHandler(time.Now).RegisterRoutes(router)
	}
	if service == config.Realtime {
		var verifier *authjwt.Verifier
		if len(cfg.RealtimeJWTVerificationKeys) > 0 {
			verifier, err = authjwt.NewVerifier(cfg.RealtimeJWTVerificationKeys)
			if err != nil {
				return fmt.Errorf("initialize realtime JWT verifier: %w", err)
			}
		}
		router.Handle("GET /ws", transportrealtime.NewHandlerWithBrowserTicketsAndTrustedProxies(
			ctx, verifier, realtimeHub, realtimeMarketDataClient, realtimeMetrics, realtimeUserAssetLimiter,
			browserTicketService, cfg.BrowserAllowedOrigins, cfg.TrustedProxyCIDRs,
		))
	}
	handler := httpmiddleware.Middleware(logger, router)
	if service == config.API {
		handler = apiMetrics.InstrumentHandler(router, handler)
	}
	handler = telemetry.InstrumentHTTPHandler(handler, string(service))
	serveHTTP := httpserver.Run
	if service == config.Realtime {
		serveHTTP = httpserver.RunWebSocket
	}
	servers := []func(context.Context) error{
		func(serverCtx context.Context) error {
			return serveHTTP(serverCtx, cfg.HTTPAddress, handler, logger)
		},
	}
	if service == config.AlertWorker && alertWorkerRepository != nil && natsClient != nil {
		workerConfig := appalertworker.DefaultWorkerConfig()
		consumer, err := natsClient.NewAlertWorkerPullConsumer(ctx, workerConfig.BatchSize)
		if err != nil {
			return fmt.Errorf("initialize Alert Worker durable consumer: %w", err)
		}
		processor, err := appalertworker.NewProcessor(alertWorkerRepository, alertWorkerMarketDataClient, time.Now)
		if err != nil {
			return fmt.Errorf("initialize Alert Worker event processor: %w", err)
		}
		worker, err := appalertworker.NewWorker(consumer, processor, workerConfig, func(err error) {
			logger.ErrorContext(ctx, "Alert Worker event processing failed", "error_category", logging.SafeErrorCategory(err))
		}, alertWorkerMetrics)
		if err != nil {
			return fmt.Errorf("initialize Alert Worker: %w", err)
		}
		servers = append(servers, worker.Run)
		outboxRelay, err := appalertworker.NewOutboxRelay(alertWorkerRepository, natsClient, appalertworker.DefaultOutboxRelayConfig(), func(err error) {
			logger.ErrorContext(ctx, "Alert Worker event outbox relay failed", "error_category", logging.SafeErrorCategory(err))
		})
		if err != nil {
			return fmt.Errorf("initialize Alert Worker event outbox relay: %w", err)
		}
		servers = append(servers, outboxRelay.Run)
	}
	if service == config.API {
		metricsRouter := http.NewServeMux()
		metricsRouter.Handle("GET /metrics", apiMetricsHandler)
		servers = append(servers, func(metricsCtx context.Context) error {
			return httpserver.Run(metricsCtx, cfg.MetricsAddress, metricsRouter, logger)
		})
	}
	if service == config.AlertWorker {
		metricsRouter := http.NewServeMux()
		metricsRouter.Handle("GET /metrics", alertWorkerMetricsHandler)
		servers = append(servers, func(metricsCtx context.Context) error {
			return httpserver.Run(metricsCtx, cfg.MetricsAddress, metricsRouter, logger)
		})
	}
	if service == config.MarketData {
		metricsRouter := http.NewServeMux()
		metricsRouter.Handle("GET /metrics", marketMetricsHandler)
		servers = append(servers, func(metricsCtx context.Context) error {
			return httpserver.Run(metricsCtx, cfg.MetricsAddress, metricsRouter, logger)
		})
		grpcOptions := make([]grpc.ServerOption, 0, 1)
		if cfg.MarketDataGRPCServerTLS.Enabled() {
			transportCredentials, err := grpcsecurity.ServerCredentials(cfg.MarketDataGRPCServerTLS)
			if err != nil {
				return fmt.Errorf("load Market Data gRPC mutual TLS credentials: %w", err)
			}
			grpcOptions = append(grpcOptions, grpc.Creds(transportCredentials))
		} else if cfg.Environment == config.Production {
			return errors.New("Market Data gRPC mutual TLS is required in production")
		}
		grpcServer := grpcserver.New(grpcOptions...)
		marketgrpc.RegisterServer(grpcServer, marketReadService)
		servers = append(servers, func(serverCtx context.Context) error {
			return grpcserver.Run(serverCtx, cfg.GRPCAddress, grpcServer, logger)
		})
		if marketOutboxRepository != nil {
			retentionJob, err := ingest.NewRetentionJob(marketOutboxRepository, ingest.DefaultRetentionPolicy(), time.Now)
			if err != nil {
				return fmt.Errorf("initialize market data retention job: %w", err)
			}
			servers = append(servers, func(retentionCtx context.Context) error {
				return retentionJob.Run(retentionCtx, func(result ingest.RetentionResult) {
					marketMetrics.ObserveRetention(result, nil)
					logger.InfoContext(retentionCtx, "market data retention pass completed",
						"candles_deleted", result.CandlesDeleted,
						"published_outbox_events_deleted", result.PublishedOutboxEventsDeleted,
					)
				}, func(err error) {
					marketMetrics.ObserveRetention(ingest.RetentionResult{}, err)
					logger.ErrorContext(retentionCtx, "market data retention pass failed", "error_category", logging.SafeErrorCategory(err))
				})
			})
		}
		if marketOutboxRepository != nil && natsClient != nil {
			relay, err := ingest.NewOutboxRelay(marketOutboxRepository, natsClient, ingest.DefaultOutboxRelayConfig(), func(err error) {
				logger.ErrorContext(ctx, "market quote outbox relay iteration failed", "error_category", logging.SafeErrorCategory(err))
			}, marketMetrics)
			if err != nil {
				return fmt.Errorf("initialize market quote outbox relay: %w", err)
			}
			servers = append(servers, relay.Run)
		}
		if cfg.MarketDataPollEnabled {
			quoteIngestor, err := ingest.NewQuoteIngestor(marketOutboxRepository)
			if err != nil {
				return fmt.Errorf("initialize market quote ingestor: %w", err)
			}
			qualityCounters := market.NewQualityCounters()
			qualityObserver := market.CombineQualityObservers(qualityCounters, marketMetrics)
			provider := coinlore.NewWithQualityObserver(qualityObserver)
			providerHealth := provider.Health()
			marketMetrics.RecordProviderHealth(provider.Metadata().ID, string(providerHealth.CircuitState), providerHealth.ConsecutiveFailures)
			collector, err := ingest.NewCollector(provider, marketOutboxRepository, quoteIngestor, qualityObserver, time.Now, marketMetrics)
			if err != nil {
				return fmt.Errorf("initialize market quote collector: %w", err)
			}
			candleCollector, err := ingest.NewCandleCollector(provider, marketOutboxRepository, qualityObserver, time.Now, marketMetrics)
			if err != nil {
				return fmt.Errorf("initialize market candle collector: %w", err)
			}
			poll := func(pollCtx context.Context) error {
				scheduler, err := ingest.NewScheduler(ingest.SchedulerConfig{
					Interval: cfg.MarketDataPollInterval, Workers: 1, QueueCapacity: 1,
				}, func(ctx context.Context) error {
					pollCtx, span := otel.Tracer("github.com/goodaarzii/Chirypto/internal/platform/runtime").Start(ctx, "marketdata collection poll",
						trace.WithSpanKind(trace.SpanKindInternal),
						trace.WithAttributes(attribute.String("service.operation", "marketdata.poll")),
					)
					defer span.End()
					quoteErr := collector.Poll(pollCtx)
					candleErr := candleCollector.Poll(pollCtx)
					providerHealth := provider.Health()
					marketMetrics.RecordProviderHealth(provider.Metadata().ID, string(providerHealth.CircuitState), providerHealth.ConsecutiveFailures)
					return errors.Join(quoteErr, candleErr)
				}, func(err error) {
					logger.ErrorContext(pollCtx, "market data collection poll failed", "error_category", logging.SafeErrorCategory(err))
				})
				if err != nil {
					return fmt.Errorf("initialize market data poll scheduler: %w", err)
				}
				return scheduler.Run(pollCtx)
			}
			servers = append(servers, func(leaderCtx context.Context) error {
				return ingest.RunAsLeader(leaderCtx, marketPollLeader, 5*time.Second, poll, func(err error) {
					logger.ErrorContext(leaderCtx, "market data poll leadership attempt failed", "error_category", logging.SafeErrorCategory(err))
				})
			})
		}
	}
	if service == config.Realtime {
		metricsRouter := http.NewServeMux()
		metricsRouter.Handle("GET /metrics", realtimeMetricsHandler)
		servers = append(servers, func(metricsCtx context.Context) error {
			return httpserver.Run(metricsCtx, cfg.MetricsAddress, metricsRouter, logger)
		})
	}
	if service == config.API && alertRepository != nil && natsClient != nil {
		relay, err := appalert.NewRuleOutboxRelay(alertRepository, natsClient, appalert.DefaultRuleOutboxRelayConfig(), func(err error) {
			logger.ErrorContext(ctx, "alert rule outbox relay iteration failed", "error_category", logging.SafeErrorCategory(err))
		})
		if err != nil {
			return fmt.Errorf("initialize alert rule outbox relay: %w", err)
		}
		servers = append(servers, relay.Run)
		historyConfig := appalert.DefaultHistoryRunnerConfig()
		historyConsumer, err := natsClient.NewAlertHistoryPullConsumer(ctx, historyConfig.BatchSize)
		if err != nil {
			return fmt.Errorf("initialize API alert history consumer: %w", err)
		}
		projector, err := appalert.NewHistoryProjector(alertRepository, time.Now)
		if err != nil {
			return fmt.Errorf("initialize API alert history projector: %w", err)
		}
		historyRunner, err := appalert.NewHistoryRunner(projector, historyConsumer, historyConfig, func(err error) {
			logger.ErrorContext(ctx, "API alert history projection failed", "error_category", logging.SafeErrorCategory(err))
		})
		if err != nil {
			return fmt.Errorf("initialize API alert history runner: %w", err)
		}
		servers = append(servers, historyRunner.Run)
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
