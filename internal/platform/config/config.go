package config

import (
	"errors"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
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
	Environment Environment
	LogLevel    slog.Level
	HTTPAddress string
	GRPCAddress string
	DatabaseURL string
	RedisURL    string
	NATSURL     string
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
		cfg.NATSURL, err = dependencyURL(lookupEnv, "CHIRYPTO_NATS_URL", cfg.Environment, localNATSURL(lookupEnv), "NATS")
		if err != nil {
			return Config{}, err
		}
	}
	if service == MarketData {
		grpcAddress := "127.0.0.1:9090"
		grpcEnvName := "CHIRYPTO_MARKETDATA_GRPC_ADDR"
		grpcValue, grpcExists := lookupEnv(grpcEnvName)
		if cfg.Environment == Production && !grpcExists {
			return Config{}, errors.New(grpcEnvName + " must be set in production")
		}
		if grpcExists {
			grpcAddress = strings.TrimSpace(grpcValue)
		}
		if err := validateAddress(grpcAddress); err != nil {
			return Config{}, errors.New(grpcEnvName + " must be a host:port with a port between 1 and 65535")
		}
		cfg.GRPCAddress = grpcAddress
	}
	return cfg, nil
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

func serviceRequiresRedis(service Service) bool {
	return service == API || service == MarketData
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

func localNATSURL(lookupEnv func(string) (string, bool)) string {
	user, userExists := lookupEnv("CHIRYPTO_NATS_USER")
	password, passwordExists := lookupEnv("CHIRYPTO_NATS_PASSWORD")
	if !userExists || !passwordExists || user == "" || password == "" {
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
