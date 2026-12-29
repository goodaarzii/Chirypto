package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Environment string

const (
	Development Environment = "development"
	Test        Environment = "test"
	Production  Environment = "production"
)

type Service string

const (
	API         Service = "api"
	MarketData  Service = "marketdata"
	Realtime    Service = "realtime"
	AlertWorker Service = "alertworker"
)

type Config struct {
	Environment                    Environment
	LogLevel                       slog.Level
	HTTPAddress                    string
	GRPCAddress                    string
	MarketDataGRPCAddress          string
	MarketDataGRPCClientTLS        GRPCClientTLSConfig
	MarketDataGRPCServerTLS        GRPCServerTLSConfig
	MarketDataPublicDisplayEnabled bool
	MetricsAddress                 string
	OTLPTraceEndpoint              string
	DatabaseURL                    string
	RedisURL                       string
	NATSURL                        string
	MarketDataPollEnabled          bool
	MarketDataPollInterval         time.Duration
	AuthJWT                        JWTKeyConfig
	RealtimeJWTVerificationKeys    map[string]ed25519.PublicKey
	BrowserAllowedOrigins          []string
	TrustedProxyCIDRs              []netip.Prefix
	RefreshTokenKeys               RefreshTokenKeyConfig
}

type JWTKeyConfig struct {
	ActiveKeyID      string
	SigningKey       ed25519.PrivateKey
	VerificationKeys map[string]ed25519.PublicKey
}

type RefreshTokenKeyConfig struct {
	ActiveKeyID string
	Keys        map[string][]byte
}

type GRPCClientTLSConfig struct {
	RootCAFile      string
	CertificateFile string
	PrivateKeyFile  string
}

func (c GRPCClientTLSConfig) Enabled() bool {
	return c.RootCAFile != "" && c.CertificateFile != "" && c.PrivateKeyFile != ""
}

type GRPCServerTLSConfig struct {
	CertificateFile string
	PrivateKeyFile  string
	ClientCAFile    string
}

func (c GRPCServerTLSConfig) Enabled() bool {
	return c.CertificateFile != "" && c.PrivateKeyFile != "" && c.ClientCAFile != ""
}

func Load() (Config, error) {
	return load(os.LookupEnv)
}

func LoadFor(service Service) (Config, error) {
	return loadFor(os.LookupEnv, service)
}

