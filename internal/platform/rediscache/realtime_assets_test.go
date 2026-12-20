package rediscache

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCanonicalAssetIDs(t *testing.T) {
	validID := uuid.NewString()
	if got, err := canonicalAssetIDs([]string{validID}); err != nil || len(got) != 1 || got[0] != validID {
		t.Fatalf("canonicalAssetIDs(valid) = %v, %v", got, err)
	}
	for _, assetIDs := range [][]string{{"not-a-uuid"}, {uuid.Nil.String()}, {validID, validID}} {
		if _, err := canonicalAssetIDs(assetIDs); err == nil {
			t.Errorf("canonicalAssetIDs(%v) succeeded, want validation error", assetIDs)
		}
	}
}

func TestRealtimeHandshakeRateLimitRequiresAuthenticatedUser(t *testing.T) {
	var client *Client
	if _, err := client.AllowRealtimeHandshake(context.Background(), uuid.Nil, 20, time.Minute); err == nil {
		t.Fatal("handshake rate limit accepted an uninitialized client and empty user ID")
	}
}

func TestRealtimeUserMessageRateLimitRequiresValidSettings(t *testing.T) {
	var client *Client
	if _, err := client.AllowRealtimeMessage(context.Background(), uuid.Nil, 10, 100); err == nil {
		t.Fatal("user message rate limit accepted an uninitialized client and empty user ID")
	}
	if _, err := client.AllowRealtimeMessage(context.Background(), uuid.New(), 0, 100); err == nil {
		t.Fatal("user message rate limit accepted a zero refill rate")
	}
}

