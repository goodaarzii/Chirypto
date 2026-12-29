package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestLoadDefaultsToDevelopment(t *testing.T) {
	got, err := load(lookup(map[string]string{}))
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}
	if got.Environment != Development {
		t.Errorf("environment = %q, want %q", got.Environment, Development)
	}
	if got.LogLevel != slog.LevelDebug {
		t.Errorf("log level = %s, want %s", got.LogLevel, slog.LevelDebug)
	}
}

func TestLoadEnvironmentDefaultsAndLogLevelOverride(t *testing.T) {
	tests := []struct {
		name        string
		environment string
		logLevel    string
		wantLevel   slog.Level
	}{
		{name: "test", environment: "test", wantLevel: slog.LevelInfo},
		{name: "production", environment: "production", wantLevel: slog.LevelInfo},
		{name: "explicit override", environment: "production", logLevel: " WARN ", wantLevel: slog.LevelWarn},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values := map[string]string{"CHIRYPTO_ENVIRONMENT": tt.environment}
			if tt.logLevel != "" {
				values["CHIRYPTO_LOG_LEVEL"] = tt.logLevel
			}
			got, err := load(lookup(values))
			if err != nil {
				t.Fatalf("load config: %v", err)
			}
			if got.Environment != Environment(tt.environment) {
				t.Errorf("environment = %q, want %q", got.Environment, tt.environment)
			}
			if got.LogLevel != tt.wantLevel {
				t.Errorf("log level = %s, want %s", got.LogLevel, tt.wantLevel)
			}
		})
	}
}

