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
		service Service
		want    string
	}{
		{service: API, want: "127.0.0.1:8080"},
		{service: MarketData, want: "127.0.0.1:8081"},
		{service: Realtime, want: "127.0.0.1:8082"},
		{service: AlertWorker, want: "127.0.0.1:8083"},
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
		})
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
	for _, address := range []string{"", "not-an-address", "127.0.0.1:0", "127.0.0.1:65536"} {
		values := make(map[string]string, len(base)+1)
		for key, value := range base {
			values[key] = value
		}
		values["CHIRYPTO_MARKETDATA_METRICS_ADDR"] = address
		_, err := loadFor(lookup(values), MarketData)
		if err == nil || err.Error() != "CHIRYPTO_MARKETDATA_METRICS_ADDR must be a host:port with a port between 1 and 65535" {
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

func TestLoadForRequiresListenAddressInProduction(t *testing.T) {
	_, err := loadFor(lookup(map[string]string{"CHIRYPTO_ENVIRONMENT": "production"}), API)
	if err == nil || err.Error() != "CHIRYPTO_API_HTTP_ADDR must be set in production" {
		t.Fatalf("error = %v, want safe production address error", err)
	}

	want := "0.0.0.0:8080"
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":      "production",
		"CHIRYPTO_API_HTTP_ADDR":    want,
		"CHIRYPTO_API_DATABASE_URL": "postgres://app:secret@postgres/app_db?sslmode=verify-full",
		"CHIRYPTO_REDIS_URL":        "rediss://:secret@redis:6379/0",
		"CHIRYPTO_NATS_URL":         "tls://nats:secret@nats:4222",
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
}

func TestLoadForRequiresConfiguredJWTKeysInProduction(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":      "production",
		"CHIRYPTO_API_HTTP_ADDR":    "0.0.0.0:8080",
		"CHIRYPTO_API_DATABASE_URL": "postgres://app:secret@postgres/app_db?sslmode=verify-full",
		"CHIRYPTO_REDIS_URL":        "rediss://:secret@redis:6379/0",
		"CHIRYPTO_NATS_URL":         "tls://nats:secret@nats:4222",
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

func TestLoadForRequiresRefreshDerivationKeysInProduction(t *testing.T) {
	values := map[string]string{
		"CHIRYPTO_ENVIRONMENT":      "production",
		"CHIRYPTO_API_HTTP_ADDR":    "0.0.0.0:8080",
		"CHIRYPTO_API_DATABASE_URL": "postgres://app:secret@postgres/app_db?sslmode=verify-full",
		"CHIRYPTO_REDIS_URL":        "rediss://:secret@redis:6379/0",
		"CHIRYPTO_NATS_URL":         "tls://nats:secret@nats:4222",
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
		"CHIRYPTO_NATS_USER":          "local-user",
		"CHIRYPTO_NATS_PASSWORD":      "nats password",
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
	if got.GRPCAddress != "" {
		t.Errorf("API gRPC address = %q, want empty", got.GRPCAddress)
	}

	realtime, err := loadFor(lookup(values), Realtime)
	if err != nil {
		t.Fatalf("load Realtime config: %v", err)
	}
	if realtime.DatabaseURL != "" || realtime.RedisURL != "" || realtime.NATSURL == "" {
		t.Errorf("unexpected Realtime dependencies: database=%t redis=%t nats=%t", realtime.DatabaseURL != "", realtime.RedisURL != "", realtime.NATSURL != "")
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

func TestLoadForRequiresProductionDependencyAndGRPCSettings(t *testing.T) {
	apiValues := map[string]string{
		"CHIRYPTO_ENVIRONMENT":   "production",
		"CHIRYPTO_API_HTTP_ADDR": "0.0.0.0:8080",
	}
	if _, err := loadFor(lookup(apiValues), API); err == nil || err.Error() != "CHIRYPTO_API_DATABASE_URL must be set in production" {
		t.Fatalf("API error = %v, want required database URL", err)
	}

	marketValues := map[string]string{
		"CHIRYPTO_ENVIRONMENT":             "production",
		"CHIRYPTO_MARKETDATA_HTTP_ADDR":    "0.0.0.0:8081",
		"CHIRYPTO_MARKETDATA_METRICS_ADDR": "0.0.0.0:9091",
		"CHIRYPTO_MARKETDATA_DATABASE_URL": "postgres://market:secret@postgres/market_db?sslmode=verify-full",
		"CHIRYPTO_REDIS_URL":               "rediss://:secret@redis:6379/0",
		"CHIRYPTO_NATS_URL":                "tls://nats:secret@nats:4222",
	}
	if _, err := loadFor(lookup(marketValues), MarketData); err == nil || err.Error() != "CHIRYPTO_MARKETDATA_GRPC_ADDR must be set in production" {
		t.Fatalf("Market Data error = %v, want required gRPC address", err)
	}
	marketValues["CHIRYPTO_MARKETDATA_GRPC_ADDR"] = "0.0.0.0:9090"
	got, err := loadFor(lookup(marketValues), MarketData)
	if err != nil {
		t.Fatalf("load production Market Data config: %v", err)
	}
	if got.GRPCAddress != "0.0.0.0:9090" {
		t.Errorf("gRPC address = %q", got.GRPCAddress)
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