func loadFor(lookupEnv func(string) (string, bool), service Service) (Config, error) {
	cfg, err := load(lookupEnv)
	if err != nil {
		return Config{}, err
	}

	envName, defaultAddress, ok := serviceAddress(service)
	if !ok {
		return Config{}, errors.New("service must be api, marketdata, realtime, or alertworker")
	}

	address := defaultAddress
	value, exists := lookupEnv(envName)
	if cfg.Environment == Production && !exists {
		return Config{}, errors.New(envName + " must be set in production")
	}
	if exists {
		address = strings.TrimSpace(value)
	}
	if err := validateAddress(address); err != nil {
		return Config{}, errors.New(envName + " must be a host:port with a port between 1 and 65535")
	}
	cfg.HTTPAddress = address
	if metricsEnvName, defaultMetricsAddress, hasMetrics := serviceMetricsAddress(service); hasMetrics {
		metricsAddress := defaultMetricsAddress
		metricsValue, metricsExists := lookupEnv(metricsEnvName)
		if cfg.Environment == Production && !metricsExists {
			return Config{}, errors.New(metricsEnvName + " must be set in production")
		}
		if metricsExists {
			metricsAddress = strings.TrimSpace(metricsValue)
		}
		if err := validateMetricsAddress(metricsAddress); err != nil {
			return Config{}, errors.New(metricsEnvName + " must use a loopback or private host:port with a port between 1 and 65535")
		}
		cfg.MetricsAddress = metricsAddress
	}
	if endpoint, exists := lookupEnv(otelTraceEndpointEnv); exists && strings.TrimSpace(endpoint) != "" {
		if cfg.Environment == Production {
			return Config{}, errors.New(otelTraceEndpointEnv + " is supported only in development and test")
		}
		endpoint = strings.TrimSpace(endpoint)
		if err := validatePrivateHostPort(endpoint); err != nil {
			return Config{}, errors.New(otelTraceEndpointEnv + " must use a loopback or private host:port with a port between 1 and 65535")
		}
		cfg.OTLPTraceEndpoint = endpoint
	}

	cfg.DatabaseURL, err = dependencyURL(lookupEnv, databaseEnvironmentName(service), cfg.Environment, localDatabaseURL(lookupEnv, service), "PostgreSQL")
	if err != nil {
		return Config{}, err
	}
	if serviceRequiresRedis(service) {
		cfg.RedisURL, err = dependencyURL(lookupEnv, "CHIRYPTO_REDIS_URL", cfg.Environment, localRedisURL(lookupEnv), "Redis")
		if err != nil {
			return Config{}, err
		}
	}
	if serviceRequiresNATS(service) {
		envName := natsEnvironmentName(service)
		cfg.NATSURL, err = dependencyURL(lookupEnv, envName, cfg.Environment, localNATSURL(lookupEnv, service), "NATS")
		if err != nil {
			return Config{}, err
		}
	}
	if service == API || service == Realtime {
		cfg.TrustedProxyCIDRs, err = loadTrustedProxyCIDRs(lookupEnv)
		if err != nil {
			return Config{}, err
		}
		cfg.BrowserAllowedOrigins, err = loadBrowserAllowedOrigins(lookupEnv, cfg.Environment)
		if err != nil {
			return Config{}, err
		}
	}
	if service == API || service == Realtime || service == AlertWorker {
		grpcAddress, err := marketDataGRPCTarget(lookupEnv, cfg.Environment)
		if err != nil {
			return Config{}, err
		}
		cfg.MarketDataGRPCAddress = grpcAddress
		cfg.MarketDataGRPCClientTLS, err = marketDataGRPCClientTLSConfig(lookupEnv, cfg.Environment, service)
		if err != nil {
			return Config{}, err
		}
		if service == API {
			cfg.MarketDataPublicDisplayEnabled, err = marketDataPublicDisplayEnabled(lookupEnv, cfg.Environment)
			if err != nil {
				return Config{}, err
			}
		}
	}
	if service == MarketData {
		grpcAddress, err := marketDataGRPCAddress(lookupEnv, cfg.Environment)
		if err != nil {
			return Config{}, err
		}
		cfg.GRPCAddress = grpcAddress
		cfg.MarketDataGRPCServerTLS, err = marketDataGRPCServerTLSConfig(lookupEnv, cfg.Environment)
		if err != nil {
			return Config{}, err
		}
		cfg.MarketDataPollEnabled, err = marketDataPollEnabled(lookupEnv)
		if err != nil {
			return Config{}, err
		}
		cfg.MarketDataPollInterval, err = marketDataPollInterval(lookupEnv)
		if err != nil {
			return Config{}, err
		}
		if cfg.MarketDataPollEnabled && cfg.DatabaseURL == "" {
			return Config{}, errors.New("CHIRYPTO_MARKETDATA_DATABASE_URL must be configured when market data polling is enabled")
		}
	}
	if service == API {
		cfg.AuthJWT, err = loadJWTKeyConfig(lookupEnv, cfg.Environment)
		if err != nil {
			return Config{}, err
		}
		cfg.RefreshTokenKeys, err = loadRefreshTokenKeyConfig(lookupEnv, cfg.Environment)
		if err != nil {
			return Config{}, err
		}
	} else if service == Realtime {
		cfg.RealtimeJWTVerificationKeys, err = loadJWTVerificationKeyRing(lookupEnv, cfg.Environment)
		if err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

func loadTrustedProxyCIDRs(lookupEnv func(string) (string, bool)) ([]netip.Prefix, error) {
	const envName = "CHIRYPTO_TRUSTED_PROXY_CIDRS"
	raw, exists := lookupEnv(envName)
	if !exists || strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	if len(raw) > 4096 {
		return nil, errors.New(envName + " must be at most 4096 bytes")
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 32 {
		return nil, errors.New(envName + " must contain at most 32 CIDRs")
	}
	prefixes := make([]netip.Prefix, 0, len(parts))
	seen := make(map[netip.Prefix]struct{}, len(parts))
	for _, part := range parts {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(part))
		if err != nil {
			return nil, errors.New(envName + " must contain valid CIDRs")
		}
		prefix = prefix.Masked()
		if prefix.Bits() == 0 {
			return nil, errors.New(envName + " must not trust all IP addresses")
		}
		if _, duplicate := seen[prefix]; duplicate {
			return nil, errors.New(envName + " must not contain duplicate CIDRs")
		}
		seen[prefix] = struct{}{}
		prefixes = append(prefixes, prefix)
	}
	return prefixes, nil
}

func loadBrowserAllowedOrigins(lookupEnv func(string) (string, bool), environment Environment) ([]string, error) {
	const envName = "CHIRYPTO_BROWSER_ALLOWED_ORIGINS"
	rawOrigins, exists := lookupEnv(envName)
	if !exists || strings.TrimSpace(rawOrigins) == "" {
		return nil, nil
	}
	parts := strings.Split(rawOrigins, ",")
	if len(parts) > 32 {
		return nil, errors.New(envName + " must contain at most 32 origins")
	}
	origins := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		origin := strings.TrimSpace(part)
		if !validBrowserOrigin(origin, environment) {
			return nil, errors.New(envName + " contains an invalid origin")
		}
		if _, exists := seen[origin]; exists {
			return nil, errors.New(envName + " contains a duplicate origin")
		}
		seen[origin] = struct{}{}
		origins = append(origins, origin)
	}
	return origins, nil
}

func validBrowserOrigin(origin string, environment Environment) bool {
	if origin == "" || len(origin) > 512 || strings.Contains(origin, "*") {
		return false
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Opaque != "" || parsed.User != nil || parsed.Host == "" || parsed.Path != "" ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" {
		return false
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return false
	}
	if parsed.Host != strings.ToLower(parsed.Host) || parsed.Hostname() == "" {
		return false
	}
	port := parsed.Port()
	if port != "" {
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return false
		}
	}
	if port == "443" && parsed.Scheme == "https" || port == "80" && parsed.Scheme == "http" {
		return false
	}
	if parsed.Scheme == "http" {
		if environment == Production {
			return false
		}
		host := parsed.Hostname()
		ip := net.ParseIP(host)
		if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
			return false
		}
	}
	return parsed.String() == origin
}

