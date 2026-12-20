package rediscache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apprealtime "github.com/goodaarzii/Chirypto/internal/app/realtime"
)

func TestBrowserTicketStoreRequiresInitializedClient(t *testing.T) {
	var client *Client
	ticket := apprealtime.BrowserTicket{UserID: uuid.New(), SessionID: uuid.New(), Origin: "https://app.example.test", TicketExpiresAt: time.Now().Add(time.Second), AccessExpires: time.Now().Add(time.Minute)}
	if err := client.StoreBrowserTicket(context.Background(), strings.Repeat("a", 64), ticket, time.Second); err == nil {
		t.Fatal("StoreBrowserTicket accepted an uninitialized client")
	}
	if _, _, err := client.ConsumeBrowserTicket(context.Background(), strings.Repeat("a", 64), ticket.Origin); err == nil {
		t.Fatal("ConsumeBrowserTicket accepted an uninitialized client")
	}
}

func TestBrowserTicketStoreIsOriginBoundAndSingleUseAcrossClients(t *testing.T) {
	redisURL := os.Getenv("CHIRYPTO_TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("set CHIRYPTO_TEST_REDIS_URL to run the live Redis browser-ticket integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := NewClient(ctx, redisURL, DefaultSettings())
	if err != nil {
		t.Fatalf("connect Redis integration client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	replicaClient, err := NewClient(ctx, redisURL, DefaultSettings())
	if err != nil {
		t.Fatalf("connect second Redis integration client: %v", err)
	}
	t.Cleanup(func() { _ = replicaClient.Close() })

	secret := strings.Repeat("x", 43)
	digestBytes := sha256.Sum256([]byte(secret))
	digest := hex.EncodeToString(digestBytes[:])
	ticket := apprealtime.BrowserTicket{
		UserID: uuid.New(), SessionID: uuid.New(), Origin: "https://app.example.test",
		TicketExpiresAt: time.Now().UTC().Add(10 * time.Second), AccessExpires: time.Now().UTC().Add(10 * time.Minute),
	}
	if err := client.StoreBrowserTicket(ctx, digest, ticket, 10*time.Second); err != nil {
		t.Fatalf("store browser ticket: %v", err)
	}
	stored, err := client.client.Get(ctx, browserTicketKey(digest)).Result()
	if err != nil {
		t.Fatalf("read stored ticket record for storage assertion: %v", err)
	}
	if strings.Contains(stored, secret) || strings.Contains(browserTicketKey(digest), secret) {
		t.Fatal("Redis stored the raw ticket")
	}
	if _, found, err := replicaClient.ConsumeBrowserTicket(ctx, digest, "https://attacker.example.test"); err != nil || found {
		t.Fatalf("consume with mismatched Origin = %t, %v; want no match", found, err)
	}
	got, found, err := replicaClient.ConsumeBrowserTicket(ctx, digest, ticket.Origin)
	if err != nil || !found || got.UserID != ticket.UserID || got.SessionID != ticket.SessionID {
		t.Fatalf("consume valid ticket = %+v, %t, %v", got, found, err)
	}
	if _, found, err := client.ConsumeBrowserTicket(ctx, digest, ticket.Origin); err != nil || found {
		t.Fatalf("replay ticket = %t, %v; want no match", found, err)
	}

	concurrentSecret := strings.Repeat("y", 43)
	concurrentDigestBytes := sha256.Sum256([]byte(concurrentSecret))
	concurrentDigest := hex.EncodeToString(concurrentDigestBytes[:])
	concurrentTicket := ticket
	concurrentTicket.TicketExpiresAt = time.Now().UTC().Add(10 * time.Second)
	if err := client.StoreBrowserTicket(ctx, concurrentDigest, concurrentTicket, 10*time.Second); err != nil {
		t.Fatalf("store ticket for concurrent redemption: %v", err)
	}

	const attempts = 16
	type redemptionResult struct {
		found bool
		err   error
	}
	start := make(chan struct{})
	results := make(chan redemptionResult, attempts)
	clients := []*Client{client, replicaClient}
	for i := 0; i < attempts; i++ {
		go func(redemptionClient *Client) {
			<-start
			_, found, err := redemptionClient.ConsumeBrowserTicket(ctx, concurrentDigest, concurrentTicket.Origin)
			results <- redemptionResult{found: found, err: err}
		}(clients[i%len(clients)])
	}
	close(start)
	winners := 0
	for i := 0; i < attempts; i++ {
		result := <-results
		if result.err != nil {
			t.Fatalf("concurrent ticket redemption failed: %v", result.err)
		}
		if result.found {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("concurrent redemption winners = %d, want exactly one", winners)
	}
}
