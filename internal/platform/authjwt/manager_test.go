package authjwt

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

func TestIssueAndVerifyAccessToken(t *testing.T) {
	manager, _, _ := testManager(t, "current")
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	userID, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate user ID: %v", err)
	}
	sessionID, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate session ID: %v", err)
	}
	token, expiresAt, err := manager.Issue(userID, sessionID, now)
	if err != nil {
		t.Fatalf("issue access token: %v", err)
	}
	if !expiresAt.Equal(now.Add(15 * time.Minute)) {
		t.Fatalf("expiry = %s, want 15 minutes after issue", expiresAt)
	}
	claims, err := manager.Verify(token, now.Add(time.Second))
	if err != nil {
		t.Fatalf("verify access token: %v", err)
	}
	if claims.UserID != userID || claims.SessionID != sessionID || !claims.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("claims = %+v, want user %s, session %s, expiry %s", claims, userID, sessionID, expiresAt)
	}
	if _, err := manager.Verify(token, expiresAt.Add(time.Second)); err == nil {
		t.Fatal("Verify accepted an expired token")
	}
}

func TestVerifierValidatesTokenWithPublicKeysOnly(t *testing.T) {
	manager, publicKey, _ := testManager(t, "current")
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	userID, sessionID := uuid.New(), uuid.New()
	token, expiresAt, err := manager.Issue(userID, sessionID, now)
	if err != nil {
		t.Fatalf("issue access token: %v", err)
	}
	verifier, err := NewVerifier(map[string]ed25519.PublicKey{"current": publicKey})
	if err != nil {
		t.Fatalf("create public-key verifier: %v", err)
	}
	verified, err := verifier.Verify(token, now.Add(time.Second))
	if err != nil {
		t.Fatalf("verify access token: %v", err)
	}
	if verified.UserID != userID || verified.SessionID != sessionID || !verified.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("verified claims = %+v, want user %s, session %s, expiry %s", verified, userID, sessionID, expiresAt)
	}
}

func TestNewVerifierRejectsInvalidKeyRings(t *testing.T) {
	_, publicKey, _ := testManager(t, "current")
	tests := []struct {
		name string
		keys map[string]ed25519.PublicKey
	}{
		{name: "empty", keys: map[string]ed25519.PublicKey{}},
		{name: "invalid key ID", keys: map[string]ed25519.PublicKey{"bad/key": publicKey}},
		{name: "invalid key size", keys: map[string]ed25519.PublicKey{"current": publicKey[:len(publicKey)-1]}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewVerifier(tt.keys); err == nil {
				t.Fatal("NewVerifier accepted an invalid verification key ring")
			}
		})
	}
}

func TestVerifyRejectsAccessTokenWithOverlongLifetime(t *testing.T) {
	manager, _, _ := testManager(t, "current")
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	claims := claims{
		SessionID: uuid.NewString(),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   uuid.NewString(),
			Audience:  jwt.ClaimStrings{audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(16 * time.Minute)),
			ID:        uuid.NewString(),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	token.Header["kid"] = "current"
	signed, err := token.SignedString(manager.signingKey)
	if err != nil {
		t.Fatalf("sign overlong token: %v", err)
	}
	if _, err := manager.Verify(signed, now); err == nil {
		t.Fatal("Verify accepted a token with a lifetime longer than 15 minutes")
	}
}

func TestVerificationKeyRingSupportsStagedRotation(t *testing.T) {
	oldManager, oldPublic, _ := testManager(t, "old-key")
	oldToken, _, err := oldManager.Issue(uuid.New(), uuid.New(), time.Now().UTC())
	if err != nil {
		t.Fatalf("issue token with old key: %v", err)
	}
	currentPublic, currentPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate current key: %v", err)
	}
	rotated, err := New("current-key", currentPrivate, map[string]ed25519.PublicKey{
		"current-key": currentPublic,
		"old-key":     oldPublic,
	})
	if err != nil {
		t.Fatalf("create rotated manager: %v", err)
	}
	if _, err := rotated.Verify(oldToken, time.Now().UTC()); err != nil {
		t.Fatalf("verify old token during overlap: %v", err)
	}
}

func TestVerifyRejectsUnknownKeyAndAlgorithm(t *testing.T) {
	manager, _, _ := testManager(t, "current")
	token, _, err := manager.Issue(uuid.New(), uuid.New(), time.Now().UTC())
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	segments := strings.Split(token, ".")
	headerBytes, err := base64.RawURLEncoding.DecodeString(segments[0])
	if err != nil {
		t.Fatalf("decode token header: %v", err)
	}
	var header map[string]any
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		t.Fatalf("decode token header JSON: %v", err)
	}
	header["kid"] = "unknown"
	unknownHeader, err := json.Marshal(header)
	if err != nil {
		t.Fatalf("encode token header: %v", err)
	}
	segments[0] = base64.RawURLEncoding.EncodeToString(unknownHeader)
	if _, err := manager.Verify(strings.Join(segments, "."), time.Now().UTC()); err == nil {
		t.Fatal("Verify accepted an unknown key ID")
	}
	wrongAlgorithm := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": issuer,
		"aud": audience,
		"sub": uuid.NewString(),
		"sid": uuid.NewString(),
		"jti": uuid.NewString(),
		"iat": time.Now().Unix(),
		"exp": time.Now().Add(time.Minute).Unix(),
	})
	wrongAlgorithm.Header["kid"] = "current"
	signed, err := wrongAlgorithm.SignedString([]byte("not-an-ed25519-key"))
	if err != nil {
		t.Fatalf("sign wrong-algorithm token: %v", err)
	}
	if _, err := manager.Verify(signed, time.Now().UTC()); err == nil {
		t.Fatal("Verify accepted a token signed with HS256")
	}
}

func TestNewRejectsMismatchedActiveKey(t *testing.T) {
	_, _, firstPrivate := testManager(t, "first")
	secondPublic, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate second key: %v", err)
	}
	if _, err := New("first", firstPrivate, map[string]ed25519.PublicKey{"first": secondPublic}); err == nil {
		t.Fatal("New accepted a private key that does not match the active public key")
	}
}

func testManager(t *testing.T, keyID string) (*Manager, ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate Ed25519 key: %v", err)
	}
	manager, err := New(keyID, privateKey, map[string]ed25519.PublicKey{keyID: publicKey})
	if err != nil {
		t.Fatalf("create JWT manager: %v", err)
	}
	return manager, publicKey, privateKey
}