func loadRefreshTokenKeyConfig(lookupEnv func(string) (string, bool), environment Environment) (RefreshTokenKeyConfig, error) {
	activeKeyID, hasActiveKeyID := lookupEnv("CHIRYPTO_AUTH_REFRESH_DERIVATION_ACTIVE_KEY_ID")
	rawKeys, hasKeys := lookupEnv("CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS")
	if !hasActiveKeyID && !hasKeys {
		if environment == Production {
			return RefreshTokenKeyConfig{}, errors.New("refresh-token derivation key configuration must be set in production")
		}
		return RefreshTokenKeyConfig{}, nil
	}
	activeKeyID = strings.TrimSpace(activeKeyID)
	if !hasActiveKeyID || !hasKeys || !validJWTKeyID(activeKeyID) || strings.TrimSpace(rawKeys) == "" || len(rawKeys) > 8192 {
		return RefreshTokenKeyConfig{}, errors.New("refresh-token derivation active key ID and key ring must be configured together")
	}
	var encodedKeys map[string]string
	if err := json.Unmarshal([]byte(rawKeys), &encodedKeys); err != nil || len(encodedKeys) == 0 || len(encodedKeys) > 16 {
		return RefreshTokenKeyConfig{}, errors.New("CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS must be a JSON key-ID map")
	}
	keys := make(map[string][]byte, len(encodedKeys))
	for keyID, encodedKey := range encodedKeys {
		if !validJWTKeyID(keyID) {
			return RefreshTokenKeyConfig{}, errors.New("refresh-token derivation key ring contains an invalid key ID")
		}
		key, err := base64.StdEncoding.Strict().DecodeString(encodedKey)
		if err != nil || len(key) != 32 {
			return RefreshTokenKeyConfig{}, errors.New("refresh-token derivation key ring contains an invalid key")
		}
		keys[keyID] = key
	}
	if _, ok := keys[activeKeyID]; !ok {
		return RefreshTokenKeyConfig{}, errors.New("active refresh-token derivation key is not in the key ring")
	}
	return RefreshTokenKeyConfig{ActiveKeyID: activeKeyID, Keys: keys}, nil
}

