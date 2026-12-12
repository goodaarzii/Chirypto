package refreshtoken

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const domain = "chirypto-refresh-successor-v1\x00"

type Deriver struct {
	activeKeyID string
	keys        map[string][]byte
}

func New(activeKeyID string, keys map[string][]byte) (*Deriver, error) {
	if !validKeyID(activeKeyID) || len(keys) == 0 || len(keys) > 16 {
		return nil, errors.New("invalid refresh-token derivation key configuration")
	}
	if _, ok := keys[activeKeyID]; !ok {
		return nil, errors.New("active refresh-token derivation key is not in the key ring")
	}
	keyRing := make(map[string][]byte, len(keys))
	for keyID, key := range keys {
		if !validKeyID(keyID) || len(key) != sha256.Size {
			return nil, errors.New("invalid refresh-token derivation key")
		}
		keyRing[keyID] = append([]byte(nil), key...)
	}
	return &Deriver{activeKeyID: activeKeyID, keys: keyRing}, nil
}

func NewEphemeral() (*Deriver, error) {
	key := make([]byte, sha256.Size)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate development refresh-token key: %w", err)
	}
	return New("dev-ephemeral", map[string][]byte{"dev-ephemeral": key})
}

func (d *Deriver) ActiveKeyID() string {
	return d.activeKeyID
}

func (d *Deriver) Derive(previousToken string, idempotencyKey uuid.UUID, keyID string) (string, error) {
	previousBytes, err := base64.RawURLEncoding.DecodeString(previousToken)
	if err != nil || len(previousBytes) != sha256.Size || base64.RawURLEncoding.EncodeToString(previousBytes) != previousToken {
		return "", errors.New("invalid previous refresh token")
	}
	if idempotencyKey.Version() != 4 || idempotencyKey.Variant() != uuid.RFC4122 {
		return "", errors.New("invalid idempotency key")
	}
	key, ok := d.keys[keyID]
	if !ok || !validKeyID(keyID) {
		return "", errors.New("refresh-token derivation key is unavailable")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(domain))
	mac.Write([]byte(keyID))
	mac.Write([]byte{0})
	mac.Write(previousBytes)
	mac.Write(idempotencyKey[:])
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func validKeyID(keyID string) bool {
	if len(keyID) == 0 || len(keyID) > 64 || strings.TrimSpace(keyID) != keyID {
		return false
	}
	for _, char := range keyID {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') && char != '-' && char != '_' && char != '.' {
			return false
		}
	}
	return true
}