func TestLoadRejectsInvalidSettings(t *testing.T) {
	tests := []struct {
		name   string
		values map[string]string
		want   string
	}{
		{
			name:   "invalid environment",
			values: map[string]string{"CHIRYPTO_ENVIRONMENT": "staging"},
			want:   "CHIRYPTO_ENVIRONMENT must be development, test, or production",
		},
		{
			name:   "invalid log level",
			values: map[string]string{"CHIRYPTO_LOG_LEVEL": "trace"},
			want:   "CHIRYPTO_LOG_LEVEL must be debug, info, warn, or error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := load(lookup(tt.values))
			if err == nil || err.Error() != tt.want {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestLoadForUsesDistinctServiceAddresses(t *testing.T) {
	tests := []struct {
		service     Service
		want        string
		wantMetrics string
	}{
		{service: API, want: "127.0.0.1:8080", wantMetrics: "127.0.0.1:9093"},
		{service: MarketData, want: "127.0.0.1:8081", wantMetrics: "127.0.0.1:9091"},
		{service: Realtime, want: "127.0.0.1:8082", wantMetrics: "127.0.0.1:9092"},
		{service: AlertWorker, want: "127.0.0.1:8083", wantMetrics: "127.0.0.1:9094"},
	}

	for _, tt := range tests {
		t.Run(string(tt.service), func(t *testing.T) {
			got, err := loadFor(lookup(map[string]string{}), tt.service)
			if err != nil {
				t.Fatalf("load service config: %v", err)
			}
			if got.HTTPAddress != tt.want {
				t.Errorf("HTTP address = %q, want %q", got.HTTPAddress, tt.want)
			}
			if got.MetricsAddress != tt.wantMetrics {
				t.Errorf("metrics address = %q, want %q", got.MetricsAddress, tt.wantMetrics)
			}
			if (tt.service == API || tt.service == Realtime || tt.service == AlertWorker) && got.MarketDataGRPCAddress != "127.0.0.1:9090" {
				t.Errorf("Market Data gRPC address = %q, want default 127.0.0.1:9090", got.MarketDataGRPCAddress)
			}
			if tt.service == API && !got.MarketDataPublicDisplayEnabled {
				t.Error("local API market display should be enabled by default")
			}
			if tt.service == MarketData && got.GRPCAddress != "127.0.0.1:9090" {
				t.Errorf("gRPC listen address = %q, want default 127.0.0.1:9090", got.GRPCAddress)
			}
		})
	}
}

func TestLoadTrustedProxyCIDRs(t *testing.T) {
	got, err := loadTrustedProxyCIDRs(lookup(map[string]string{
		"CHIRYPTO_TRUSTED_PROXY_CIDRS": "10.0.0.0/8, 2001:db8::/32",
	}))
	if err != nil {
		t.Fatalf("load trusted proxies: %v", err)
	}
	if len(got) != 2 || got[0].String() != "10.0.0.0/8" || got[1].String() != "2001:db8::/32" {
		t.Fatalf("trusted proxies = %v", got)
	}

	for _, raw := range []string{"10.0.0.1", "10.0.0.0/8,", "10.0.0.0/8,10.0.0.0/8", "0.0.0.0/0", "not-a-cidr"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := loadTrustedProxyCIDRs(lookup(map[string]string{"CHIRYPTO_TRUSTED_PROXY_CIDRS": raw})); err == nil {
				t.Fatalf("invalid trusted proxy list %q was accepted", raw)
			}
		})
	}
}

func TestLoadForAppliesTrustedProxyCIDRsToPublicHTTPServices(t *testing.T) {
	for _, service := range []Service{API, Realtime} {
		got, err := loadFor(lookup(map[string]string{"CHIRYPTO_TRUSTED_PROXY_CIDRS": "10.20.0.0/16"}), service)
		if err != nil {
			t.Fatalf("load %s config: %v", service, err)
		}
		if len(got.TrustedProxyCIDRs) != 1 || got.TrustedProxyCIDRs[0].String() != "10.20.0.0/16" {
			t.Errorf("%s trusted proxy CIDRs = %v", service, got.TrustedProxyCIDRs)
		}
	}
}

func TestLoadForMarketDataPollConfiguration(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":             "test",
		"CHIRYPTO_MARKETDATA_DATABASE_URL": "postgres://market:secret@localhost:5432/market_db?sslmode=disable",
	}
	got, err := loadFor(lookup(values), MarketData)
	if err != nil {
		t.Fatalf("load default market data poll config: %v", err)
	}
	if got.MarketDataPollEnabled || got.MarketDataPollInterval != 5*time.Minute {
		t.Fatalf("default market data poll config = (enabled %v, interval %v), want (false, 5m)", got.MarketDataPollEnabled, got.MarketDataPollInterval)
	}
	if got.MetricsAddress != "127.0.0.1:9091" {
		t.Fatalf("default market data metrics address = %q, want loopback :9091", got.MetricsAddress)
	}

	values["CHIRYPTO_MARKETDATA_POLL_ENABLED"] = "true"
	values["CHIRYPTO_MARKETDATA_POLL_INTERVAL"] = "90s"
	values["CHIRYPTO_MARKETDATA_METRICS_ADDR"] = "127.0.0.1:9191"
	got, err = loadFor(lookup(values), MarketData)
	if err != nil {
		t.Fatalf("load enabled market data poll config: %v", err)
	}
	if !got.MarketDataPollEnabled || got.MarketDataPollInterval != 90*time.Second {
		t.Fatalf("market data poll config = (enabled %v, interval %v), want (true, 90s)", got.MarketDataPollEnabled, got.MarketDataPollInterval)
	}
	if got.MetricsAddress != "127.0.0.1:9191" {
		t.Fatalf("configured market data metrics address = %q, want 127.0.0.1:9191", got.MetricsAddress)
	}
}

func TestLoadForValidatesMarketDataMetricsAddressAndRequiresItInProduction(t *testing.T) {
	base := map[string]string{
		"CHIRYPTO_ENVIRONMENT":             "test",
		"CHIRYPTO_MARKETDATA_DATABASE_URL": "postgres://market:secret@localhost:5432/market_db?sslmode=disable",
	}
	for _, address := range []string{"", "not-an-address", "127.0.0.1:0", "127.0.0.1:65536", "0.0.0.0:9091", "8.8.8.8:9091"} {
		values := make(map[string]string, len(base)+1)
		for key, value := range base {
			values[key] = value
		}
		values["CHIRYPTO_MARKETDATA_METRICS_ADDR"] = address
		_, err := loadFor(lookup(values), MarketData)
		if err == nil || err.Error() != "CHIRYPTO_MARKETDATA_METRICS_ADDR must use a loopback or private host:port with a port between 1 and 65535" {
			t.Errorf("metrics address %q error = %v, want validation error", address, err)
		}
	}

	_, err := loadFor(lookup(map[string]string{
		"CHIRYPTO_ENVIRONMENT":          "production",
		"CHIRYPTO_MARKETDATA_HTTP_ADDR": "0.0.0.0:8081",
	}), MarketData)
	if err == nil || err.Error() != "CHIRYPTO_MARKETDATA_METRICS_ADDR must be set in production" {
		t.Fatalf("missing production metrics address error = %v", err)
	}
}

func TestLoadForRealtimeMetricsAddressAndProductionRequirement(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":        "test",
		"CHIRYPTO_REALTIME_HTTP_ADDR": "127.0.0.1:8082",
	}
	got, err := loadFor(lookup(values), Realtime)
	if err != nil {
		t.Fatalf("load default realtime metrics config: %v", err)
	}
	if got.MetricsAddress != "127.0.0.1:9092" {
		t.Fatalf("default realtime metrics address = %q, want loopback :9092", got.MetricsAddress)
	}

	values["CHIRYPTO_REALTIME_METRICS_ADDR"] = "127.0.0.1:9192"
	got, err = loadFor(lookup(values), Realtime)
	if err != nil {
		t.Fatalf("load configured realtime metrics address: %v", err)
	}
	if got.MetricsAddress != "127.0.0.1:9192" {
		t.Fatalf("configured realtime metrics address = %q, want 127.0.0.1:9192", got.MetricsAddress)
	}

	values["CHIRYPTO_REALTIME_METRICS_ADDR"] = "not-an-address"
	if _, err := loadFor(lookup(values), Realtime); err == nil || err.Error() != "CHIRYPTO_REALTIME_METRICS_ADDR must use a loopback or private host:port with a port between 1 and 65535" {
		t.Fatalf("invalid realtime metrics address error = %v", err)
	}

	_, err = loadFor(lookup(map[string]string{
		"CHIRYPTO_ENVIRONMENT":        "production",
		"CHIRYPTO_REALTIME_HTTP_ADDR": "0.0.0.0:8082",
	}), Realtime)
	if err == nil || err.Error() != "CHIRYPTO_REALTIME_METRICS_ADDR must be set in production" {
		t.Fatalf("missing production realtime metrics address error = %v", err)
	}
}