func loadJWTKeyConfig(lookupEnv func(string) (string, bool), environment Environment) (JWTKeyConfig, error) {
	keyID, hasKeyID := lookupEnv("CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID")
	rawSigningKey, hasSigningKey := lookupEnv("CHIRYPTO_AUTH_JWT_SIGNING_KEY")
	rawVerificationKeys, hasVerificationKeys := lookupEnv("CHIRYPTO_AUTH_JWT_PUBLIC_KEYS")
	configured := 0
	for _, present := range []bool{hasKeyID, hasSigningKey, hasVerificationKeys} {
		if present {
			configured++
		}
	}
	if configured == 0 {
		if environment == Production {
			return JWTKeyConfig{}, errors.New("JWT signing key configuration must be set in production")
		}
		return JWTKeyConfig{}, nil
	}
	if configured != 3 || strings.TrimSpace(keyID) == "" || strings.TrimSpace(rawSigningKey) == "" ||
		strings.TrimSpace(rawVerificationKeys) == "" || len(rawSigningKey) > 256 || len(rawVerificationKeys) > 8192 {
		return JWTKeyConfig{}, errors.New("JWT active key ID, signing key, and public keys must be configured together")
	}
	keyID = strings.TrimSpace(keyID)
	if !validJWTKeyID(keyID) {
		return JWTKeyConfig{}, errors.New("CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID is invalid")
	}
	signingBytes, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(rawSigningKey))
	if err != nil || len(signingBytes) != ed25519.PrivateKeySize {
		return JWTKeyConfig{}, errors.New("CHIRYPTO_AUTH_JWT_SIGNING_KEY must be a base64-encoded Ed25519 private key")
	}
	verificationKeys, err := parseJWTVerificationKeys(rawVerificationKeys)
	if err != nil {
		return JWTKeyConfig{}, err
	}
	privateKey := ed25519.PrivateKey(signingBytes)
	publicKey, ok := verificationKeys[keyID]
	if !ok || !ed25519.PublicKey(privateKey.Public().(ed25519.PublicKey)).Equal(publicKey) {
		return JWTKeyConfig{}, errors.New("active JWT signing key does not match the configured public key ring")
	}
	return JWTKeyConfig{ActiveKeyID: keyID, SigningKey: privateKey, VerificationKeys: verificationKeys}, nil
}

func loadJWTVerificationKeyRing(lookupEnv func(string) (string, bool), environment Environment) (map[string]ed25519.PublicKey, error) {
	if rawSigningKey, exists := lookupEnv("CHIRYPTO_AUTH_JWT_SIGNING_KEY"); exists && strings.TrimSpace(rawSigningKey) != "" {
		return nil, errors.New("Realtime must not be configured with a JWT signing key")
	}
	rawKeys, exists := lookupEnv("CHIRYPTO_AUTH_JWT_PUBLIC_KEYS")
	if !exists {
		if environment == Production {
			return nil, errors.New("CHIRYPTO_AUTH_JWT_PUBLIC_KEYS must be set in production")
		}
		return nil, nil
	}
	return parseJWTVerificationKeys(rawKeys)
}

