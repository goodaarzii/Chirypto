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

const consumeBrowserTicketScript = `
local value = redis.call('GET', KEYS[1])
if not value then
  return ''
end
local ok, ticket = pcall(cjson.decode, value)
if not ok or type(ticket) ~= 'table' or ticket.origin ~= ARGV[1] then
  return ''
end
redis.call('DEL', KEYS[1])
return value
`

func NewClient(ctx context.Context, connectionURL string, settings Settings) (*Client, error) {
	if ctx == nil {
		return nil, errors.New("Redis client context is required")
	}
	client, err := NewClientWithoutPing(connectionURL, settings)
	if err != nil {
		return nil, err
	}
	connectCtx, cancel := context.WithTimeout(ctx, settings.ConnectTimeout)
	defer cancel()
	if err := client.client.Ping(connectCtx).Err(); err != nil {
		_ = client.Close()
		return nil, errors.New("Redis dependency is unavailable")
	}
	return client, nil
}

func NewClientWithoutPing(connectionURL string, settings Settings) (*Client, error) {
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
	return &Client{client: redis.NewClient(options)}, nil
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

func (c *Client) Get(ctx context.Context, key string) ([]byte, bool, error) {
	if c == nil || c.client == nil || ctx == nil || len(key) == 0 || len(key) > 256 {
		return nil, false, errors.New("invalid Redis cache read")
	}
	value, err := c.client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errors.New("Redis cache read failed")
	}
	if len(value) > maximumCacheValueSize {
		return nil, false, errors.New("Redis cache value exceeds the size limit")
	}
	return value, true, nil
}

func (c *Client) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if c == nil || c.client == nil || ctx == nil || len(key) == 0 || len(key) > 256 ||
		len(value) == 0 || len(value) > maximumCacheValueSize || ttl < time.Millisecond || ttl > 24*time.Hour {
		return errors.New("invalid Redis cache write")
	}
	if err := c.client.Set(ctx, key, value, ttl).Err(); err != nil {
		return errors.New("Redis cache write failed")
	}
	return nil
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

const maximumCacheValueSize = 1024 * 1024
