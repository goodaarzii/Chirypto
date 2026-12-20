package rediscache

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	apprealtime "github.com/goodaarzii/Chirypto/internal/app/realtime"
)

const maxBrowserTicketTTL = 30 * time.Second

func (c *Client) StoreBrowserTicket(ctx context.Context, digest string, ticket apprealtime.BrowserTicket, ttl time.Duration) error {
	if c == nil || c.client == nil || ctx == nil || !validBrowserTicketDigest(digest) ||
		ticket.UserID == uuid.Nil || ticket.SessionID == uuid.Nil || ticket.Origin == "" || len(ticket.Origin) > 512 ||
		ticket.TicketExpiresAt.IsZero() || ticket.AccessExpires.IsZero() || ticket.TicketExpiresAt.After(ticket.AccessExpires) ||
		ttl < time.Millisecond || ttl > maxBrowserTicketTTL {
		return errors.New("invalid browser ticket write")
	}
	value, err := json.Marshal(ticket)
	if err != nil {
		return errors.New("browser ticket encoding failed")
	}
	stored, err := c.client.SetNX(ctx, browserTicketKey(digest), value, ttl).Result()
	if err != nil || !stored {
		return errors.New("Redis browser ticket write failed")
	}
	return nil
}

func (c *Client) ConsumeBrowserTicket(ctx context.Context, digest, origin string) (apprealtime.BrowserTicket, bool, error) {
	if c == nil || c.client == nil || ctx == nil || !validBrowserTicketDigest(digest) || origin == "" || len(origin) > 512 {
		return apprealtime.BrowserTicket{}, false, errors.New("invalid browser ticket read")
	}
	value, err := c.client.Eval(ctx, consumeBrowserTicketScript, []string{browserTicketKey(digest)}, origin).Text()
	if err != nil {
		return apprealtime.BrowserTicket{}, false, errors.New("Redis browser ticket read failed")
	}
	if value == "" {
		return apprealtime.BrowserTicket{}, false, nil
	}
	var ticket apprealtime.BrowserTicket
	if err := json.Unmarshal([]byte(value), &ticket); err != nil || ticket.UserID == uuid.Nil || ticket.SessionID == uuid.Nil ||
		ticket.Origin != origin || ticket.TicketExpiresAt.IsZero() || ticket.AccessExpires.IsZero() || ticket.TicketExpiresAt.After(ticket.AccessExpires) {
		return apprealtime.BrowserTicket{}, false, errors.New("Redis browser ticket record is invalid")
	}
	return ticket, true, nil
}

func validBrowserTicketDigest(digest string) bool {
	if len(digest) != 64 || strings.ToLower(digest) != digest {
		return false
	}
	decoded, err := hex.DecodeString(digest)
	return err == nil && len(decoded) == 32
}

func browserTicketKey(digest string) string {
	return "realtime:browser-ticket:v1:" + digest
}