func parseJWTVerificationKeys(rawKeys string) (map[string]ed25519.PublicKey, error) {
	if strings.TrimSpace(rawKeys) == "" || len(rawKeys) > 8192 {
		return nil, errors.New("CHIRYPTO_AUTH_JWT_PUBLIC_KEYS must be a JSON key-ID map")
	}
	var encodedKeys map[string]string
	if err := json.Unmarshal([]byte(rawKeys), &encodedKeys); err != nil || len(encodedKeys) == 0 || len(encodedKeys) > 16 {
		return nil, errors.New("CHIRYPTO_AUTH_JWT_PUBLIC_KEYS must be a JSON key-ID map")
	}
	verificationKeys := make(map[string]ed25519.PublicKey, len(encodedKeys))
	for id, encodedKey := range encodedKeys {
		if !validJWTKeyID(id) {
			return nil, errors.New("CHIRYPTO_AUTH_JWT_PUBLIC_KEYS contains an invalid key ID")
		}
		decodedKey, err := base64.StdEncoding.Strict().DecodeString(encodedKey)
		if err != nil || len(decodedKey) != ed25519.PublicKeySize {
			return nil, errors.New("CHIRYPTO_AUTH_JWT_PUBLIC_KEYS contains an invalid Ed25519 public key")
		}
		verificationKeys[id] = ed25519.PublicKey(decodedKey)
	}
	return verificationKeys, nil
}

func validJWTKeyID(keyID string) bool {
	if len(keyID) == 0 || len(keyID) > 64 {
		return false
	}
	for _, char := range keyID {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') && char != '-' && char != '_' && char != '.' {
			return false
		}
	}
	return true
}

func databaseEnvironmentName(service Service) string {
	switch service {
	case API:
		return "CHIRYPTO_API_DATABASE_URL"
	case MarketData:
		return "CHIRYPTO_MARKETDATA_DATABASE_URL"
	case AlertWorker:
		return "CHIRYPTO_ALERTWORKER_DATABASE_URL"
	default:
		return ""
	}
}

func marketDataPollEnabled(lookupEnv func(string) (string, bool)) (bool, error) {
	value, exists := lookupEnv("CHIRYPTO_MARKETDATA_POLL_ENABLED")
	if !exists {
		return false, nil
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, errors.New("CHIRYPTO_MARKETDATA_POLL_ENABLED must be true or false")
	}
}

func marketDataPollInterval(lookupEnv func(string) (string, bool)) (time.Duration, error) {
	const defaultInterval = 5 * time.Minute
	value, exists := lookupEnv("CHIRYPTO_MARKETDATA_POLL_INTERVAL")
	if !exists {
		return defaultInterval, nil
	}
	interval, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil || interval < time.Second || interval > 24*time.Hour {
		return 0, errors.New("CHIRYPTO_MARKETDATA_POLL_INTERVAL must be at least 1s and no longer than 24h")
	}
	return interval, nil
}

func serviceRequiresRedis(service Service) bool {
	return service == API || service == MarketData || service == Realtime
}

func serviceRequiresNATS(service Service) bool {
	return service == API || service == MarketData || service == Realtime || service == AlertWorker
}

func dependencyURL(lookupEnv func(string) (string, bool), envName string, environment Environment, localValue string, dependency string) (string, error) {
	if envName == "" {
		return "", nil
	}
	value, exists := lookupEnv(envName)
	if !exists {
		if environment == Production {
			return "", errors.New(envName + " must be set in production")
		}
		value = localValue
	}
	value = strings.TrimSpace(value)
	if value == "" {
		if environment == Production {
			return "", errors.New(envName + " must be set in production")
		}
		return "", nil
	}
	if err := validateDependencyURL(value, dependency, environment); err != nil {
		return "", errors.New(envName + " must be a valid " + dependency + " connection URL")
	}
	return value, nil
}

func validateDependencyURL(value string, dependency string, environment Environment) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || parsed.User == nil {
		return errors.New("invalid connection URL")
	}
	password, hasPassword := parsed.User.Password()
	if !hasPassword || password == "" {
		return errors.New("connection URL must contain credentials")
	}
	switch dependency {
	case "PostgreSQL":
		if parsed.Scheme != "postgres" && parsed.Scheme != "postgresql" {
			return errors.New("invalid PostgreSQL URL scheme")
		}
		if environment == Production && parsed.Query().Get("sslmode") != "verify-full" {
			return errors.New("production PostgreSQL URLs must verify TLS certificates")
		}
	case "Redis":
		if parsed.Scheme != "redis" && parsed.Scheme != "rediss" {
			return errors.New("invalid Redis URL scheme")
		}
		if environment == Production && parsed.Scheme != "rediss" {
			return errors.New("production Redis connections must use TLS")
		}
	case "NATS":
		if parsed.Scheme != "nats" && parsed.Scheme != "tls" {
			return errors.New("invalid NATS URL scheme")
		}
		if environment == Production && parsed.Scheme != "tls" {
			return errors.New("production NATS connections must use TLS")
		}
	default:
		return errors.New("unsupported connection URL type")
	}
	return nil
}

