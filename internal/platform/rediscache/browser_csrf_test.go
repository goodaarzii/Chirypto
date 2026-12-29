package rediscache

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"
)

func TestBrowserCSRFStoreRequiresInitializedClient(t *testing.T) {
	var client *Client
	if err := client.StoreBrowserCSRFToken(context.Background(), strings.Repeat("a", 64), strings.Repeat("A", 43), time.Minute); err == nil {
		t.Fatal("StoreBrowserCSRFToken accepted an uninitialized client")
	}
	if _, err := client.ValidateBrowserCSRFToken(context.Background(), strings.Repeat("a", 64), strings.Repeat("A", 43)); err == nil {
		t.Fatal("ValidateBrowserCSRFToken accepted an uninitialized client")
	}
	if err := client.DeleteBrowserCSRFToken(context.Background(), strings.Repeat("a", 64)); err == nil {
		t.Fatal("DeleteBrowserCSRFToken accepted an uninitialized client")
	}
}

func TestBrowserCSRFTokenIsHashedAndSharedAcrossClients(t *testing.T) {
	redisURL := os.Getenv("CHIRYPTO_TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("set CHIRYPTO_TEST_REDIS_URL to run the live Redis browser-CSRF integration test")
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

	refreshToken := strings.Repeat("r", 43)
	refreshHash := sha256.Sum256([]byte(refreshToken))
	refreshDigest := hex.EncodeToString(refreshHash[:])
	rawCSRF := make([]byte, 32)
	if _, err := rand.Read(rawCSRF); err != nil {
		t.Fatal(err)
	}
	csrfToken := base64.RawURLEncoding.EncodeToString(rawCSRF)
	if err := client.StoreBrowserCSRFToken(ctx, refreshDigest, csrfToken, time.Minute); err != nil {
		t.Fatalf("store browser CSRF token: %v", err)
	}
	stored, err := client.client.LRange(ctx, browserCSRFKey(refreshDigest), 0, maxBrowserCSRFTokenHashes-1).Result()
	if err != nil {
		t.Fatalf("read stored CSRF digest: %v", err)
	}
	if len(stored) != 1 || strings.Contains(strings.Join(stored, ","), csrfToken) || strings.Contains(browserCSRFKey(refreshDigest), refreshToken) {
		t.Fatal("Redis stored a raw refresh or CSRF token")
	}
	secondRawCSRF := make([]byte, 32)
	if _, err := rand.Read(secondRawCSRF); err != nil {
		t.Fatal(err)
	}
	secondCSRFToken := base64.RawURLEncoding.EncodeToString(secondRawCSRF)
	if err := replicaClient.StoreBrowserCSRFToken(ctx, refreshDigest, secondCSRFToken, time.Minute); err != nil {
		t.Fatalf("store replacement browser CSRF token: %v", err)
	}
	if valid, err := replicaClient.ValidateBrowserCSRFToken(ctx, refreshDigest, strings.Repeat("A", 43)); err != nil || valid {
		t.Fatalf("validate mismatched CSRF token = %t, %v; want false", valid, err)
	}
	if valid, err := replicaClient.ValidateBrowserCSRFToken(ctx, refreshDigest, csrfToken); err != nil || !valid {
		t.Fatalf("validate retained CSRF token = %t, %v; want true", valid, err)
	}
	if valid, err := client.ValidateBrowserCSRFToken(ctx, refreshDigest, secondCSRFToken); err != nil || !valid {
		t.Fatalf("validate replacement CSRF token = %t, %v; want true", valid, err)
	}
	if err := replicaClient.DeleteBrowserCSRFToken(ctx, refreshDigest); err != nil {
		t.Fatalf("delete browser CSRF token: %v", err)
	}
	if valid, err := client.ValidateBrowserCSRFToken(ctx, refreshDigest, csrfToken); err != nil || valid {
		t.Fatalf("validate deleted CSRF token = %t, %v; want false", valid, err)
	}
}
