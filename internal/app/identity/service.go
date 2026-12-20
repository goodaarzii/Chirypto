package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	minimumPasswordLength          = 12
	maximumPasswordLength          = 1024
	maximumPasswordHashConcurrency = 2
)

type Service struct {
	repository    Repository
	hasher        PasswordHasher
	access        AccessTokens
	deriver       RefreshTokenDeriver
	now           func() time.Time
	dummyHash     string
	passwordSlots chan struct{}
}

func NewService(repository Repository, hasher PasswordHasher, access AccessTokens, deriver RefreshTokenDeriver, now func() time.Time) (*Service, error) {
	if repository == nil || hasher == nil || access == nil || deriver == nil || now == nil {
		return nil, errors.New("identity service dependencies are required")
	}
	dummyHash, err := hasher.Hash([]byte("chirypto-invalid-account-password"))
	if err != nil {
		return nil, fmt.Errorf("prepare credential verification: %w", err)
	}
	return &Service{
		repository:    repository,
		hasher:        hasher,
		access:        access,
		deriver:       deriver,
		now:           now,
		dummyHash:     dummyHash,
		passwordSlots: make(chan struct{}, maximumPasswordHashConcurrency),
	}, nil
}

func (s *Service) Register(ctx context.Context, email, password string) (TokenPair, error) {
	canonicalEmail, err := NormalizeEmail(email)
	if err != nil {
		return TokenPair{}, err
	}
	if err := validatePassword([]byte(password)); err != nil {
		return TokenPair{}, err
	}
	passwordHash, err := s.hashPassword(ctx, []byte(password))
	if err != nil {
		return TokenPair{}, fmt.Errorf("hash password: %w", err)
	}

	now := s.now().UTC()
	userID, err := uuid.NewRandom()
	if err != nil {
		return TokenPair{}, fmt.Errorf("generate user ID: %w", err)
	}
	user := NewUser{ID: userID, Email: canonicalEmail, PasswordHash: passwordHash, CreatedAt: now}
	pair, session, err := s.newSession(userID, canonicalEmail, now)
	if err != nil {
		return TokenPair{}, err
	}
	if err := s.repository.Register(ctx, user, session); err != nil {
		if errors.Is(err, ErrEmailTaken) {
			return TokenPair{}, ErrEmailTaken
		}
		return TokenPair{}, dependencyError("register identity", err)
	}
	return pair, nil
}

func (s *Service) Login(ctx context.Context, email, password string) (TokenPair, error) {
	canonicalEmail, err := NormalizeEmail(email)
	if err != nil {
		return TokenPair{}, err
	}
	if err := validatePassword([]byte(password)); err != nil {
		return TokenPair{}, s.recordLoginFailure(ctx)
	}

	user, err := s.repository.UserByEmail(ctx, canonicalEmail)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			if _, verifyErr := s.verifyPassword(ctx, []byte(password), s.dummyHash); verifyErr != nil {
				return TokenPair{}, verifyErr
			}
			return TokenPair{}, s.recordLoginFailure(ctx)
		}
		return TokenPair{}, dependencyError("load identity", err)
	}
	validPassword, err := s.verifyPassword(ctx, []byte(password), user.PasswordHash)
	if err != nil {
		return TokenPair{}, err
	}
	if !validPassword || user.Disabled {
		return TokenPair{}, s.recordLoginFailure(ctx)
	}

	now := s.now().UTC()
	pair, session, err := s.newSession(user.ID, user.Email, now)
	if err != nil {
		return TokenPair{}, err
	}
	if err := s.repository.CreateSession(ctx, session); err != nil {
		return TokenPair{}, dependencyError("create login session", err)
	}
	return pair, nil
}

func (s *Service) recordLoginFailure(ctx context.Context) error {
	if err := s.repository.RecordLoginFailure(ctx, s.now().UTC()); err != nil {
		return dependencyError("record login failure", err)
	}
	return ErrInvalidCredentials
}

func requireOwner(ownerID, targetID uuid.UUID) error {
	if ownerID == uuid.Nil || targetID == uuid.Nil || ownerID != targetID {
		return ErrNotFound
	}
	return nil
}

func (s *Service) GetProfile(ctx context.Context, ownerID, targetID uuid.UUID) (Profile, error) {
	if err := requireOwner(ownerID, targetID); err != nil {
		return Profile{}, err
	}
	profile, err := s.repository.UserProfile(ctx, ownerID, targetID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Profile{}, ErrNotFound
		}
		return Profile{}, dependencyError("load user profile", err)
	}
	return profile, nil
}

