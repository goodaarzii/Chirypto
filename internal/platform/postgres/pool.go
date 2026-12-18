package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Settings struct {
	MaxConns        int32
	MinConns        int32
	MaxConnLifetime time.Duration
	MaxConnIdleTime time.Duration
	ConnectTimeout  time.Duration
}

func DefaultSettings() Settings {
	return Settings{
		MaxConns:        16,
		MinConns:        1,
		MaxConnLifetime: time.Hour,
		MaxConnIdleTime: 30 * time.Minute,
		ConnectTimeout:  3 * time.Second,
	}
}

func NewPool(ctx context.Context, connectionURL string, settings Settings) (*pgxpool.Pool, error) {
	return newPool(ctx, connectionURL, settings, true)
}

func NewPoolWithoutPing(ctx context.Context, connectionURL string, settings Settings) (*pgxpool.Pool, error) {
	return newPool(ctx, connectionURL, settings, false)
}

func newPool(ctx context.Context, connectionURL string, settings Settings, pingOnStart bool) (*pgxpool.Pool, error) {
	if err := validateSettings(settings); err != nil {
		return nil, err
	}
	poolConfig, err := pgxpool.ParseConfig(connectionURL)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection configuration")
	}
	poolConfig.MaxConns = settings.MaxConns
	poolConfig.MinConns = settings.MinConns
	poolConfig.MaxConnLifetime = settings.MaxConnLifetime
	poolConfig.MaxConnIdleTime = settings.MaxConnIdleTime
	poolConfig.ConnConfig.ConnectTimeout = settings.ConnectTimeout

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, errors.New("could not initialize PostgreSQL connection pool")
	}
	if !pingOnStart {
		return pool, nil
	}
	connectCtx, cancel := context.WithTimeout(ctx, settings.ConnectTimeout)
	defer cancel()
	if err := pool.Ping(connectCtx); err != nil {
		pool.Close()
		return nil, errors.New("PostgreSQL dependency is unavailable")
	}
	return pool, nil
}

func validateSettings(settings Settings) error {
	if settings.MaxConns < 1 || settings.MinConns < 0 || settings.MinConns > settings.MaxConns ||
		settings.ConnectTimeout <= 0 || settings.MaxConnLifetime < 0 || settings.MaxConnIdleTime < 0 {
		return errors.New("invalid PostgreSQL pool settings")
	}
	return nil
}