func localDatabaseURL(lookupEnv func(string) (string, bool), service Service) string {
	var user, database, passwordEnvironment string
	switch service {
	case API:
		user, database, passwordEnvironment = "chirypto_app", "app_db", "CHIRYPTO_APP_DB_PASSWORD"
	case MarketData:
		user, database, passwordEnvironment = "chirypto_market", "market_db", "CHIRYPTO_MARKET_DB_PASSWORD"
	case AlertWorker:
		user, database, passwordEnvironment = "chirypto_alert", "alert_db", "CHIRYPTO_ALERT_DB_PASSWORD"
	default:
		return ""
	}
	password, exists := lookupEnv(passwordEnvironment)
	if !exists || password == "" {
		return ""
	}
	host := localHost(lookupEnv, "CHIRYPTO_POSTGRES_HOST", "127.0.0.1")
	port := localPort(lookupEnv, "CHIRYPTO_POSTGRES_PORT", "5432")
	return (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     net.JoinHostPort(host, port),
		Path:     database,
		RawQuery: "sslmode=disable",
	}).String()
}

func localRedisURL(lookupEnv func(string) (string, bool)) string {
	password, exists := lookupEnv("CHIRYPTO_REDIS_PASSWORD")
	if !exists || password == "" {
		return ""
	}
	host := localHost(lookupEnv, "CHIRYPTO_REDIS_HOST", "127.0.0.1")
	port := localPort(lookupEnv, "CHIRYPTO_REDIS_PORT", "6379")
	return (&url.URL{
		Scheme: "redis",
		User:   url.UserPassword("", password),
		Host:   net.JoinHostPort(host, port),
		Path:   "/0",
	}).String()
}

func natsEnvironmentName(service Service) string {
	switch service {
	case API:
		return "CHIRYPTO_API_NATS_URL"
	case MarketData:
		return "CHIRYPTO_MARKETDATA_NATS_URL"
	case Realtime:
		return "CHIRYPTO_REALTIME_NATS_URL"
	case AlertWorker:
		return "CHIRYPTO_ALERTWORKER_NATS_URL"
	default:
		return ""
	}
}

func localNATSURL(lookupEnv func(string) (string, bool), service Service) string {
	var user, passwordEnvironment string
	switch service {
	case API:
		user, passwordEnvironment = "chirypto_api", "CHIRYPTO_NATS_API_PASSWORD"
	case MarketData:
		user, passwordEnvironment = "chirypto_marketdata", "CHIRYPTO_NATS_MARKETDATA_PASSWORD"
	case Realtime:
		user, passwordEnvironment = "chirypto_realtime", "CHIRYPTO_NATS_REALTIME_PASSWORD"
	case AlertWorker:
		user, passwordEnvironment = "chirypto_alertworker", "CHIRYPTO_NATS_ALERTWORKER_PASSWORD"
	default:
		return ""
	}
	password, passwordExists := lookupEnv(passwordEnvironment)
	if !passwordExists || password == "" {
		password, passwordExists = lookupEnv("CHIRYPTO_NATS_PASSWORD")
	}
	if !passwordExists || password == "" {
		return ""
	}
	host := localHost(lookupEnv, "CHIRYPTO_NATS_HOST", "127.0.0.1")
	port := localPort(lookupEnv, "CHIRYPTO_NATS_PORT", "4222")
	return (&url.URL{
		Scheme: "nats",
		User:   url.UserPassword(user, password),
		Host:   net.JoinHostPort(host, port),
	}).String()
}