func (s *Service) GetPreferences(ctx context.Context, ownerID, targetID uuid.UUID) (Preferences, error) {
	if err := requireOwner(ownerID, targetID); err != nil {
		return Preferences{}, err
	}
	preferences, err := s.repository.UserPreferences(ctx, ownerID, targetID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Preferences{}, ErrNotFound
		}
		return Preferences{}, dependencyError("load user preferences", err)
	}
	return preferences, nil
}

func (s *Service) UpdatePreferences(ctx context.Context, ownerID, targetID uuid.UUID, defaultQuoteCurrency string) (Preferences, error) {
	if err := requireOwner(ownerID, targetID); err != nil {
		return Preferences{}, err
	}
	currency, err := normalizeQuoteCurrency(defaultQuoteCurrency)
	if err != nil {
		return Preferences{}, err
	}
	preferences, err := s.repository.UpdateUserPreferences(ctx, ownerID, targetID, currency, s.now().UTC())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Preferences{}, ErrNotFound
		}
		return Preferences{}, dependencyError("update user preferences", err)
	}
	return preferences, nil
}

func (s *Service) UpdatePreferenceSettings(ctx context.Context, ownerID uuid.UUID, settings PreferenceSettings) (Preferences, error) {
	if err := requireOwner(ownerID, ownerID); err != nil {
		return Preferences{}, err
	}
	currency, err := normalizeQuoteCurrency(settings.DefaultQuoteCurrency)
	if err != nil {
		return Preferences{}, err
	}
	if !validDisplayTheme(settings.Theme) || !validNotificationFrequency(settings.NotificationFrequency) {
		return Preferences{}, ErrInvalidInput
	}
	settings.DefaultQuoteCurrency = currency
	preferences, err := s.repository.UpdateUserPreferenceSettings(ctx, ownerID, ownerID, settings, s.now().UTC())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Preferences{}, ErrNotFound
		}
		return Preferences{}, dependencyError("update user preference settings", err)
	}
	return preferences, nil
}

func validDisplayTheme(theme DisplayTheme) bool {
	switch theme {
	case DisplayThemeSystem, DisplayThemeLight, DisplayThemeDark:
		return true
	default:
		return false
	}
}

func validNotificationFrequency(frequency NotificationFrequency) bool {
	switch frequency {
	case NotificationFrequencyImmediate, NotificationFrequencyDaily, NotificationFrequencyNever:
		return true
	default:
		return false
	}
}

func normalizeQuoteCurrency(value string) (string, error) {
	currency := strings.ToUpper(strings.TrimSpace(value))
	if len(currency) != 3 {
		return "", ErrInvalidInput
	}
	for i := 0; i < len(currency); i++ {
		if currency[i] < 'A' || currency[i] > 'Z' {
			return "", ErrInvalidInput
		}
	}
	return currency, nil
}

func (s *Service) ListSessions(ctx context.Context, ownerID, targetID uuid.UUID, limit, offset int) (SessionPage, error) {
	if err := requireOwner(ownerID, targetID); err != nil {
		return SessionPage{}, err
	}
	if limit < 1 || limit > MaximumSessionPageSize || offset < 0 || offset > MaximumSessionOffset {
		return SessionPage{}, ErrInvalidInput
	}
	sessions, err := s.repository.ListActiveSessions(ctx, ownerID, targetID, s.now().UTC(), int32(limit+1), int32(offset))
	if err != nil {
		return SessionPage{}, dependencyError("list active sessions", err)
	}
	hasMore := len(sessions) > limit
	if hasMore {
		sessions = sessions[:limit]
	}
	pageSessions := make([]Session, len(sessions))
	copy(pageSessions, sessions)
	return SessionPage{Sessions: pageSessions, Limit: limit, Offset: offset, HasMore: hasMore}, nil
}

func (s *Service) RevokeUserSession(ctx context.Context, ownerID, targetID, sessionID uuid.UUID) error {
	if sessionID == uuid.Nil {
		return ErrNotFound
	}
	if err := requireOwner(ownerID, targetID); err != nil {
		return err
	}
	if err := s.repository.RevokeSession(ctx, ownerID, sessionID, s.now().UTC()); err != nil {
		return dependencyError("revoke selected session", err)
	}
	return nil
}