func TestLoadForAPIMetricsAddressesAndProductionRequirements(t *testing.T) {
	tests := []struct {
		service       Service
		httpEnv       string
		metricsEnv    string
		defaultMetric string
	}{
		{service: API, httpEnv: "CHIRYPTO_API_HTTP_ADDR", metricsEnv: "CHIRYPTO_API_METRICS_ADDR", defaultMetric: "127.0.0.1:9093"},
		{service: AlertWorker, httpEnv: "CHIRYPTO_ALERTWORKER_HTTP_ADDR", metricsEnv: "CHIRYPTO_ALERTWORKER_METRICS_ADDR", defaultMetric: "127.0.0.1:9094"},
	}

	for _, tt := range tests {
		t.Run(string(tt.service), func(t *testing.T) {
			values := map[string]string{"CHIRYPTO_ENVIRONMENT": "test"}
			got, err := loadFor(lookup(values), tt.service)
			if err != nil {
				t.Fatalf("load default metrics config: %v", err)
			}
			if got.MetricsAddress != tt.defaultMetric {
				t.Fatalf("default metrics address = %q, want %q", got.MetricsAddress, tt.defaultMetric)
			}

			values[tt.metricsEnv] = "127.0.0.1:9199"
			got, err = loadFor(lookup(values), tt.service)
			if err != nil {
				t.Fatalf("load configured metrics address: %v", err)
			}
			if got.MetricsAddress != "127.0.0.1:9199" {
				t.Fatalf("configured metrics address = %q, want 127.0.0.1:9199", got.MetricsAddress)
			}

			for _, address := range []string{"0.0.0.0:9199", "8.8.8.8:9199"} {
				values[tt.metricsEnv] = address
				if _, err := loadFor(lookup(values), tt.service); err == nil || err.Error() != tt.metricsEnv+" must use a loopback or private host:port with a port between 1 and 65535" {
					t.Errorf("public metrics address %q error = %v", address, err)
				}
			}

			values[tt.metricsEnv] = "invalid"
			if _, err := loadFor(lookup(values), tt.service); err == nil || err.Error() != tt.metricsEnv+" must use a loopback or private host:port with a port between 1 and 65535" {
				t.Fatalf("invalid metrics address error = %v", err)
			}

			productionValues := map[string]string{
				"CHIRYPTO_ENVIRONMENT": "production",
				tt.httpEnv:             "127.0.0.1:8080",
			}
			if _, err := loadFor(lookup(productionValues), tt.service); err == nil || err.Error() != tt.metricsEnv+" must be set in production" {
				t.Fatalf("missing production metrics address error = %v", err)
			}
		})
	}
}

func TestLoadForValidatesOptionalPrivateOTLPTraceEndpoint(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT": "test",
		otelTraceEndpointEnv:   " 127.0.0.1:4317 ",
	}
	got, err := loadFor(lookup(values), API)
	if err != nil {
		t.Fatalf("load OTLP endpoint config: %v", err)
	}
	if got.OTLPTraceEndpoint != "127.0.0.1:4317" {
		t.Fatalf("OTLP trace endpoint = %q, want 127.0.0.1:4317", got.OTLPTraceEndpoint)
	}

	for _, endpoint := range []string{"not-an-address", "0.0.0.0:4317", "8.8.8.8:4317"} {
		values[otelTraceEndpointEnv] = endpoint
		if _, err := loadFor(lookup(values), API); err == nil || err.Error() != otelTraceEndpointEnv+" must use a loopback or private host:port with a port between 1 and 65535" {
			t.Errorf("invalid OTLP endpoint %q error = %v", endpoint, err)
		}
	}

	productionValues := map[string]string{
		"CHIRYPTO_ENVIRONMENT":      "production",
		"CHIRYPTO_API_HTTP_ADDR":    "127.0.0.1:8080",
		"CHIRYPTO_API_METRICS_ADDR": "127.0.0.1:9093",
		otelTraceEndpointEnv:        "127.0.0.1:4317",
	}
	if _, err := loadFor(lookup(productionValues), API); err == nil || err.Error() != otelTraceEndpointEnv+" is supported only in development and test" {
		t.Fatalf("production OTLP endpoint error = %v", err)
	}
}

