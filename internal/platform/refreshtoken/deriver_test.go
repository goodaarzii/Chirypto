package refreshtoken

import (
	"encoding/base64"
	"testing"

	"github.com/google/uuid"
)

func TestDeriveIsStableAndScopedToInputs(t *testing.T) {
	deriver, err := New("active", map[string][]byte{"active": make([]byte, 32)})
	if err != nil {
		t.Fatalf("create deriver: %v", err)
	}
	previous := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	key, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("create idempotency key: %v", err)
	}
	first, err := deriver.Derive(previous, key, "active")
	if err != nil {
		t.Fatalf("derive refresh token: %v", err)
	}
	retry, err := deriver.Derive(previous, key, "active")
	if err != nil {
		t.Fatalf("derive retry refresh token: %v", err)
	}
	if first != retry || len(first) != 43 {
		t.Fatalf("derivation was not deterministic canonical base64url: %q, %q", first, retry)
	}
	otherKey, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("create second idempotency key: %v", err)
	}
	other, err := deriver.Derive(previous, otherKey, "active")
	if err != nil {
		t.Fatalf("derive with a different idempotency key: %v", err)
	}
	if first == other {
		t.Fatal("different idempotency keys produced the same successor")
	}
}

func TestDeriverRetainsOldKeyAndRejectsInvalidInputs(t *testing.T) {
	deriver, err := New("current", map[string][]byte{
		"current": make([]byte, 32),
		"old":     bytesOf(1, 32),
	})
	if err != nil {
		t.Fatalf("create rotated deriver: %v", err)
	}
	key, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("create idempotency key: %v", err)
	}
	previous := base64.RawURLEncoding.EncodeToString(bytesOf(2, 32))
	if _, err := deriver.Derive(previous, key, "old"); err != nil {
		t.Fatalf("derive with retained old key: %v", err)
	}
	if _, err := deriver.Derive(previous, key, "missing"); err == nil {
		t.Fatal("Derive accepted a missing key ID")
	}
	if _, err := deriver.Derive("not-a-token", key, "current"); err == nil {
		t.Fatal("Derive accepted an invalid previous token")
	}
	if _, err := deriver.Derive(previous, uuid.Nil, "current"); err == nil {
		t.Fatal("Derive accepted a non-v4 idempotency key")
	}
}

func TestNewRejectsInvalidKeyConfiguration(t *testing.T) {
	if _, err := New("missing", map[string][]byte{"current": make([]byte, 32)}); err == nil {
		t.Fatal("New accepted a missing active key")
	}
	if _, err := New("current", map[string][]byte{"current": make([]byte, 16)}); err == nil {
		t.Fatal("New accepted a short derivation key")
	}
}

func bytesOf(value byte, length int) []byte {
	result := make([]byte, length)
	for index := range result {
		result[index] = value
	}
	return result
}