func localHost(lookupEnv func(string) (string, bool), environmentName string, fallback string) string {
	value, exists := lookupEnv(environmentName)
	if !exists || strings.TrimSpace(value) == "" {
		return fallback
	}
	return strings.TrimSpace(value)
}

func localPort(lookupEnv func(string) (string, bool), environmentName string, fallback string) string {
	value, exists := lookupEnv(environmentName)
	if !exists || strings.TrimSpace(value) == "" {
		return fallback
	}
	return strings.TrimSpace(value)
}

func serviceAddress(service Service) (envName, defaultAddress string, ok bool) {
	switch service {
	case API:
		return "CHIRYPTO_API_HTTP_ADDR", "127.0.0.1:8080", true
	case MarketData:
		return "CHIRYPTO_MARKETDATA_HTTP_ADDR", "127.0.0.1:8081", true
	case Realtime:
		return "CHIRYPTO_REALTIME_HTTP_ADDR", "127.0.0.1:8082", true
	case AlertWorker:
		return "CHIRYPTO_ALERTWORKER_HTTP_ADDR", "127.0.0.1:8083", true
	default:
		return "", "", false
	}
}

func serviceMetricsAddress(service Service) (envName, defaultAddress string, ok bool) {
	switch service {
	case MarketData:
		return "CHIRYPTO_MARKETDATA_METRICS_ADDR", "127.0.0.1:9091", true
	case Realtime:
		return "CHIRYPTO_REALTIME_METRICS_ADDR", "127.0.0.1:9092", true
	case API:
		return "CHIRYPTO_API_METRICS_ADDR", "127.0.0.1:9093", true
	case AlertWorker:
		return "CHIRYPTO_ALERTWORKER_METRICS_ADDR", "127.0.0.1:9094", true
	default:
		return "", "", false
	}
}

func marketDataGRPCAddress(lookupEnv func(string) (string, bool), environment Environment) (string, error) {
	const envName = "CHIRYPTO_MARKETDATA_GRPC_ADDR"
	return configuredGRPCAddress(lookupEnv, environment, envName)
}

func marketDataGRPCTarget(lookupEnv func(string) (string, bool), environment Environment) (string, error) {
	const envName = "CHIRYPTO_MARKETDATA_GRPC_TARGET"
	return configuredGRPCAddress(lookupEnv, environment, envName)
}

func configuredGRPCAddress(lookupEnv func(string) (string, bool), environment Environment, envName string) (string, error) {
	address := "127.0.0.1:9090"
	value, exists := lookupEnv(envName)
	if environment == Production && !exists {
		return "", errors.New(envName + " must be set in production")
	}
	if exists {
		address = strings.TrimSpace(value)
	}
	if err := validateAddress(address); err != nil {
		return "", errors.New(envName + " must be a host:port with a port between 1 and 65535")
	}
	return address, nil
}

func marketDataGRPCClientTLSConfig(lookupEnv func(string) (string, bool), environment Environment, service Service) (GRPCClientTLSConfig, error) {
	clientCertificateEnv := ""
	clientKeyEnv := ""
	switch service {
	case API:
		clientCertificateEnv = "CHIRYPTO_API_GRPC_CLIENT_CERT_FILE"
		clientKeyEnv = "CHIRYPTO_API_GRPC_CLIENT_KEY_FILE"
	case Realtime:
		clientCertificateEnv = "CHIRYPTO_REALTIME_GRPC_CLIENT_CERT_FILE"
		clientKeyEnv = "CHIRYPTO_REALTIME_GRPC_CLIENT_KEY_FILE"
	case AlertWorker:
		clientCertificateEnv = "CHIRYPTO_ALERTWORKER_GRPC_CLIENT_CERT_FILE"
		clientKeyEnv = "CHIRYPTO_ALERTWORKER_GRPC_CLIENT_KEY_FILE"
	default:
		return GRPCClientTLSConfig{}, errors.New("Market Data gRPC client service is invalid")
	}
	envNames := []string{
		"CHIRYPTO_MARKETDATA_GRPC_CA_FILE",
		clientCertificateEnv,
		clientKeyEnv,
	}
	files, err := configuredGRPCTLSFiles(lookupEnv, environment, envNames)
	if err != nil {
		return GRPCClientTLSConfig{}, err
	}
	return GRPCClientTLSConfig{RootCAFile: files[0], CertificateFile: files[1], PrivateKeyFile: files[2]}, nil
}