func TestLoadForRejectsInvalidMarketDataPollConfiguration(t *testing.T) {
	base := map[string]string{
		"CHIRYPTO_ENVIRONMENT":             "test",
		"CHIRYPTO_MARKETDATA_DATABASE_URL": "postgres://market:secret@localhost:5432/market_db?sslmode=disable",
	}
	tests := []struct {
		name   string
		values map[string]string
		want   string
	}{
		{
			name: "invalid enabled flag",
			values: map[string]string{
				"CHIRYPTO_MARKETDATA_POLL_ENABLED": "yes",
			},
			want: "CHIRYPTO_MARKETDATA_POLL_ENABLED must be true or false",
		},
		{
			name: "non-positive interval",
			values: map[string]string{
				"CHIRYPTO_MARKETDATA_POLL_INTERVAL": "0s",
			},
			want: "CHIRYPTO_MARKETDATA_POLL_INTERVAL must be at least 1s and no longer than 24h",
		},
		{
			name: "interval below provider pacing",
			values: map[string]string{
				"CHIRYPTO_MARKETDATA_POLL_INTERVAL": "500ms",
			},
			want: "CHIRYPTO_MARKETDATA_POLL_INTERVAL must be at least 1s and no longer than 24h",
		},
		{
			name: "interval above maximum",
			values: map[string]string{
				"CHIRYPTO_MARKETDATA_POLL_INTERVAL": "25h",
			},
			want: "CHIRYPTO_MARKETDATA_POLL_INTERVAL must be at least 1s and no longer than 24h",
		},
		{
			name: "database required when enabled",
			values: map[string]string{
				"CHIRYPTO_MARKETDATA_POLL_ENABLED": "true",
				"CHIRYPTO_MARKETDATA_DATABASE_URL": "",
			},
			want: "CHIRYPTO_MARKETDATA_DATABASE_URL must be configured when market data polling is enabled",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			values := make(map[string]string, len(base)+len(test.values))
			for key, value := range base {
				values[key] = value
			}
			for key, value := range test.values {
				values[key] = value
			}
			_, err := loadFor(lookup(values), MarketData)
			if err == nil || err.Error() != test.want {
				t.Fatalf("load config error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestLoadForValidatesListenAddress(t *testing.T) {
	tests := []struct {
		name    string
		address string
	}{
		{name: "malformed", address: "not-an-address"},
		{name: "empty", address: " "},
		{name: "zero port", address: "127.0.0.1:0"},
		{name: "port too large", address: "127.0.0.1:65536"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadFor(lookup(map[string]string{"CHIRYPTO_API_HTTP_ADDR": tt.address}), API)
			if err == nil || err.Error() != "CHIRYPTO_API_HTTP_ADDR must be a host:port with a port between 1 and 65535" {
				t.Fatalf("error = %v, want safe address validation error", err)
			}
		})
	}
}

func TestLoadForRejectsUnknownService(t *testing.T) {
	_, err := loadFor(lookup(map[string]string{}), Service("unknown"))
	if err == nil || err.Error() != "service must be api, marketdata, realtime, or alertworker" {
		t.Fatalf("error = %v, want safe unsupported service error", err)
	}
}

func TestLoadForAcceptsConfiguredListenAddress(t *testing.T) {
	want := "0.0.0.0:9090"
	got, err := loadFor(lookup(map[string]string{"CHIRYPTO_API_HTTP_ADDR": want}), API)
	if err != nil {
		t.Fatalf("load configured address: %v", err)
	}
	if got.HTTPAddress != want {
		t.Errorf("HTTP address = %q, want %q", got.HTTPAddress, want)
	}
}

func TestLoadForRejectsInvalidMarketDataGRPCTarget(t *testing.T) {
	for _, target := range []string{"", "not-an-address", "127.0.0.1:0", "127.0.0.1:65536"} {
		_, err := loadFor(lookup(map[string]string{"CHIRYPTO_MARKETDATA_GRPC_TARGET": target}), API)
		if err == nil || err.Error() != "CHIRYPTO_MARKETDATA_GRPC_TARGET must be a host:port with a port between 1 and 65535" {
			t.Errorf("Market Data gRPC target %q error = %v, want validation error", target, err)
		}
	}
}

func TestLoadForRejectsPartialGRPCMutualTLSConfiguration(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_API_GRPC_CLIENT_CERT_FILE": "certs/api-client.pem",
	}
	if _, err := loadFor(lookup(values), API); err == nil || err.Error() != "gRPC mutual TLS certificate, key, and CA file paths must be configured together" {
		t.Fatalf("API partial TLS configuration error = %v", err)
	}
	values = map[string]string{
		"CHIRYPTO_MARKETDATA_GRPC_SERVER_CERT_FILE": "certs/marketdata-server.pem",
	}
	if _, err := loadFor(lookup(values), MarketData); err == nil || err.Error() != "gRPC mutual TLS certificate, key, and CA file paths must be configured together" {
		t.Fatalf("Market Data partial TLS configuration error = %v", err)
	}
	values = map[string]string{
		"CHIRYPTO_REALTIME_GRPC_CLIENT_CERT_FILE": "certs/realtime-client.pem",
	}
	if _, err := loadFor(lookup(values), Realtime); err == nil || err.Error() != "gRPC mutual TLS certificate, key, and CA file paths must be configured together" {
		t.Fatalf("Realtime error = %v, want partial gRPC configuration error", err)
	}
}

func TestMarketDataPublicDisplayGateDefaultsAndValidation(t *testing.T) {
	for _, test := range []struct {
		name        string
		environment Environment
		values      map[string]string
		want        bool
		wantError   bool
	}{
		{name: "development default", environment: Development, want: true},
		{name: "test default", environment: Test, want: true},
		{name: "production default deny", environment: Production, want: false},
		{name: "production explicit enable", environment: Production, values: map[string]string{"CHIRYPTO_MARKETDATA_PUBLIC_DISPLAY_ENABLED": "true"}, want: true},
		{name: "explicit disable", environment: Development, values: map[string]string{"CHIRYPTO_MARKETDATA_PUBLIC_DISPLAY_ENABLED": "false"}, want: false},
		{name: "invalid value", environment: Production, values: map[string]string{"CHIRYPTO_MARKETDATA_PUBLIC_DISPLAY_ENABLED": "yes"}, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := marketDataPublicDisplayEnabled(lookup(test.values), test.environment)
			if (err != nil) != test.wantError {
				t.Fatalf("error = %v, wantError = %v", err, test.wantError)
			}
			if err == nil && got != test.want {
				t.Errorf("enabled = %v, want %v", got, test.want)
			}
		})
	}
}

func TestLoadForRequiresListenAddressInProduction(t *testing.T) {
	_, err := loadFor(lookup(map[string]string{"CHIRYPTO_ENVIRONMENT": "production"}), API)
	if err == nil || err.Error() != "CHIRYPTO_API_HTTP_ADDR must be set in production" {
		t.Fatalf("error = %v, want safe production address error", err)
	}

	want := "0.0.0.0:8080"
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":            "production",
		"CHIRYPTO_API_HTTP_ADDR":          want,
		"CHIRYPTO_API_METRICS_ADDR":       "127.0.0.1:9093",
		"CHIRYPTO_API_DATABASE_URL":       "postgres://app:secret@postgres/app_db?sslmode=verify-full",
		"CHIRYPTO_MARKETDATA_GRPC_TARGET": "marketdata:9090",
		"CHIRYPTO_REDIS_URL":              "rediss://:secret@redis:6379/0",
		"CHIRYPTO_API_NATS_URL":           "tls://api:secret@nats:4222",
	}
	for key, value := range testGRPCClientTLSConfiguration() {
		values[key] = value
	}
	for key, value := range testJWTConfiguration() {
		values[key] = value
	}
	got, err := loadFor(lookup(values), API)
	if err != nil {
		t.Fatalf("load explicit production address: %v", err)
	}
	if got.HTTPAddress != want {
		t.Errorf("HTTP address = %q, want %q", got.HTTPAddress, want)
	}
	if got.MarketDataPublicDisplayEnabled {
		t.Error("production market display should remain disabled by default")
	}
}

func TestLoadForRequiresConfiguredJWTKeysInProduction(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":            "production",
		"CHIRYPTO_API_HTTP_ADDR":          "0.0.0.0:8080",
		"CHIRYPTO_API_METRICS_ADDR":       "127.0.0.1:9093",
		"CHIRYPTO_API_DATABASE_URL":       "postgres://app:secret@postgres/app_db?sslmode=verify-full",
		"CHIRYPTO_MARKETDATA_GRPC_TARGET": "marketdata:9090",
		"CHIRYPTO_REDIS_URL":              "rediss://:secret@redis:6379/0",
		"CHIRYPTO_API_NATS_URL":           "tls://api:secret@nats:4222",
	}
	for key, value := range testGRPCClientTLSConfiguration() {
		values[key] = value
	}
	_, err := loadFor(lookup(values), API)
	if err == nil || err.Error() != "JWT signing key configuration must be set in production" {
		t.Fatalf("error = %v, want required production JWT key configuration", err)
	}
}

