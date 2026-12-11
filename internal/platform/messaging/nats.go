package messaging

import (
	"context"
	"errors"
	"time"

	"github.com/nats-io/nats.go"
)

type Settings struct {
	ConnectTimeout time.Duration
	ReconnectWait  time.Duration
	MaxReconnects  int
}

func DefaultSettings() Settings {
	return Settings{
		ConnectTimeout: 3 * time.Second,
		ReconnectWait:  time.Second,
		MaxReconnects:  5,
	}
}

type Client struct {
	connection *nats.Conn
}

func NewNATSClient(ctx context.Context, name, connectionURL string, settings Settings) (*Client, error) {
	if err := validateSettings(settings); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	connection, err := nats.Connect(connectionURL,
		nats.Name(name),
		nats.Timeout(settings.ConnectTimeout),
		nats.ReconnectWait(settings.ReconnectWait),
		nats.MaxReconnects(settings.MaxReconnects),
	)
	if err != nil {
		return nil, errors.New("NATS dependency is unavailable")
	}
	return &Client{connection: connection}, nil
}

func (c *Client) Check(ctx context.Context) error {
	if c == nil || c.connection == nil {
		return errors.New("NATS client is not initialized")
	}
	if !c.connection.IsConnected() {
		return errors.New("NATS dependency is unavailable")
	}
	if err := c.connection.FlushWithContext(ctx); err != nil {
		return errors.New("NATS dependency is unavailable")
	}
	return nil
}

func (c *Client) Close() error {
	if c != nil && c.connection != nil {
		c.connection.Close()
	}
	return nil
}

func validateSettings(settings Settings) error {
	if settings.ConnectTimeout <= 0 || settings.ReconnectWait <= 0 || settings.MaxReconnects < 0 {
		return errors.New("invalid NATS client settings")
	}
	return nil
}
