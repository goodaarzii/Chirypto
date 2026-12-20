package identity

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNotFound           = errors.New("identity record not found")
	ErrEmailTaken         = errors.New("email is already registered")
	ErrInvalidInput       = errors.New("invalid identity input")
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrInvalidToken       = errors.New("invalid or expired credential")
	ErrUnavailable        = errors.New("identity dependency is unavailable")
)

const (
	AccessTokenLifetime  = 15 * time.Minute
	SessionLifetime      = 30 * 24 * time.Hour
	DefaultQuoteCurrency = "USD"

	DefaultSessionPageSize = 50
	MaximumSessionPageSize = 100
	MaximumSessionOffset   = 10000
)

type AuditEventType string

const (
	AuditRegistrationSucceeded AuditEventType = "registration_succeeded"
	AuditLoginSucceeded        AuditEventType = "login_succeeded"
	AuditLoginFailed           AuditEventType = "login_failed"
	AuditRefreshRotated        AuditEventType = "refresh_rotated"
	AuditRefreshReuseDetected  AuditEventType = "refresh_reuse_detected"
	AuditSessionRevoked        AuditEventType = "session_revoked"
	AuditPreferencesUpdated    AuditEventType = "preferences_updated"
)

type User struct {
	ID           uuid.UUID
	Email        string
	PasswordHash string
	Disabled     bool
}

type Profile struct {
	ID        uuid.UUID
	Email     string
	CreatedAt time.Time
}

type DisplayTheme string

const (
	DisplayThemeSystem DisplayTheme = "system"
	DisplayThemeLight  DisplayTheme = "light"
	DisplayThemeDark   DisplayTheme = "dark"
)

type NotificationFrequency string

const (
	NotificationFrequencyImmediate NotificationFrequency = "immediate"
	NotificationFrequencyDaily     NotificationFrequency = "daily"
	NotificationFrequencyNever     NotificationFrequency = "never"
)

const (
	DefaultDisplayTheme          = DisplayThemeSystem
	DefaultCompactMode           = false
	DefaultNotificationsEnabled  = false
	DefaultNotificationFrequency = NotificationFrequencyImmediate
)

type Preferences struct {
	UserID                uuid.UUID
	DefaultQuoteCurrency  string
	Theme                 DisplayTheme
	CompactMode           bool
	NotificationsEnabled  bool
	NotificationFrequency NotificationFrequency
	UpdatedAt             time.Time
}

type PreferenceSettings struct {
	DefaultQuoteCurrency  string
	Theme                 DisplayTheme
	CompactMode           bool
	NotificationsEnabled  bool
	NotificationFrequency NotificationFrequency
}

type Session struct {
	ID         uuid.UUID
	CreatedAt  time.Time
	LastUsedAt time.Time
	ExpiresAt  time.Time
}

type SessionPage struct {
	Sessions []Session
	Limit    int
	Offset   int
	HasMore  bool
}

type NewUser struct {
	ID           uuid.UUID
	Email        string
	PasswordHash string
	CreatedAt    time.Time
}

type SessionRecord struct {
	ID               uuid.UUID
	UserID           uuid.UUID
	CreatedAt        time.Time
	ExpiresAt        time.Time
	RefreshTokenID   uuid.UUID
	RefreshTokenHash []byte
}

type RefreshTokenState struct {
	RefreshTokenID     uuid.UUID
	UserID             uuid.UUID
	SessionID          uuid.UUID
	Consumed           bool
	SessionRevoked     bool
	UserDisabled       bool
	ExpiresAt          time.Time
	IdempotencyKeyHash []byte
	DerivationKeyID    string
}

type RefreshTokenRecord struct {
	ID                 uuid.UUID
	SessionID          uuid.UUID
	Hash               []byte
	IdempotencyKeyHash []byte
	DerivationKeyID    string
	CreatedAt          time.Time
}

type RotationOutcome uint8

const (
	RotationInvalid RotationOutcome = iota
	RotationSucceeded
	RotationReused
	RotationDuplicate
)

type RotationResult struct {
	Outcome         RotationOutcome
	SuccessorHash   []byte
	DerivationKeyID string
}

type Repository interface {
	Register(context.Context, NewUser, SessionRecord) error
	RecordLoginFailure(context.Context, time.Time) error
	UserByEmail(context.Context, string) (User, error)
	UserProfile(context.Context, uuid.UUID, uuid.UUID) (Profile, error)
	UserPreferences(context.Context, uuid.UUID, uuid.UUID) (Preferences, error)
	UpdateUserPreferences(context.Context, uuid.UUID, uuid.UUID, string, time.Time) (Preferences, error)
	UpdateUserPreferenceSettings(context.Context, uuid.UUID, uuid.UUID, PreferenceSettings, time.Time) (Preferences, error)
	ListActiveSessions(context.Context, uuid.UUID, uuid.UUID, time.Time, int32, int32) ([]Session, error)
	CreateSession(context.Context, SessionRecord) error
	RefreshTokenByHash(context.Context, []byte) (RefreshTokenState, error)
	RotateRefreshToken(context.Context, []byte, []byte, *RefreshTokenRecord, time.Time) (RotationResult, error)
	RevokeSession(context.Context, uuid.UUID, uuid.UUID, time.Time) error
	SessionActive(context.Context, uuid.UUID, uuid.UUID, time.Time) (bool, error)
}

type PasswordHasher interface {
	Hash([]byte) (string, error)
	Verify([]byte, string) bool
}

type AccessClaims struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
	ExpiresAt time.Time
}

type AccessTokens interface {
	Issue(uuid.UUID, uuid.UUID, time.Time) (string, time.Time, error)
	Verify(string, time.Time) (AccessClaims, error)
}

type RefreshTokenDeriver interface {
	ActiveKeyID() string
	Derive(string, uuid.UUID, string) (string, error)
}

type TokenPair struct {
	UserID       uuid.UUID
	Email        string
	AccessToken  string
	RefreshToken string
	ExpiresIn    int64
}