func TestLoadForRejectsMismatchedJWTKeyRing(t *testing.T) {
	values := testJWTConfiguration()
	values["CHIRYPTO_ENVIRONMENT"] = "test"
	otherPrivate := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	values["CHIRYPTO_AUTH_JWT_SIGNING_KEY"] = base64.StdEncoding.EncodeToString(otherPrivate)
	_, err := loadFor(lookup(values), API)
	if err == nil || err.Error() != "active JWT signing key does not match the configured public key ring" {
		t.Fatalf("error = %v, want mismatched signing key error", err)
	}
}

func TestRealtimeLoadsOnlyPublicJWTVerificationKeys(t *testing.T) {
	values := testJWTConfiguration()
	delete(values, "CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID")
	delete(values, "CHIRYPTO_AUTH_JWT_SIGNING_KEY")
	got, err := loadFor(lookup(values), Realtime)
	if err != nil {
		t.Fatalf("load Realtime config with public keys only: %v", err)
	}
	if len(got.RealtimeJWTVerificationKeys) != 1 || got.RealtimeJWTVerificationKeys["test-key"] == nil {
		t.Fatalf("realtime verification keys = %v, want test-key public key", got.RealtimeJWTVerificationKeys)
	}
	if len(got.AuthJWT.SigningKey) != 0 {
		t.Fatal("Realtime config unexpectedly loaded a JWT signing key")
	}
}

func TestBrowserAllowedOriginsRequireCanonicalExplicitOrigins(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		env     Environment
		want    []string
		wantErr bool
	}{
		{name: "https origins", raw: "https://app.example.test,https://admin.example.test:8443", env: Production, want: []string{"https://app.example.test", "https://admin.example.test:8443"}},
		{name: "development loopback", raw: "http://localhost:3000,http://127.0.0.1:4173", env: Development, want: []string{"http://localhost:3000", "http://127.0.0.1:4173"}},
		{name: "production cleartext", raw: "http://app.example.test", env: Production, wantErr: true},
		{name: "wildcard", raw: "https://*.example.test", env: Production, wantErr: true},
		{name: "path", raw: "https://app.example.test/path", env: Production, wantErr: true},
		{name: "invalid port", raw: "https://app.example.test:not-a-port", env: Production, wantErr: true},
		{name: "oversized origin", raw: "https://" + strings.Repeat("a", 513) + ".test", env: Production, wantErr: true},
		{name: "default port", raw: "https://app.example.test:443", env: Production, wantErr: true},
		{name: "duplicate", raw: "https://app.example.test,https://app.example.test", env: Production, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origins, err := loadBrowserAllowedOrigins(lookup(map[string]string{"CHIRYPTO_BROWSER_ALLOWED_ORIGINS": tt.raw}), tt.env)
			if tt.wantErr {
				if err == nil {
					t.Fatal("loadBrowserAllowedOrigins succeeded, want validation error")
				}
				return
			}
			if err != nil {
				t.Fatalf("loadBrowserAllowedOrigins: %v", err)
			}
			if len(origins) != len(tt.want) {
				t.Fatalf("origins = %v, want %v", origins, tt.want)
			}
			for index := range tt.want {
				if origins[index] != tt.want[index] {
					t.Errorf("origin[%d] = %q, want %q", index, origins[index], tt.want[index])
				}
			}
		})
	}
}

func TestRealtimeLoadsDedicatedMarketDataGRPCClientCredentials(t *testing.T) {
	values := testRealtimeGRPCClientTLSConfiguration()
	values["CHIRYPTO_MARKETDATA_GRPC_TARGET"] = "marketdata.internal:9090"
	got, err := loadFor(lookup(values), Realtime)
	if err != nil {
		t.Fatalf("load Realtime config: %v", err)
	}
	if got.MarketDataGRPCAddress != "marketdata.internal:9090" {
		t.Fatalf("Market Data gRPC target = %q", got.MarketDataGRPCAddress)
	}
	if got.MarketDataGRPCClientTLS.RootCAFile != "certs/marketdata-ca.pem" ||
		got.MarketDataGRPCClientTLS.CertificateFile != "certs/realtime-client.pem" ||
		got.MarketDataGRPCClientTLS.PrivateKeyFile != "certs/realtime-client-key.pem" {
		t.Fatalf("Realtime gRPC client TLS config = %+v", got.MarketDataGRPCClientTLS)
	}
}

func TestAlertWorkerLoadsDedicatedMarketDataGRPCClientCredentials(t *testing.T) {
	values := testAlertWorkerGRPCClientTLSConfiguration()
	values["CHIRYPTO_MARKETDATA_GRPC_TARGET"] = "marketdata.internal:9090"
	got, err := loadFor(lookup(values), AlertWorker)
	if err != nil {
		t.Fatalf("load Alert Worker config: %v", err)
	}
	if got.MarketDataGRPCAddress != "marketdata.internal:9090" ||
		got.MarketDataGRPCClientTLS.RootCAFile != "certs/marketdata-ca.pem" ||
		got.MarketDataGRPCClientTLS.CertificateFile != "certs/alertworker-client.pem" ||
		got.MarketDataGRPCClientTLS.PrivateKeyFile != "certs/alertworker-client-key.pem" {
		t.Fatalf("Alert Worker Market Data gRPC config = %+v", got)
	}
}