func (s *Service) Refresh(ctx context.Context, rawToken string, idempotencyKey uuid.UUID) (TokenPair, error) {
	if _, err := parseRefreshToken(rawToken); err != nil || idempotencyKey.Version() != 4 || idempotencyKey.Variant() != uuid.RFC4122 {
		return TokenPair{}, ErrInvalidToken
	}
	oldHash := hashRefreshToken(rawToken)
	idempotencyHash := sha256.Sum256(idempotencyKey[:])
	state, err := s.repository.RefreshTokenByHash(ctx, oldHash[:])
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return TokenPair{}, ErrInvalidToken
		}
		return TokenPair{}, dependencyError("load refresh token", err)
	}
	now := s.now().UTC()
	if state.SessionRevoked || state.UserDisabled || !state.ExpiresAt.After(now) {
		return TokenPair{}, ErrInvalidToken
	}
	if state.Consumed {
		result, err := s.repository.RotateRefreshToken(ctx, oldHash[:], idempotencyHash[:], nil, now)
		if err != nil {
			return TokenPair{}, dependencyError("resolve idempotent refresh", err)
		}
		if result.Outcome != RotationDuplicate {
			return TokenPair{}, ErrInvalidToken
		}
		replacement, err := s.recoverSuccessor(rawToken, idempotencyKey, result.DerivationKeyID, result.SuccessorHash)
		if err != nil {
			return TokenPair{}, err
		}
		accessToken, accessExpiresAt, err := s.access.Issue(state.UserID, state.SessionID, now)
		if err != nil {
			return TokenPair{}, fmt.Errorf("issue access token: %w", err)
		}
		return TokenPair{
			UserID:       state.UserID,
			AccessToken:  accessToken,
			RefreshToken: replacement,
			ExpiresIn:    int64(accessExpiresAt.Sub(now).Seconds()),
		}, nil
	}

	derivationKeyID := s.deriver.ActiveKeyID()
	if derivationKeyID == "" {
		return TokenPair{}, dependencyError("derive refresh token", errors.New("no active derivation key"))
	}
	newRefreshToken, err := s.deriver.Derive(rawToken, idempotencyKey, derivationKeyID)
	if err != nil {
		return TokenPair{}, dependencyError("derive refresh token", err)
	}
	if _, err := parseRefreshToken(newRefreshToken); err != nil {
		return TokenPair{}, dependencyError("derive refresh token", err)
	}
	newTokenHash := hashRefreshToken(newRefreshToken)
	refreshTokenID, err := uuid.NewRandom()
	if err != nil {
		return TokenPair{}, fmt.Errorf("generate refresh-token ID: %w", err)
	}
	refreshRecord := RefreshTokenRecord{
		ID:                 refreshTokenID,
		SessionID:          state.SessionID,
		Hash:               newTokenHash[:],
		IdempotencyKeyHash: idempotencyHash[:],
		DerivationKeyID:    derivationKeyID,
		CreatedAt:          now,
	}
	accessToken, accessExpiresAt, err := s.access.Issue(state.UserID, state.SessionID, now)
	if err != nil {
		return TokenPair{}, fmt.Errorf("issue access token: %w", err)
	}
	result, err := s.repository.RotateRefreshToken(ctx, oldHash[:], idempotencyHash[:], &refreshRecord, now)
	if err != nil {
		return TokenPair{}, dependencyError("rotate refresh token", err)
	}
	switch result.Outcome {
	case RotationSucceeded:
	case RotationDuplicate:
		newRefreshToken, err = s.recoverSuccessor(rawToken, idempotencyKey, result.DerivationKeyID, result.SuccessorHash)
		if err != nil {
			return TokenPair{}, err
		}
	default:
		return TokenPair{}, ErrInvalidToken
	}
	return TokenPair{
		UserID:       state.UserID,
		AccessToken:  accessToken,
		RefreshToken: newRefreshToken,
		ExpiresIn:    int64(accessExpiresAt.Sub(now).Seconds()),
	}, nil
}

func (s *Service) recoverSuccessor(previousToken string, idempotencyKey uuid.UUID, keyID string, expectedHash []byte) (string, error) {
	if keyID == "" || len(expectedHash) != sha256.Size {
		return "", dependencyError("recover refresh token", errors.New("stored rotation metadata is invalid"))
	}
	token, err := s.deriver.Derive(previousToken, idempotencyKey, keyID)
	if err != nil {
		return "", dependencyError("recover refresh token", err)
	}
	if _, err := parseRefreshToken(token); err != nil {
		return "", dependencyError("recover refresh token", err)
	}
	actualHash := hashRefreshToken(token)
	if subtle.ConstantTimeCompare(actualHash[:], expectedHash) != 1 {
		return "", dependencyError("recover refresh token", errors.New("derived token does not match stored hash"))
	}
	return token, nil
}

