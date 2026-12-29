package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestGenerateLocalSecrets(t *testing.T) {
	secrets, err := generateLocalSecrets()
	if err != nil {
		t.Fatalf("generate local secrets: %v", err)
	}
	privateKey, err := base64.StdEncoding.Strict().DecodeString(secrets.JWTSigningKey)
	if err != nil || len(privateKey) != ed25519.PrivateKeySize {
		t.Fatalf("JWT signing key is not a base64-encoded Ed25519 private key: %v", err)
	}
	var publicKeyRing map[string]string
	if err := json.Unmarshal([]byte(secrets.JWTPublicKeys), &publicKeyRing); err != nil {
		t.Fatalf("decode JWT public key ring: %v", err)
	}
	publicKeyBytes, err := base64.StdEncoding.Strict().DecodeString(publicKeyRing[secrets.JWTActiveKeyID])
	if err != nil || len(publicKeyBytes) != ed25519.PublicKeySize {
		t.Fatalf("JWT public key is invalid: %v", err)
	}
	message := []byte("phase17 local key check")
	signature := ed25519.Sign(ed25519.PrivateKey(privateKey), message)
	if !ed25519.Verify(ed25519.PublicKey(publicKeyBytes), message, signature) {
		t.Fatal("generated JWT public key does not match the signing key")
	}
	var refreshKeyRing map[string]string
	if err := json.Unmarshal([]byte(secrets.RefreshDerivationKeys), &refreshKeyRing); err != nil {
		t.Fatalf("decode refresh derivation key ring: %v", err)
	}
	refreshKey, err := base64.StdEncoding.Strict().DecodeString(refreshKeyRing[secrets.RefreshDerivationActiveKeyID])
	if err != nil || len(refreshKey) != 32 {
		t.Fatalf("refresh derivation key is invalid: %v", err)
	}
	smokePassword, err := base64.RawURLEncoding.DecodeString(secrets.KubernetesSmokePassword)
	if err != nil || len(smokePassword) != 32 {
		t.Fatalf("smoke password is invalid: %v", err)
	}
	other, err := generateLocalSecrets()
	if err != nil {
		t.Fatalf("generate second local secrets: %v", err)
	}
	if secrets.JWTSigningKey == other.JWTSigningKey || secrets.RefreshDerivationKeys == other.RefreshDerivationKeys ||
		secrets.KubernetesSmokePassword == other.KubernetesSmokePassword {
		t.Fatal("separate generations reused local secret material")
	}
}