func TestAlertWorkerRequiresDedicatedMarketDataGRPCMTLSInProduction(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":              "production",
		"CHIRYPTO_ALERTWORKER_HTTP_ADDR":    "0.0.0.0:8083",
		"CHIRYPTO_ALERTWORKER_METRICS_ADDR": "127.0.0.1:9094",
		"CHIRYPTO_ALERTWORKER_DATABASE_URL": "postgres://alert:secret@postgres/alert_db?sslmode=verify-full",
		"CHIRYPTO_ALERTWORKER_NATS_URL":     "tls://alertworker:secret@nats:4222",
	}
	if _, err := loadFor(lookup(values), AlertWorker); err == nil || err.Error() != "CHIRYPTO_MARKETDATA_GRPC_TARGET must be set in production" {
		t.Fatalf("missing target error = %v", err)
	}
	values["CHIRYPTO_MARKETDATA_GRPC_TARGET"] = "marketdata:9090"
	if _, err := loadFor(lookup(values), AlertWorker); err == nil || err.Error() != "CHIRYPTO_MARKETDATA_GRPC_CA_FILE must be set in production" {
		t.Fatalf("missing CA error = %v", err)
	}
	values["CHIRYPTO_MARKETDATA_GRPC_CA_FILE"] = "certs/marketdata-ca.pem"
	if _, err := loadFor(lookup(values), AlertWorker); err == nil || err.Error() != "CHIRYPTO_ALERTWORKER_GRPC_CLIENT_CERT_FILE must be set in production" {
		t.Fatalf("missing Alert Worker certificate error = %v", err)
	}
}

func testAlertWorkerGRPCClientTLSConfiguration() map[string]string {
	return map[string]string{
		"CHIRYPTO_ENVIRONMENT":                       "test",
		"CHIRYPTO_ALERTWORKER_DATABASE_URL":          "postgres://alert:secret@localhost:5432/alert_db?sslmode=disable",
		"CHIRYPTO_MARKETDATA_GRPC_CA_FILE":           "certs/marketdata-ca.pem",
		"CHIRYPTO_ALERTWORKER_GRPC_CLIENT_CERT_FILE": "certs/alertworker-client.pem",
		"CHIRYPTO_ALERTWORKER_GRPC_CLIENT_KEY_FILE":  "certs/alertworker-client-key.pem",
	}
}

func TestRealtimeRejectsJWTSigningKey(t *testing.T) {
	_, err := loadFor(lookup(map[string]string{
		"CHIRYPTO_AUTH_JWT_SIGNING_KEY": "private-key-material",
	}), Realtime)
	if err == nil || err.Error() != "Realtime must not be configured with a JWT signing key" {
		t.Fatalf("error = %v, want signing-key rejection", err)
	}
}

func TestRealtimeRequiresPublicJWTVerificationKeysInProduction(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":            "production",
		"CHIRYPTO_REALTIME_HTTP_ADDR":     "0.0.0.0:8082",
		"CHIRYPTO_REALTIME_METRICS_ADDR":  "127.0.0.1:9092",
		"CHIRYPTO_REDIS_URL":              "rediss://:secret@redis:6379/0",
		"CHIRYPTO_REALTIME_NATS_URL":      "tls://realtime:secret@nats:4222",
		"CHIRYPTO_MARKETDATA_GRPC_TARGET": "marketdata:9090",
	}
	for key, value := range testRealtimeGRPCClientTLSConfiguration() {
		values[key] = value
	}
	_, err := loadFor(lookup(values), Realtime)
	if err == nil || err.Error() != "CHIRYPTO_AUTH_JWT_PUBLIC_KEYS must be set in production" {
		t.Fatalf("error = %v, want required production public-key ring", err)
	}
}

func TestRealtimeRequiresProductionMarketDataGRPCAndMTLS(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":           "production",
		"CHIRYPTO_REALTIME_HTTP_ADDR":    "0.0.0.0:8082",
		"CHIRYPTO_REALTIME_METRICS_ADDR": "127.0.0.1:9092",
		"CHIRYPTO_REDIS_URL":             "rediss://:secret@redis:6379/0",
		"CHIRYPTO_REALTIME_NATS_URL":     "tls://realtime:secret@nats:4222",
	}
	if _, err := loadFor(lookup(values), Realtime); err == nil || err.Error() != "CHIRYPTO_MARKETDATA_GRPC_TARGET must be set in production" {
		t.Fatalf("missing target error = %v, want required Market Data gRPC target", err)
	}
	values["CHIRYPTO_MARKETDATA_GRPC_TARGET"] = "marketdata:9090"
	if _, err := loadFor(lookup(values), Realtime); err == nil || err.Error() != "CHIRYPTO_MARKETDATA_GRPC_CA_FILE must be set in production" {
		t.Fatalf("missing CA error = %v, want required Market Data CA", err)
	}
	values["CHIRYPTO_MARKETDATA_GRPC_CA_FILE"] = "certs/marketdata-ca.pem"
	if _, err := loadFor(lookup(values), Realtime); err == nil || err.Error() != "CHIRYPTO_REALTIME_GRPC_CLIENT_CERT_FILE must be set in production" {
		t.Fatalf("missing Realtime certificate error = %v, want dedicated client certificate", err)
	}
}

func TestLoadForRequiresRefreshDerivationKeysInProduction(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":            "production",
		"CHIRYPTO_API_HTTP_ADDR":          "0.0.0.0:8080",
		"CHIRYPTO_API_METRICS_ADDR":       "127.0.0.1:9093",
		"CHIRYPTO_API_DATABASE_URL":       "postgres://app:secret@postgres/app_db?sslmode=verify-full",
		"CHIRYPTO_MARKETDATA_GRPC_TARGET": "marketdata:9090",
		"CHIRYPTO_REDIS_URL":              "rediss://:secret@redis:6379/0",
		"CHIRYPTO_API_NATS_URL":           "tls://api:secret@nats:4222",
	}
	for key, value := range testGRPCClientTLSConfiguration() {
		values[key] = value
	}
	for key, value := range testJWTConfiguration() {
		values[key] = value
	}
	delete(values, "CHIRYPTO_AUTH_REFRESH_DERIVATION_ACTIVE_KEY_ID")
	delete(values, "CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS")
	_, err := loadFor(lookup(values), API)
	if err == nil || err.Error() != "refresh-token derivation key configuration must be set in production" {
		t.Fatalf("error = %v, want required production refresh derivation key configuration", err)
	}
}