func (s *Service) Logout(ctx context.Context, rawAccessToken string) error {
	claims, err := s.access.Verify(rawAccessToken, s.now().UTC())
	if err != nil {
		return ErrInvalidToken
	}
	if err := s.repository.RevokeSession(ctx, claims.UserID, claims.SessionID, s.now().UTC()); err != nil {
		return dependencyError("revoke session", err)
	}
	return nil
}

func (s *Service) ValidateAccess(ctx context.Context, rawAccessToken string) (AccessClaims, error) {
	claims, err := s.access.Verify(rawAccessToken, s.now().UTC())
	if err != nil {
		return AccessClaims{}, ErrInvalidToken
	}
	active, err := s.repository.SessionActive(ctx, claims.UserID, claims.SessionID, s.now().UTC())
	if err != nil {
		return AccessClaims{}, dependencyError("validate session", err)
	}
	if !active {
		return AccessClaims{}, ErrInvalidToken
	}
	return claims, nil
}

func dependencyError(operation string, err error) error {
	return fmt.Errorf("%w: %s: %w", ErrUnavailable, operation, err)
}

func (s *Service) hashPassword(ctx context.Context, password []byte) (string, error) {
	if err := s.acquirePasswordSlot(ctx); err != nil {
		return "", err
	}
	defer func() { <-s.passwordSlots }()
	return s.hasher.Hash(password)
}

func (s *Service) verifyPassword(ctx context.Context, password []byte, encoded string) (bool, error) {
	if err := s.acquirePasswordSlot(ctx); err != nil {
		return false, err
	}
	defer func() { <-s.passwordSlots }()
	return s.hasher.Verify(password, encoded), nil
}

func (s *Service) acquirePasswordSlot(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case s.passwordSlots <- struct{}{}:
		return nil
	default:
		return ErrUnavailable
	}
}

func (s *Service) newSession(userID uuid.UUID, email string, now time.Time) (TokenPair, SessionRecord, error) {
	sessionID, err := uuid.NewRandom()
	if err != nil {
		return TokenPair{}, SessionRecord{}, fmt.Errorf("generate session ID: %w", err)
	}
	refreshToken, refreshRecord, err := newRefreshToken(sessionID, now)
	if err != nil {
		return TokenPair{}, SessionRecord{}, err
	}
	accessToken, accessExpiresAt, err := s.access.Issue(userID, sessionID, now)
	if err != nil {
		return TokenPair{}, SessionRecord{}, fmt.Errorf("issue access token: %w", err)
	}
	return TokenPair{
			UserID:       userID,
			Email:        email,
			AccessToken:  accessToken,
			RefreshToken: refreshToken,
			ExpiresIn:    int64(accessExpiresAt.Sub(now).Seconds()),
		}, SessionRecord{
			ID:               sessionID,
			UserID:           userID,
			CreatedAt:        now,
			ExpiresAt:        now.Add(SessionLifetime),
			RefreshTokenID:   refreshRecord.ID,
			RefreshTokenHash: refreshRecord.Hash,
		}, nil
}

func newRefreshToken(sessionID uuid.UUID, now time.Time) (string, RefreshTokenRecord, error) {
	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		return "", RefreshTokenRecord{}, fmt.Errorf("generate refresh token: %w", err)
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes[:])
	hash := hashRefreshToken(token)
	id, err := uuid.NewRandom()
	if err != nil {
		return "", RefreshTokenRecord{}, fmt.Errorf("generate refresh-token ID: %w", err)
	}
	return token, RefreshTokenRecord{ID: id, SessionID: sessionID, Hash: hash[:], CreatedAt: now}, nil
}

func hashRefreshToken(raw string) [sha256.Size]byte {
	return sha256.Sum256([]byte(raw))
}

func parseRefreshToken(raw string) ([]byte, error) {
	if len(raw) != 43 {
		return nil, ErrInvalidToken
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || len(decoded) != 32 || base64.RawURLEncoding.EncodeToString(decoded) != raw {
		return nil, ErrInvalidToken
	}
	return decoded, nil
}

func NormalizeEmail(value string) (string, error) {
	email := strings.TrimSpace(value)
	if len(email) < 3 || len(email) > 254 {
		return "", ErrInvalidInput
	}
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email {
		return "", ErrInvalidInput
	}
	return email, nil
}

func validatePassword(password []byte) error {
	if len(password) < minimumPasswordLength || len(password) > maximumPasswordLength {
		return ErrInvalidInput
	}
	return nil
}
