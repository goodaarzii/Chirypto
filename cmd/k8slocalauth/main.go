package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
)

type localSecrets struct {
	JWTActiveKeyID               string `json:"CHIRYPTO_AUTH_JWT_ACTIVE_KEY_ID"`
	JWTSigningKey                string `json:"CHIRYPTO_AUTH_JWT_SIGNING_KEY"`
	JWTPublicKeys                string `json:"CHIRYPTO_AUTH_JWT_PUBLIC_KEYS"`
	RefreshDerivationActiveKeyID string `json:"CHIRYPTO_AUTH_REFRESH_DERIVATION_ACTIVE_KEY_ID"`
	RefreshDerivationKeys        string `json:"CHIRYPTO_AUTH_REFRESH_DERIVATION_KEYS"`
	KubernetesSmokePassword      string `json:"CHIRYPTO_K8S_SMOKE_PASSWORD"`
}

func main() {
	secrets, err := generateLocalSecrets()
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not generate local Kubernetes credentials")
		os.Exit(1)
	}
	if err := json.NewEncoder(os.Stdout).Encode(secrets); err != nil {
		fmt.Fprintln(os.Stderr, "could not encode local Kubernetes credentials")
		os.Exit(1)
	}
}

func generateLocalSecrets() (localSecrets, error) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return localSecrets{}, fmt.Errorf("generate JWT key pair: %w", err)
	}
	refreshKey := make([]byte, 32)
	if _, err := rand.Read(refreshKey); err != nil {
		return localSecrets{}, fmt.Errorf("generate refresh derivation key: %w", err)
	}
	smokePassword := make([]byte, 32)
	if _, err := rand.Read(smokePassword); err != nil {
		return localSecrets{}, fmt.Errorf("generate smoke password: %w", err)
	}

	const jwtKeyID = "kind-local"
	const refreshKeyID = "kind-local-refresh"
	publicKeys, err := json.Marshal(map[string]string{
		jwtKeyID: base64.StdEncoding.EncodeToString(publicKey),
	})
	if err != nil {
		return localSecrets{}, fmt.Errorf("encode JWT public key ring: %w", err)
	}
	refreshKeys, err := json.Marshal(map[string]string{
		refreshKeyID: base64.StdEncoding.EncodeToString(refreshKey),
	})
	if err != nil {
		return localSecrets{}, fmt.Errorf("encode refresh derivation key ring: %w", err)
	}

	return localSecrets{
		JWTActiveKeyID:               jwtKeyID,
		JWTSigningKey:                base64.StdEncoding.EncodeToString(privateKey),
		JWTPublicKeys:                string(publicKeys),
		RefreshDerivationActiveKeyID: refreshKeyID,
		RefreshDerivationKeys:        string(refreshKeys),
		KubernetesSmokePassword:      base64.RawURLEncoding.EncodeToString(smokePassword),
	}, nil
}