func TestLoadForBuildsDevelopmentDependencyURLsFromLocalCredentials(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_APP_DB_PASSWORD":    "app password",
		"CHIRYPTO_REDIS_PASSWORD":     "redis password",
		"CHIRYPTO_NATS_PASSWORD":      "nats password",
		"CHIRYPTO_NATS_URL":           "nats://shared:password@nats.example.test:4222",
		"CHIRYPTO_MARKET_DB_PASSWORD": "market-password",
		"CHIRYPTO_ALERT_DB_PASSWORD":  "alert-password",
	}
	got, err := loadFor(lookup(values), API)
	if err != nil {
		t.Fatalf("load API config: %v", err)
	}
	for name, rawURL := range map[string]string{
		"database": got.DatabaseURL,
		"redis":    got.RedisURL,
		"NATS":     got.NATSURL,
	} {
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Host == "" {
			t.Errorf("%s URL is invalid: %q, err=%v", name, rawURL, err)
		}
	}
	apiNATSURL, err := url.Parse(got.NATSURL)
	if err != nil || apiNATSURL.User.Username() != "chirypto_api" || apiNATSURL.Host != "127.0.0.1:4222" {
		t.Errorf("API NATS identity = %q, want chirypto_api", got.NATSURL)
	}
	if got.GRPCAddress != "" {
		t.Errorf("API gRPC listen address = %q, want empty", got.GRPCAddress)
	}
	if got.MarketDataGRPCAddress != "127.0.0.1:9090" {
		t.Errorf("API Market Data gRPC address = %q, want default 127.0.0.1:9090", got.MarketDataGRPCAddress)
	}

	realtime, err := loadFor(lookup(values), Realtime)
	if err != nil {
		t.Fatalf("load Realtime config: %v", err)
	}
	if realtime.DatabaseURL != "" || realtime.RedisURL == "" || realtime.NATSURL == "" {
		t.Errorf("unexpected Realtime dependencies: database=%t redis=%t nats=%t", realtime.DatabaseURL != "", realtime.RedisURL != "", realtime.NATSURL != "")
	}
	realtimeNATSURL, err := url.Parse(realtime.NATSURL)
	if err != nil || realtimeNATSURL.User.Username() != "chirypto_realtime" || realtimeNATSURL.Host != "127.0.0.1:4222" {
		t.Errorf("Realtime NATS identity = %q, want chirypto_realtime", realtime.NATSURL)
	}
}

func TestLoadForValidatesConnectionURLWithoutExposingCredentials(t *testing.T) {
	_, err := loadFor(lookup(map[string]string{
		"CHIRYPTO_API_DATABASE_URL": "postgres://user:secret",
	}), API)
	if err == nil || err.Error() != "CHIRYPTO_API_DATABASE_URL must be a valid PostgreSQL connection URL" {
		t.Fatalf("error = %v, want safe connection URL validation error", err)
	}
	if err != nil && strings.Contains(err.Error(), "secret") {
		t.Fatalf("configuration error exposed a credential: %v", err)
	}
}

func TestProductionRejectsEmptyOrInsecureDependencyURLs(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":      "production",
		"CHIRYPTO_API_HTTP_ADDR":    "0.0.0.0:8080",
		"CHIRYPTO_API_METRICS_ADDR": "127.0.0.1:9093",
		"CHIRYPTO_API_DATABASE_URL": " ",
	}
	if _, err := loadFor(lookup(values), API); err == nil || err.Error() != "CHIRYPTO_API_DATABASE_URL must be set in production" {
		t.Fatalf("empty production URL error = %v", err)
	}
	values["CHIRYPTO_API_DATABASE_URL"] = "postgres://app:secret@postgres/app_db?sslmode=disable"
	if _, err := loadFor(lookup(values), API); err == nil || err.Error() != "CHIRYPTO_API_DATABASE_URL must be a valid PostgreSQL connection URL" {
		t.Fatalf("insecure production URL error = %v", err)
	}
}

func TestProductionRequiresServiceSpecificNATSURL(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":      "production",
		"CHIRYPTO_API_HTTP_ADDR":    "0.0.0.0:8080",
		"CHIRYPTO_API_METRICS_ADDR": "127.0.0.1:9093",
		"CHIRYPTO_API_DATABASE_URL": "postgres://app:secret@postgres/app_db?sslmode=verify-full",
		"CHIRYPTO_REDIS_URL":        "rediss://:secret@redis:6379/0",
		"CHIRYPTO_NATS_URL":         "tls://shared:secret@nats:4222",
	}
	if _, err := loadFor(lookup(values), API); err == nil || err.Error() != "CHIRYPTO_API_NATS_URL must be set in production" {
		t.Fatalf("shared production NATS URL error = %v, want required API-specific URL", err)
	}
}

