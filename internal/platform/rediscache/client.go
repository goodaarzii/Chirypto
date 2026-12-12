package rediscache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

type Settings struct {
	DialTimeout     time.Duration
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	PoolTimeout     time.Duration
	ConnectTimeout  time.Duration
	PoolSize        int
	MinIdleConns    int
	MaxIdleConns    int
	MaxActiveConns  int
	MaxRetries      int
	MinRetryBackoff time.Duration
	MaxRetryBackoff time.Duration
}

func DefaultSettings() Settings {
	return Settings{
		DialTimeout:     2 * time.Second,
		ReadTimeout:     2 * time.Second,
		WriteTimeout:    2 * time.Second,
		PoolTimeout:     3 * time.Second,
		ConnectTimeout:  3 * time.Second,
		PoolSize:        16,
		MinIdleConns:    1,
		MaxIdleConns:    8,
		MaxActiveConns:  24,
		MaxRetries:      3,
		MinRetryBackoff: 100 * time.Millisecond,
		MaxRetryBackoff: 500 * time.Millisecond,
	}
}

type Client struct {
	client *redis.Client
}

const rateLimitScript = `
local count = redis.call('INCR', KEYS[1])
if redis.call('PTTL', KEYS[1]) < 0 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
return count
`

func NewClient(ctx context.Context, connectionURL string, settings Settings) (*Client, error) {
	if err := validateSettings(settings); err != nil {
		return nil, err
	}
	options, err := redis.ParseURL(connectionURL)
	if err != nil {
		return nil, errors.New("invalid Redis connection configuration")
	}
	options.DialTimeout = settings.DialTimeout
	options.ReadTimeout = settings.ReadTimeout
	options.WriteTimeout = settings.WriteTimeout
	options.PoolTimeout = settings.PoolTimeout
	options.PoolSize = settings.PoolSize
	options.MinIdleConns = settings.MinIdleConns
	options.MaxIdleConns = settings.MaxIdleConns
	options.MaxActiveConns = settings.MaxActiveConns
	options.MaxRetries = settings.MaxRetries
	options.MinRetryBackoff = settings.MinRetryBackoff
	options.MaxRetryBackoff = settings.MaxRetryBackoff
	client := redis.NewClient(options)

	connectCtx, cancel := context.WithTimeout(ctx, settings.ConnectTimeout)
	defer cancel()
	if err := client.Ping(connectCtx).Err(); err != nil {
		_ = client.Close()
		return nil, errors.New("Redis dependency is unavailable")
	}
	return &Client{client: client}, nil
}

func (c *Client) Check(ctx context.Context) error {
	if c == nil || c.client == nil {
		return errors.New("Redis client is not initialized")
	}
	if err := c.client.Ping(ctx).Err(); err != nil {
		return errors.New("Redis dependency is unavailable")
	}
	return nil
}

func (c *Client) Allow(ctx context.Context, key string, limit int64, window time.Duration) (bool, error) {
	if c == nil || c.client == nil {
		return false, errors.New("Redis client is not initialized")
	}
	if len(key) == 0 || len(key) > 256 || limit < 1 || limit > 10000 || window < time.Millisecond || window > 24*time.Hour {
		return false, errors.New("invalid rate-limit settings")
	}
	count, err := c.client.Eval(ctx, rateLimitScript, []string{key}, window.Milliseconds()).Int64()
	if err != nil {
		return false, errors.New("Redis rate-limit operation failed")
	}
	return count <= limit, nil
}

func (c *Client) Close() error {
	if c == nil || c.client == nil {
		return nil
	}
	return c.client.Close()
}

func validateSettings(settings Settings) error {
	if settings.DialTimeout <= 0 || settings.ReadTimeout <= 0 || settings.WriteTimeout <= 0 ||
		settings.PoolTimeout <= 0 || settings.ConnectTimeout <= 0 || settings.PoolSize < 1 ||
		settings.MinIdleConns < 0 || settings.MaxIdleConns < settings.MinIdleConns ||
		settings.MaxActiveConns < settings.PoolSize || settings.MaxRetries < 0 ||
		settings.MinRetryBackoff < 0 || settings.MaxRetryBackoff < settings.MinRetryBackoff {
		return errors.New("invalid Redis client settings")
	}
	return nil
}