func TestRealtimeUserMessageRateLimitIsSharedAcrossClients(t *testing.T) {
	redisURL := os.Getenv("CHIRYPTO_TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("set CHIRYPTO_TEST_REDIS_URL to run the live Redis user-message-rate integration test")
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

	userID := uuid.New()
	for attempt := 0; attempt < 3; attempt++ {
		allowed, err := client.AllowRealtimeMessage(ctx, userID, 3, 3)
		if err != nil || !allowed {
			t.Fatalf("user message %d within shared burst = %t, %v; want allowed", attempt+1, allowed, err)
		}
	}
	if allowed, err := replicaClient.AllowRealtimeMessage(ctx, userID, 3, 3); err != nil || allowed {
		t.Fatalf("message above shared user burst = %t, %v; want denied", allowed, err)
	}
	if allowed, err := replicaClient.AllowRealtimeMessage(ctx, uuid.New(), 3, 3); err != nil || !allowed {
		t.Fatalf("message for another user = %t, %v; want allowed", allowed, err)
	}
	time.Sleep(400 * time.Millisecond)
	if allowed, err := replicaClient.AllowRealtimeMessage(ctx, userID, 3, 3); err != nil || !allowed {
		t.Fatalf("message after shared refill = %t, %v; want allowed", allowed, err)
	}

	contendedUser := uuid.New()
	const burst = 7
	const attempts = 20
	type result struct {
		allowed bool
		err     error
	}
	start := make(chan struct{})
	results := make(chan result, attempts)
	for index := 0; index < attempts; index++ {
		messageClient := client
		if index%2 == 1 {
			messageClient = replicaClient
		}
		go func(messageClient *Client) {
			<-start
			allowed, err := messageClient.AllowRealtimeMessage(ctx, contendedUser, 1, burst)
			results <- result{allowed: allowed, err: err}
		}(messageClient)
	}
	close(start)
	allowedCount := 0
	for index := 0; index < attempts; index++ {
		result := <-results
		if result.err != nil {
			t.Fatalf("concurrent user message limit: %v", result.err)
		}
		if result.allowed {
			allowedCount++
		}
	}
	if allowedCount != burst {
		t.Fatalf("concurrent cross-client messages allowed = %d, want burst %d", allowedCount, burst)
	}
}

func TestRealtimeHandshakeRateLimitIsSharedAcrossClients(t *testing.T) {
	redisURL := os.Getenv("CHIRYPTO_TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("set CHIRYPTO_TEST_REDIS_URL to run the live Redis handshake-rate integration test")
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

	userID := uuid.New()
	for attempt := 0; attempt < 20; attempt++ {
		allowed, err := client.AllowRealtimeHandshake(ctx, userID, 20, time.Minute)
		if err != nil || !allowed {
			t.Fatalf("handshake attempt %d = %t, %v; want allowed", attempt+1, allowed, err)
		}
	}
	if allowed, err := replicaClient.AllowRealtimeHandshake(ctx, userID, 20, time.Minute); err != nil || allowed {
		t.Fatalf("handshake over shared user limit = %t, %v; want denied", allowed, err)
	}
	if allowed, err := replicaClient.AllowRealtimeHandshake(ctx, uuid.New(), 20, time.Minute); err != nil || !allowed {
		t.Fatalf("handshake for different user = %t, %v; want allowed", allowed, err)
	}
}

func TestRealtimeAssetReservationsUseSharedAtomicBudgetAndExpire(t *testing.T) {
	redisURL := os.Getenv("CHIRYPTO_TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("set CHIRYPTO_TEST_REDIS_URL to run the live Redis asset-reservation integration test")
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

	userID := uuid.New()
	firstConnection := uuid.New()
	secondConnection := uuid.New()
	firstAssets := makeAssetIDs(60)
	secondAssets := makeAssetIDs(41)
	leaseExpiry := time.Now().UTC().Add(10 * time.Minute)
	if allowed, err := client.Reserve(ctx, userID, firstConnection, firstAssets, maxRealtimeUserAssets, leaseExpiry); err != nil || !allowed {
		t.Fatalf("reserve first 60 assets = %t, %v; want allowed", allowed, err)
	}
	if allowed, err := replicaClient.Reserve(ctx, userID, secondConnection, secondAssets, maxRealtimeUserAssets, leaseExpiry); err != nil || allowed {
		t.Fatalf("reserve 41 assets over shared budget = %t, %v; want denied", allowed, err)
	}
	if err := client.Release(ctx, userID, firstConnection, firstAssets); err != nil {
		t.Fatalf("release first connection assets: %v", err)
	}
	if allowed, err := replicaClient.Reserve(ctx, userID, secondConnection, secondAssets, maxRealtimeUserAssets, leaseExpiry); err != nil || !allowed {
		t.Fatalf("reserve after release = %t, %v; want allowed", allowed, err)
	}
	if err := replicaClient.ReleaseConnection(ctx, userID, secondConnection); err != nil {
		t.Fatalf("release second connection: %v", err)
	}

	contentionUser := uuid.New()
	baseConnection := uuid.New()
	if allowed, err := client.Reserve(ctx, contentionUser, baseConnection, makeAssetIDs(50), maxRealtimeUserAssets, leaseExpiry); err != nil || !allowed {
		t.Fatalf("reserve contention baseline = %t, %v; want allowed", allowed, err)
	}
	var wait sync.WaitGroup
	results := make(chan bool, 2)
	contentionConnections := []uuid.UUID{uuid.New(), uuid.New()}
	for index := range contentionConnections {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			reservationClient := client
			if index == 1 {
				reservationClient = replicaClient
			}
			allowed, reserveErr := reservationClient.Reserve(ctx, contentionUser, contentionConnections[index], makeAssetIDs(30), maxRealtimeUserAssets, leaseExpiry)
			if reserveErr != nil {
				t.Errorf("concurrent asset reservation: %v", reserveErr)
				return
			}
			results <- allowed
		}(index)
	}
	wait.Wait()
	close(results)
	allowedCount := 0
	for allowed := range results {
		if allowed {
			allowedCount++
		}
	}
	if allowedCount != 1 {
		t.Fatalf("concurrent reservations allowed %d callers, want exactly 1", allowedCount)
	}
	if err := client.ReleaseConnection(ctx, contentionUser, baseConnection); err != nil {
		t.Fatalf("release contention baseline: %v", err)
	}
	for index, connectionID := range contentionConnections {
		reservationClient := client
		if index == 1 {
			reservationClient = replicaClient
		}
		if err := reservationClient.ReleaseConnection(ctx, contentionUser, connectionID); err != nil {
			t.Errorf("release contention connection %d: %v", index+1, err)
		}
	}

	expiringUser := uuid.New()
	expiringConnection := uuid.New()
	if allowed, err := client.Reserve(ctx, expiringUser, expiringConnection, makeAssetIDs(100), maxRealtimeUserAssets, time.Now().UTC().Add(300*time.Millisecond)); err != nil || !allowed {
		t.Fatalf("reserve short lease = %t, %v; want allowed", allowed, err)
	}
	time.Sleep(400 * time.Millisecond)
	finalConnection := uuid.New()
	if allowed, err := replicaClient.Reserve(ctx, expiringUser, finalConnection, makeAssetIDs(100), maxRealtimeUserAssets, time.Now().UTC().Add(10*time.Minute)); err != nil || !allowed {
		t.Fatalf("reserve after lease expiry = %t, %v; want allowed", allowed, err)
	}
	if err := replicaClient.ReleaseConnection(ctx, expiringUser, finalConnection); err != nil {
		t.Fatalf("release reservation after expiry check: %v", err)
	}
}

func makeAssetIDs(count int) []string {
	assetIDs := make([]string, count)
	for index := range assetIDs {
		assetIDs[index] = uuid.NewString()
	}
	return assetIDs
}