func TestLoadForRequiresProductionDependencyAndGRPCSettings(t *testing.T) {
	apiValues := map[string]string{
		"CHIRYPTO_ENVIRONMENT":      "production",
		"CHIRYPTO_API_HTTP_ADDR":    "0.0.0.0:8080",
		"CHIRYPTO_API_METRICS_ADDR": "127.0.0.1:9093",
	}
	if _, err := loadFor(lookup(apiValues), API); err == nil || err.Error() != "CHIRYPTO_API_DATABASE_URL must be set in production" {
		t.Fatalf("API error = %v, want required database URL", err)
	}
	apiValues["CHIRYPTO_API_DATABASE_URL"] = "postgres://app:secret@postgres/app_db?sslmode=verify-full"
	apiValues["CHIRYPTO_REDIS_URL"] = "rediss://:secret@redis:6379/0"
	apiValues["CHIRYPTO_API_NATS_URL"] = "tls://api:secret@nats:4222"
	if _, err := loadFor(lookup(apiValues), API); err == nil || err.Error() != "CHIRYPTO_MARKETDATA_GRPC_TARGET must be set in production" {
		t.Fatalf("API error = %v, want required Market Data gRPC target", err)
	}
	apiValues["CHIRYPTO_MARKETDATA_GRPC_TARGET"] = "marketdata:9090"
	if _, err := loadFor(lookup(apiValues), API); err == nil || err.Error() != "CHIRYPTO_MARKETDATA_GRPC_CA_FILE must be set in production" {
		t.Fatalf("API error = %v, want required gRPC server CA", err)
	}
	for key, value := range testGRPCClientTLSConfiguration() {
		apiValues[key] = value
	}
	if _, err := loadFor(lookup(apiValues), API); err == nil || err.Error() != "JWT signing key configuration must be set in production" {
		t.Fatalf("API error = %v, want next required JWT configuration", err)
	}

	marketValues := map[string]string{
		"CHIRYPTO_ENVIRONMENT":             "production",
		"CHIRYPTO_MARKETDATA_HTTP_ADDR":    "0.0.0.0:8081",
		"CHIRYPTO_MARKETDATA_METRICS_ADDR": "127.0.0.1:9091",
		"CHIRYPTO_MARKETDATA_DATABASE_URL": "postgres://market:secret@postgres/market_db?sslmode=verify-full",
		"CHIRYPTO_REDIS_URL":               "rediss://:secret@redis:6379/0",
		"CHIRYPTO_MARKETDATA_NATS_URL":     "tls://marketdata:secret@nats:4222",
	}
	if _, err := loadFor(lookup(marketValues), MarketData); err == nil || err.Error() != "CHIRYPTO_MARKETDATA_GRPC_ADDR must be set in production" {
		t.Fatalf("Market Data error = %v, want required gRPC address", err)
	}
	marketValues["CHIRYPTO_MARKETDATA_GRPC_ADDR"] = "0.0.0.0:9090"
	for key, value := range testGRPCServerTLSConfiguration() {
		marketValues[key] = value
	}
	got, err := loadFor(lookup(marketValues), MarketData)
	if err != nil {
		t.Fatalf("load production Market Data config: %v", err)
	}
	if got.GRPCAddress != "0.0.0.0:9090" {
		t.Errorf("gRPC address = %q", got.GRPCAddress)
	}

	realtimeValues := map[string]string{
		"CHIRYPTO_ENVIRONMENT":           "production",
		"CHIRYPTO_REALTIME_HTTP_ADDR":    "0.0.0.0:8082",
		"CHIRYPTO_REALTIME_METRICS_ADDR": "127.0.0.1:9092",
	}
	if _, err := loadFor(lookup(realtimeValues), Realtime); err == nil || err.Error() != "CHIRYPTO_REDIS_URL must be set in production" {
		t.Fatalf("Realtime error = %v, want required Redis URL", err)
	}
}

func testGRPCClientTLSConfiguration() map[string]string {
	return map[string]string{
		"CHIRYPTO_MARKETDATA_GRPC_CA_FILE":   "certs/marketdata-ca.pem",
		"CHIRYPTO_API_GRPC_CLIENT_CERT_FILE": "certs/api-client.pem",
		"CHIRYPTO_API_GRPC_CLIENT_KEY_FILE":  "certs/api-client-key.pem",
	}
}

func testRealtimeGRPCClientTLSConfiguration() map[string]string {
	return map[string]string{
		"CHIRYPTO_MARKETDATA_GRPC_CA_FILE":        "certs/marketdata-ca.pem",
		"CHIRYPTO_REALTIME_GRPC_CLIENT_CERT_FILE": "certs/realtime-client.pem",
		"CHIRYPTO_REALTIME_GRPC_CLIENT_KEY_FILE":  "certs/realtime-client-key.pem",
	}
}

func testGRPCServerTLSConfiguration() map[string]string {
	return map[string]string{
		"CHIRYPTO_MARKETDATA_GRPC_SERVER_CERT_FILE": "certs/marketdata-server.pem",
		"CHIRYPTO_MARKETDATA_GRPC_SERVER_KEY_FILE":  "certs/marketdata-server-key.pem",
		"CHIRYPTO_MARKETDATA_GRPC_CLIENT_CA_FILE":   "certs/api-client-ca.pem",
	}
}

func lookup(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func testJWTConfiguration() map[string]string {
	seed := make([]byte, ed25519.SeedSize)
	for index := range seed {
		seed[index] = byte(index + 1)
	}
	privateKey := ed25519.NewKeyFromSeed(seed)
	publicKey := privateKey.Public().(ed25519.PublicKey)
	publicKeys, err := json.Marshal(map[string]string{"test-key": base64.StdEncoding.EncodeToString(publicKey)})
	if err != nil {
		panic(err)
	}
	refreshKey := make([]byte, 32)
	for index := range refreshKey {
		refreshKey[index] = byte(255 - index)
	}
	refreshKeys, err := json.Marshal(map[string]string{"test-refresh-key": base64.StdEncoding.EncodeToString(refreshKey)})
	if err != nil {
		panic(err)
	}
	return map[string]string{
		"CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID":                "test-key",
		"CHIRYPTO_AUTH_JWT_SIGNING_KEY":                  base64.StdEncoding.EncodeToString(privateKey),
		"CHIRYPTO_AUTH_JWT_PUBLIC_KEYS":                  string(publicKeys),
		"CHIRYPTO_AUTH_REFRESH_DERIVATION_ACTIVE_KEY_ID": "test-refresh-key",
		"CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS":          string(refreshKeys),
	}
}
