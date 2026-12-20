package authjwt

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/goodaarzii/Chirypto/internal/app/identity"
)

const (
	issuer   = "chirypto-api"
	audience = "chirypto-client"
	maxToken = 4096
)

type claims struct {
	SessionID string `json:"sid"`
	jwt.RegisteredClaims
}

type Manager struct {
	activeKeyID string
	signingKey  ed25519.PrivateKey
	publicKeys  map[string]ed25519.PublicKey
}

type Verifier struct {
	publicKeys map[string]ed25519.PublicKey
}

type VerifiedClaims struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
	ExpiresAt time.Time
}

func New(activeKeyID string, signingKey ed25519.PrivateKey, publicKeys map[string]ed25519.PublicKey) (*Manager, error) {
	if !validKeyID(activeKeyID) || len(signingKey) != ed25519.PrivateKeySize {
		return nil, errors.New("invalid JWT key configuration")
	}
	keys, err := copyVerificationKeys(publicKeys)
	if err != nil {
		return nil, err
	}
	verificationKey, ok := keys[activeKeyID]
	if !ok || len(verificationKey) != ed25519.PublicKeySize ||
		!ed25519.PublicKey(signingKey.Public().(ed25519.PublicKey)).Equal(verificationKey) {
		return nil, errors.New("active JWT signing key does not match verification key ring")
	}
	return &Manager{
		activeKeyID: activeKeyID,
		signingKey:  append(ed25519.PrivateKey(nil), signingKey...),
		publicKeys:  keys,
	}, nil
}

func NewVerifier(publicKeys map[string]ed25519.PublicKey) (*Verifier, error) {
	keys, err := copyVerificationKeys(publicKeys)
	if err != nil {
		return nil, err
	}
	return &Verifier{publicKeys: keys}, nil
}

func NewEphemeral() (*Manager, error) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate development JWT key: %w", err)
	}
	return New("dev-ephemeral", privateKey, map[string]ed25519.PublicKey{"dev-ephemeral": publicKey})
}

func (m *Manager) Issue(userID, sessionID uuid.UUID, issuedAt time.Time) (string, time.Time, error) {
	expiresAt := issuedAt.Add(identity.AccessTokenLifetime)
	identifier, err := uuid.NewRandom()
	if err != nil {
		return "", time.Time{}, fmt.Errorf("generate JWT ID: %w", err)
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims{
		SessionID: sessionID.String(),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   userID.String(),
			Audience:  jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(expiresAt),
			IssuedAt:  jwt.NewNumericDate(issuedAt),
			ID:        identifier.String(),
		},
	})
	token.Header["kid"] = m.activeKeyID
	signed, err := token.SignedString(m.signingKey)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign access token: %w", err)
	}
	return signed, expiresAt, nil
}

func (m *Manager) Verify(raw string, now time.Time) (identity.AccessClaims, error) {
	verified, err := verify(raw, m.publicKeys, now)
	if err != nil {
		return identity.AccessClaims{}, err
	}
	return identity.AccessClaims{UserID: verified.UserID, SessionID: verified.SessionID, ExpiresAt: verified.ExpiresAt}, nil
}

func (v *Verifier) Verify(raw string, now time.Time) (VerifiedClaims, error) {
	return verify(raw, v.publicKeys, now)
}

func verify(raw string, publicKeys map[string]ed25519.PublicKey, now time.Time) (VerifiedClaims, error) {
	if len(raw) == 0 || len(raw) > maxToken {
		return VerifiedClaims{}, errors.New("invalid access token")
	}
	parsedClaims := &claims{}
	token, err := jwt.ParseWithClaims(raw, parsedClaims, func(token *jwt.Token) (any, error) {
		if token.Method != jwt.SigningMethodEdDSA {
			return nil, errors.New("unexpected JWT signing method")
		}
		keyID, ok := token.Header["kid"].(string)
		if !ok || !validKeyID(keyID) {
			return nil, errors.New("invalid JWT key ID")
		}
		key, ok := publicKeys[keyID]
		if !ok {
			return nil, errors.New("unknown JWT key ID")
		}
		return key, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(func() time.Time { return now }),
	)
	if err != nil || token == nil || !token.Valid || parsedClaims.Subject == "" || parsedClaims.SessionID == "" ||
		parsedClaims.ID == "" || parsedClaims.IssuedAt == nil || parsedClaims.ExpiresAt == nil {
		return VerifiedClaims{}, errors.New("invalid access token")
	}
	if !parsedClaims.ExpiresAt.Time.After(parsedClaims.IssuedAt.Time) ||
		parsedClaims.ExpiresAt.Time.Sub(parsedClaims.IssuedAt.Time) > identity.AccessTokenLifetime {
		return VerifiedClaims{}, errors.New("invalid access token lifetime")
	}
	userID, err := uuid.Parse(parsedClaims.Subject)
	if err != nil {
		return VerifiedClaims{}, errors.New("invalid access token")
	}
	sessionID, err := uuid.Parse(parsedClaims.SessionID)
	if err != nil {
		return VerifiedClaims{}, errors.New("invalid access token")
	}
	return VerifiedClaims{UserID: userID, SessionID: sessionID, ExpiresAt: parsedClaims.ExpiresAt.Time.UTC()}, nil
}

func copyVerificationKeys(publicKeys map[string]ed25519.PublicKey) (map[string]ed25519.PublicKey, error) {
	if len(publicKeys) == 0 || len(publicKeys) > 16 {
		return nil, errors.New("invalid JWT key configuration")
	}
	keys := make(map[string]ed25519.PublicKey, len(publicKeys))
	for keyID, key := range publicKeys {
		if !validKeyID(keyID) || len(key) != ed25519.PublicKeySize {
			return nil, errors.New("invalid JWT verification key")
		}
		keys[keyID] = append(ed25519.PublicKey(nil), key...)
	}
	return keys, nil
}

func validKeyID(keyID string) bool {
	if len(keyID) == 0 || len(keyID) > 64 {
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
