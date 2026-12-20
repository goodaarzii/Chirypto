package realtime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestBrowserTicketIsHashedBoundAndSingleUse(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := &memoryBrowserTicketStore{tickets: make(map[string]BrowserTicket)}
	service, err := NewBrowserTicketService(store, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create ticket service: %v", err)
	}
	claims := BrowserTicketPrincipal{UserID: uuid.New(), SessionID: uuid.New(), AccessExpires: now.Add(10 * time.Minute)}
	origin := "https://app.example.test"
	rawTicket, expiresAt, err := service.Issue(context.Background(), claims, origin)
	if err != nil {
		t.Fatalf("issue browser ticket: %v", err)
	}
	if len(rawTicket) != 43 || strings.Contains(rawTicket, "=") || !expiresAt.Equal(now.Add(BrowserTicketLifetime)) {
		t.Fatalf("ticket = %q, expires at %s; want 32-byte URL-safe ticket expiring in %s", rawTicket, expiresAt, BrowserTicketLifetime)
	}
	if len(store.tickets) != 1 {
		t.Fatalf("stored ticket count = %d, want 1", len(store.tickets))
	}
	for digest, stored := range store.tickets {
		if strings.Contains(digest, rawTicket) || digest == rawTicket {
			t.Fatal("Redis key contains the raw ticket")
		}
		if !stored.TicketExpiresAt.Equal(expiresAt) {
			t.Fatalf("stored ticket deadline = %s, want %s", stored.TicketExpiresAt, expiresAt)
		}
	}
	if _, found, err := service.Redeem(context.Background(), rawTicket, "https://evil.example.test"); err != nil || found {
		t.Fatalf("redeem with wrong Origin = %t, %v; want no match", found, err)
	}
	got, found, err := service.Redeem(context.Background(), rawTicket, origin)
	if err != nil || !found || got.UserID != claims.UserID || got.SessionID != claims.SessionID || !got.AccessExpires.Equal(claims.AccessExpires) {
		t.Fatalf("redeem valid ticket = %+v, %t, %v", got, found, err)
	}
	if _, found, err := service.Redeem(context.Background(), rawTicket, origin); err != nil || found {
		t.Fatalf("redeem ticket twice = %t, %v; want replay rejected", found, err)
	}
}

func TestBrowserTicketLifetimeIsBoundedByAccessToken(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := &memoryBrowserTicketStore{tickets: make(map[string]BrowserTicket)}
	service, err := NewBrowserTicketService(store, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create ticket service: %v", err)
	}
	claims := BrowserTicketPrincipal{UserID: uuid.New(), SessionID: uuid.New(), AccessExpires: now.Add(5 * time.Second)}
	origin := "https://app.example.test"
	rawTicket, expiresAt, err := service.Issue(context.Background(), claims, origin)
	if err != nil {
		t.Fatalf("issue browser ticket: %v", err)
	}
	if !expiresAt.Equal(claims.AccessExpires) {
		t.Fatalf("ticket expiry = %s, want access-token expiry %s", expiresAt, claims.AccessExpires)
	}
	now = claims.AccessExpires
	if _, found, err := service.Redeem(context.Background(), rawTicket, origin); err != nil || found {
		t.Fatalf("redeem expired ticket = %t, %v; want rejection", found, err)
	}
}

func TestBrowserTicketRejectsExtendedStoredDeadline(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	store := &memoryBrowserTicketStore{tickets: make(map[string]BrowserTicket)}
	service, err := NewBrowserTicketService(store, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create ticket service: %v", err)
	}
	claims := BrowserTicketPrincipal{UserID: uuid.New(), SessionID: uuid.New(), AccessExpires: now.Add(10 * time.Minute)}
	origin := "https://app.example.test"
	rawTicket, _, err := service.Issue(context.Background(), claims, origin)
	if err != nil {
		t.Fatalf("issue browser ticket: %v", err)
	}
	for digest, ticket := range store.tickets {
		ticket.TicketExpiresAt = now.Add(31 * time.Second)
		store.tickets[digest] = ticket
	}
	if _, found, err := service.Redeem(context.Background(), rawTicket, origin); err != nil || found {
		t.Fatalf("redeem ticket with extended deadline = %t, %v; want rejection", found, err)
	}
}

func TestBrowserTicketStoreFailureIsUnavailable(t *testing.T) {
	store := &memoryBrowserTicketStore{tickets: make(map[string]BrowserTicket), storeErr: errors.New("private Redis error")}
	service, err := NewBrowserTicketService(store, time.Now)
	if err != nil {
		t.Fatalf("create ticket service: %v", err)
	}
	_, _, err = service.Issue(context.Background(), BrowserTicketPrincipal{
		UserID: uuid.New(), SessionID: uuid.New(), AccessExpires: time.Now().Add(time.Minute),
	}, "https://app.example.test")
	if !errors.Is(err, ErrBrowserTicketUnavailable) {
		t.Fatalf("issue error = %v; want browser-ticket unavailable", err)
	}
}

type memoryBrowserTicketStore struct {
	tickets  map[string]BrowserTicket
	storeErr error
}

func (s *memoryBrowserTicketStore) StoreBrowserTicket(_ context.Context, digest string, ticket BrowserTicket, _ time.Duration) error {
	if s.storeErr != nil {
		return s.storeErr
	}
	s.tickets[digest] = ticket
	return nil
}

func (s *memoryBrowserTicketStore) ConsumeBrowserTicket(_ context.Context, digest, origin string) (BrowserTicket, bool, error) {
	ticket, found := s.tickets[digest]
	if !found || ticket.Origin != origin {
		return BrowserTicket{}, false, nil
	}
	delete(s.tickets, digest)
	return ticket, true, nil
}
