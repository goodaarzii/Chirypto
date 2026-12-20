package realtime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const BrowserTicketLifetime = 30 * time.Second

var (
	ErrInvalidBrowserTicket     = errors.New("invalid browser ticket")
	ErrBrowserTicketUnavailable = errors.New("browser ticket service unavailable")
)

type BrowserTicket struct {
	UserID          uuid.UUID `json:"user_id"`
	SessionID       uuid.UUID `json:"session_id"`
	Origin          string    `json:"origin"`
	TicketExpiresAt time.Time `json:"ticket_expires_at"`
	AccessExpires   time.Time `json:"access_expires_at"`
}

type BrowserTicketStore interface {
	StoreBrowserTicket(context.Context, string, BrowserTicket, time.Duration) error
	ConsumeBrowserTicket(context.Context, string, string) (BrowserTicket, bool, error)
}

type BrowserTicketPrincipal struct {
	UserID        uuid.UUID
	SessionID     uuid.UUID
	AccessExpires time.Time
}

type BrowserTicketService struct {
	store BrowserTicketStore
	now   func() time.Time
}

func NewBrowserTicketService(store BrowserTicketStore, now func() time.Time) (*BrowserTicketService, error) {
	if store == nil || now == nil {
		return nil, errors.New("browser ticket store and clock are required")
	}
	return &BrowserTicketService{store: store, now: now}, nil
}

func (s *BrowserTicketService) Issue(ctx context.Context, principal BrowserTicketPrincipal, origin string) (string, time.Time, error) {
	if s == nil || s.store == nil || ctx == nil || principal.UserID == uuid.Nil || principal.SessionID == uuid.Nil ||
		origin == "" || len(origin) > 512 || principal.AccessExpires.IsZero() {
		return "", time.Time{}, ErrInvalidBrowserTicket
	}
	now := s.now().UTC()
	if !principal.AccessExpires.After(now) {
		return "", time.Time{}, ErrInvalidBrowserTicket
	}
	expiresAt := now.Add(BrowserTicketLifetime)
	if principal.AccessExpires.Before(expiresAt) {
		expiresAt = principal.AccessExpires.UTC()
	}
	ttl := expiresAt.Sub(now)
	if ttl < time.Millisecond {
		return "", time.Time{}, ErrInvalidBrowserTicket
	}

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", time.Time{}, fmt.Errorf("%w: generate ticket", ErrBrowserTicketUnavailable)
	}
	rawTicket := base64.RawURLEncoding.EncodeToString(secret)
	digest := sha256.Sum256(secret)
	if err := s.store.StoreBrowserTicket(ctx, hex.EncodeToString(digest[:]), BrowserTicket{
		UserID:          principal.UserID,
		SessionID:       principal.SessionID,
		Origin:          origin,
		TicketExpiresAt: expiresAt,
		AccessExpires:   principal.AccessExpires.UTC(),
	}, ttl); err != nil {
		return "", time.Time{}, fmt.Errorf("%w: %w", ErrBrowserTicketUnavailable, err)
	}
	return rawTicket, expiresAt, nil
}

func (s *BrowserTicketService) Redeem(ctx context.Context, rawTicket, origin string) (BrowserTicket, bool, error) {
	if s == nil || s.store == nil || ctx == nil || origin == "" || len(origin) > 512 || len(rawTicket) != 43 {
		return BrowserTicket{}, false, nil
	}
	secret, err := base64.RawURLEncoding.DecodeString(rawTicket)
	if err != nil || len(secret) != 32 || base64.RawURLEncoding.EncodeToString(secret) != rawTicket {
		return BrowserTicket{}, false, nil
	}
	digest := sha256.Sum256(secret)
	ticket, found, err := s.store.ConsumeBrowserTicket(ctx, hex.EncodeToString(digest[:]), origin)
	if err != nil {
		return BrowserTicket{}, false, fmt.Errorf("%w: %w", ErrBrowserTicketUnavailable, err)
	}
	now := s.now().UTC()
	if !found || ticket.UserID == uuid.Nil || ticket.SessionID == uuid.Nil || ticket.Origin != origin ||
		!ticket.TicketExpiresAt.After(now) || ticket.TicketExpiresAt.Sub(now) > BrowserTicketLifetime ||
		ticket.TicketExpiresAt.After(ticket.AccessExpires) || !ticket.AccessExpires.After(now) {
		return BrowserTicket{}, false, nil
	}
	ticket.TicketExpiresAt = ticket.TicketExpiresAt.UTC()
	ticket.AccessExpires = ticket.AccessExpires.UTC()
	return ticket, true, nil
}