func marketDataGRPCServerTLSConfig(lookupEnv func(string) (string, bool), environment Environment) (GRPCServerTLSConfig, error) {
	envNames := []string{
		"CHIRYPTO_MARKETDATA_GRPC_SERVER_CERT_FILE",
		"CHIRYPTO_MARKETDATA_GRPC_SERVER_KEY_FILE",
		"CHIRYPTO_MARKETDATA_GRPC_CLIENT_CA_FILE",
	}
	files, err := configuredGRPCTLSFiles(lookupEnv, environment, envNames)
	if err != nil {
		return GRPCServerTLSConfig{}, err
	}
	return GRPCServerTLSConfig{CertificateFile: files[0], PrivateKeyFile: files[1], ClientCAFile: files[2]}, nil
}

func configuredGRPCTLSFiles(lookupEnv func(string) (string, bool), environment Environment, envNames []string) ([]string, error) {
	files := make([]string, len(envNames))
	configured := 0
	for index, envName := range envNames {
		if value, exists := lookupEnv(envName); exists {
			files[index] = strings.TrimSpace(value)
		}
		if files[index] != "" {
			configured++
		}
	}
	if environment == Production {
		for index, file := range files {
			if file == "" {
				return nil, errors.New(envNames[index] + " must be set in production")
			}
		}
	}
	if configured != 0 && configured != len(envNames) {
		return nil, errors.New("gRPC mutual TLS certificate, key, and CA file paths must be configured together")
	}
	return files, nil
}

func marketDataPublicDisplayEnabled(lookupEnv func(string) (string, bool), environment Environment) (bool, error) {
	const envName = "CHIRYPTO_MARKETDATA_PUBLIC_DISPLAY_ENABLED"
	enabled := environment != Production
	value, exists := lookupEnv(envName)
	if !exists {
		return enabled, nil
	}
	parsed, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return false, errors.New(envName + " must be true or false")
	}
	return parsed, nil
}

func validateAddress(address string) error {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if strings.TrimSpace(host) == "" {
		return errors.New("invalid listen host")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("invalid TCP port")
	}
	return nil
}

func validateMetricsAddress(address string) error {
	return validatePrivateHostPort(address)
}

func validatePrivateHostPort(address string) error {
	if err := validateAddress(address); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	parsed, err := netip.ParseAddr(host)
	if err != nil || (!parsed.IsLoopback() && !parsed.IsPrivate() && !parsed.IsLinkLocalUnicast()) {
		return errors.New("metrics listener must bind to a loopback or private address")
	}
	return nil
}

const otelTraceEndpointEnv = "CHIRYPTO_OTEL_EXPORTER_OTLP_ENDPOINT"

func load(lookupEnv func(string) (string, bool)) (Config, error) {
	environment := Development
	if value, ok := lookupEnv("CHIRYPTO_ENVIRONMENT"); ok {
		environment = Environment(strings.ToLower(strings.TrimSpace(value)))
	}

	switch environment {
	case Development, Test, Production:
	default:
		return Config{}, errors.New("CHIRYPTO_ENVIRONMENT must be development, test, or production")
	}

	logLevel := slog.LevelInfo
	if environment == Development {
		logLevel = slog.LevelDebug
	}
	if value, ok := lookupEnv("CHIRYPTO_LOG_LEVEL"); ok {
		parsedLevel, err := parseLogLevel(value)
		if err != nil {
			return Config{}, err
		}
		logLevel = parsedLevel
	}

	return Config{
		Environment: environment,
		LogLevel:    logLevel,
	}, nil
}

func parseLogLevel(value string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, errors.New("CHIRYPTO_LOG_LEVEL must be debug, info, warn, or error")
	}
}
