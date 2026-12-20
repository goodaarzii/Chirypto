package identityrepo

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/goodaarzii/Chirypto/internal/app/identity"
	"github.com/goodaarzii/Chirypto/internal/platform/postgres/dbgen"
)

type Repository struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) (*Repository, error) {
	if pool == nil {
		return nil, errors.New("PostgreSQL pool is required")
	}
	return &Repository{pool: pool}, nil
}

func (r *Repository) Register(ctx context.Context, user identity.NewUser, session identity.SessionRecord) error {
	tx, queries, err := r.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin registration transaction: %w", err)
	}
	if err := queries.CreateUser(ctx, dbgen.CreateUserParams{
		ID:           uuidValue(user.ID),
		Email:        user.Email,
		PasswordHash: user.PasswordHash,
		CreatedAt:    timestampValue(user.CreatedAt),
	}); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return fmt.Errorf("insert user: %w", errors.Join(err, rollbackErr))
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_email_lowercase_uq" {
			return identity.ErrEmailTaken
		}
		return fmt.Errorf("insert user: %w", err)
	}
	if err := createSessionAndRefresh(ctx, queries, session); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return fmt.Errorf("create registration session: %w", errors.Join(err, rollbackErr))
		}
		return fmt.Errorf("create registration session: %w", err)
	}
	if err := recordAuditEvent(ctx, queries, identity.AuditRegistrationSucceeded, user.ID, session.ID, user.CreatedAt); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return fmt.Errorf("record registration audit event: %w", errors.Join(err, rollbackErr))
		}
		return fmt.Errorf("record registration audit event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit registration transaction: %w", err)
	}
	return nil
}

func (r *Repository) RecordLoginFailure(ctx context.Context, occurredAt time.Time) error {
	if err := recordAuditEvent(ctx, dbgen.New(r.pool), identity.AuditLoginFailed, uuid.Nil, uuid.Nil, occurredAt); err != nil {
		return fmt.Errorf("insert failed-login audit event: %w", err)
	}
	return nil
}

func (r *Repository) UserByEmail(ctx context.Context, email string) (identity.User, error) {
	row, err := dbgen.New(r.pool).FindUserByEmail(ctx, email)
	if errors.Is(err, pgx.ErrNoRows) {
		return identity.User{}, identity.ErrNotFound
	}
	if err != nil {
		return identity.User{}, fmt.Errorf("query user by email: %w", err)
	}
	userID, err := uuidValueFromDB(row.ID)
	if err != nil {
		return identity.User{}, fmt.Errorf("decode user ID: %w", err)
	}
	return identity.User{
		ID:           userID,
		Email:        row.Email,
		PasswordHash: row.PasswordHash,
		Disabled:     row.DisabledAt.Valid,
	}, nil
}

func (r *Repository) UserProfile(ctx context.Context, ownerID, targetID uuid.UUID) (identity.Profile, error) {
	row, err := dbgen.New(r.pool).FindUserProfile(ctx, dbgen.FindUserProfileParams{
		OwnerID:  uuidValue(ownerID),
		TargetID: uuidValue(targetID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return identity.Profile{}, identity.ErrNotFound
	}
	if err != nil {
		return identity.Profile{}, fmt.Errorf("query user profile: %w", err)
	}
	profileID, err := uuidValueFromDB(row.ID)
	if err != nil {
		return identity.Profile{}, fmt.Errorf("decode profile user ID: %w", err)
	}
	if !row.CreatedAt.Valid {
		return identity.Profile{}, errors.New("database profile creation time is null")
	}
	return identity.Profile{ID: profileID, Email: row.Email, CreatedAt: row.CreatedAt.Time.UTC()}, nil
}

func (r *Repository) UserPreferences(ctx context.Context, ownerID, targetID uuid.UUID) (identity.Preferences, error) {
	row, err := dbgen.New(r.pool).FindUserPreferences(ctx, dbgen.FindUserPreferencesParams{
		OwnerID:  uuidValue(ownerID),
		TargetID: uuidValue(targetID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return identity.Preferences{}, identity.ErrNotFound
	}
	if err != nil {
		return identity.Preferences{}, fmt.Errorf("query user preferences: %w", err)
	}
	userID, err := uuidValueFromDB(row.ID)
	if err != nil {
		return identity.Preferences{}, fmt.Errorf("decode preferences user ID: %w", err)
	}
	if !row.UpdatedAt.Valid {
		return identity.Preferences{}, errors.New("database preferences update time is null")
	}
	return identity.Preferences{
		UserID:                userID,
		DefaultQuoteCurrency:  row.DefaultQuoteCurrency,
		Theme:                 identity.DisplayTheme(row.Theme),
		CompactMode:           row.CompactMode,
		NotificationsEnabled:  row.NotificationsEnabled,
		NotificationFrequency: identity.NotificationFrequency(row.NotificationFrequency),
		UpdatedAt:             row.UpdatedAt.Time.UTC(),
	}, nil
}

func (r *Repository) UpdateUserPreferences(ctx context.Context, ownerID, targetID uuid.UUID, currency string, updatedAt time.Time) (identity.Preferences, error) {
	tx, queries, err := r.begin(ctx)
	if err != nil {
		return identity.Preferences{}, fmt.Errorf("begin preference update transaction: %w", err)
	}
	row, err := queries.UpsertUserPreferences(ctx, dbgen.UpsertUserPreferencesParams{
		OwnerID:              uuidValue(ownerID),
		TargetID:             uuidValue(targetID),
		DefaultQuoteCurrency: currency,
		UpdatedAt:            timestampValue(updatedAt),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.Preferences{}, errors.Join(identity.ErrNotFound, rollbackErr)
		}
		return identity.Preferences{}, identity.ErrNotFound
	}
	if err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.Preferences{}, fmt.Errorf("upsert user preferences: %w", errors.Join(err, rollbackErr))
		}
		return identity.Preferences{}, fmt.Errorf("upsert user preferences: %w", err)
	}
	preferences, err := preferencesFromDB(row.UserID, row.DefaultQuoteCurrency, row.Theme, row.CompactMode, row.NotificationsEnabled, row.NotificationFrequency, row.UpdatedAt)
	if err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.Preferences{}, errors.Join(err, rollbackErr)
		}
		return identity.Preferences{}, err
	}
	if err := recordUserPreferenceAuditEvent(ctx, queries, ownerID, updatedAt); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.Preferences{}, fmt.Errorf("record preference audit event: %w", errors.Join(err, rollbackErr))
		}
		return identity.Preferences{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return identity.Preferences{}, fmt.Errorf("commit preference update transaction: %w", err)
	}
	return preferences, nil
}

func (r *Repository) UpdateUserPreferenceSettings(ctx context.Context, ownerID, targetID uuid.UUID, settings identity.PreferenceSettings, updatedAt time.Time) (identity.Preferences, error) {
	tx, queries, err := r.begin(ctx)
	if err != nil {
		return identity.Preferences{}, fmt.Errorf("begin preference settings transaction: %w", err)
	}
	row, err := queries.UpsertUserPreferenceSettings(ctx, dbgen.UpsertUserPreferenceSettingsParams{
		OwnerID:               uuidValue(ownerID),
		TargetID:              uuidValue(targetID),
		DefaultQuoteCurrency:  settings.DefaultQuoteCurrency,
		Theme:                 string(settings.Theme),
		CompactMode:           settings.CompactMode,
		NotificationsEnabled:  settings.NotificationsEnabled,
		NotificationFrequency: string(settings.NotificationFrequency),
		UpdatedAt:             timestampValue(updatedAt),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.Preferences{}, errors.Join(identity.ErrNotFound, rollbackErr)
		}
		return identity.Preferences{}, identity.ErrNotFound
	}
	if err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.Preferences{}, fmt.Errorf("upsert user preference settings: %w", errors.Join(err, rollbackErr))
		}
		return identity.Preferences{}, fmt.Errorf("upsert user preference settings: %w", err)
	}
	preferences, err := preferencesFromDB(row.UserID, row.DefaultQuoteCurrency, row.Theme, row.CompactMode, row.NotificationsEnabled, row.NotificationFrequency, row.UpdatedAt)
	if err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.Preferences{}, errors.Join(err, rollbackErr)
		}
		return identity.Preferences{}, err
	}
	if err := recordUserPreferenceAuditEvent(ctx, queries, ownerID, updatedAt); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.Preferences{}, fmt.Errorf("record preference audit event: %w", errors.Join(err, rollbackErr))
		}
		return identity.Preferences{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return identity.Preferences{}, fmt.Errorf("commit preference settings transaction: %w", err)
	}
	return preferences, nil
}

func preferencesFromDB(userID pgtype.UUID, currency, theme string, compactMode, notificationsEnabled bool, notificationFrequency string, updatedAt pgtype.Timestamptz) (identity.Preferences, error) {
	decodedUserID, err := uuidValueFromDB(userID)
	if err != nil {
		return identity.Preferences{}, fmt.Errorf("decode preferences user ID: %w", err)
	}
	if !updatedAt.Valid {
		return identity.Preferences{}, errors.New("database preferences update time is null")
	}
	return identity.Preferences{
		UserID:                decodedUserID,
		DefaultQuoteCurrency:  currency,
		Theme:                 identity.DisplayTheme(theme),
		CompactMode:           compactMode,
		NotificationsEnabled:  notificationsEnabled,
		NotificationFrequency: identity.NotificationFrequency(notificationFrequency),
		UpdatedAt:             updatedAt.Time.UTC(),
	}, nil
}

func recordUserPreferenceAuditEvent(ctx context.Context, queries *dbgen.Queries, ownerID uuid.UUID, occurredAt time.Time) error {
	eventID, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("generate preference audit event ID: %w", err)
	}
	if err := queries.RecordUserPreferenceAuditEvent(ctx, dbgen.RecordUserPreferenceAuditEventParams{
		ID:         uuidValue(eventID),
		OwnerID:    uuidValue(ownerID),
		EventType:  string(identity.AuditPreferencesUpdated),
		OccurredAt: timestampValue(occurredAt),
	}); err != nil {
		return fmt.Errorf("insert preference audit event: %w", err)
	}
	return nil
}

func (r *Repository) ListActiveSessions(ctx context.Context, ownerID, targetID uuid.UUID, asOf time.Time, limit, offset int32) ([]identity.Session, error) {
	rows, err := dbgen.New(r.pool).ListActiveSessions(ctx, dbgen.ListActiveSessionsParams{
		OwnerID:    uuidValue(ownerID),
		TargetID:   uuidValue(targetID),
		AsOf:       timestampValue(asOf),
		PageLimit:  limit,
		PageOffset: offset,
	})
	if err != nil {
		return nil, fmt.Errorf("query active sessions: %w", err)
	}
	sessions := make([]identity.Session, 0, len(rows))
	for _, row := range rows {
		sessionID, err := uuidValueFromDB(row.ID)
		if err != nil {
			return nil, fmt.Errorf("decode session ID: %w", err)
		}
		if !row.CreatedAt.Valid || !row.LastUsedAt.Valid || !row.ExpiresAt.Valid {
			return nil, errors.New("database active session has a null timestamp")
		}
		sessions = append(sessions, identity.Session{
			ID:         sessionID,
			CreatedAt:  row.CreatedAt.Time.UTC(),
			LastUsedAt: row.LastUsedAt.Time.UTC(),
			ExpiresAt:  row.ExpiresAt.Time.UTC(),
		})
	}
	return sessions, nil
}

func (r *Repository) CreateSession(ctx context.Context, session identity.SessionRecord) error {
	tx, queries, err := r.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin session transaction: %w", err)
	}
	if err := createSessionAndRefresh(ctx, queries, session); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return fmt.Errorf("create session: %w", errors.Join(err, rollbackErr))
		}
		return fmt.Errorf("create session: %w", err)
	}
	if err := recordAuditEvent(ctx, queries, identity.AuditLoginSucceeded, session.UserID, session.ID, session.CreatedAt); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return fmt.Errorf("record login audit event: %w", errors.Join(err, rollbackErr))
		}
		return fmt.Errorf("record login audit event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit session transaction: %w", err)
	}
	return nil
}

func (r *Repository) RefreshTokenByHash(ctx context.Context, hash []byte) (identity.RefreshTokenState, error) {
	row, err := dbgen.New(r.pool).FindRefreshToken(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return identity.RefreshTokenState{}, identity.ErrNotFound
	}
	if err != nil {
		return identity.RefreshTokenState{}, fmt.Errorf("query refresh token: %w", err)
	}
	return refreshState(row.RefreshTokenID, row.SessionID, row.UserID, row.ConsumedAt, row.ExpiresAt, row.RevokedAt, row.DisabledAt, row.IdempotencyKeyHash, row.DerivationKeyID)
}

func (r *Repository) RotateRefreshToken(ctx context.Context, oldHash, idempotencyKeyHash []byte, replacement *identity.RefreshTokenRecord, now time.Time) (identity.RotationResult, error) {
	tx, queries, err := r.begin(ctx)
	if err != nil {
		return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("begin refresh rotation: %w", err)
	}
	row, err := queries.LockRefreshToken(ctx, oldHash)
	if errors.Is(err, pgx.ErrNoRows) {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("finish unknown refresh token: %w", rollbackErr)
		}
		return identity.RotationResult{Outcome: identity.RotationInvalid}, nil
	}
	if err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("lock refresh token: %w", errors.Join(err, rollbackErr))
		}
		return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("lock refresh token: %w", err)
	}
	state, err := refreshState(row.RefreshTokenID, row.SessionID, row.UserID, row.ConsumedAt, row.ExpiresAt, row.RevokedAt, row.DisabledAt, row.IdempotencyKeyHash, row.DerivationKeyID)
	if err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, errors.Join(err, rollbackErr)
		}
		return identity.RotationResult{Outcome: identity.RotationInvalid}, err
	}
	if state.SessionRevoked || state.UserDisabled || !state.ExpiresAt.After(now) {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("finish inactive refresh token: %w", rollbackErr)
		}
		return identity.RotationResult{Outcome: identity.RotationInvalid}, nil
	}
	if state.Consumed {
		if len(state.IdempotencyKeyHash) == 32 && len(idempotencyKeyHash) == 32 &&
			subtle.ConstantTimeCompare(state.IdempotencyKeyHash, idempotencyKeyHash) == 1 &&
			state.DerivationKeyID != "" && row.ReplacedByTokenID.Valid {
			successorHash, lookupErr := queries.FindUnconsumedSuccessorHash(ctx, row.ReplacedByTokenID)
			if lookupErr == nil && len(successorHash) == 32 {
				if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
					return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("finish idempotent refresh: %w", rollbackErr)
				}
				return identity.RotationResult{
					Outcome:         identity.RotationDuplicate,
					SuccessorHash:   successorHash,
					DerivationKeyID: state.DerivationKeyID,
				}, nil
			}
			if lookupErr != nil && !errors.Is(lookupErr, pgx.ErrNoRows) {
				if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
					return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("look up replacement refresh token: %w", errors.Join(lookupErr, rollbackErr))
				}
				return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("look up replacement refresh token: %w", lookupErr)
			}
		}
		if err := queries.RevokeSessionFamily(ctx, dbgen.RevokeSessionFamilyParams{ID: uuidValue(state.SessionID), RevokedAt: timestampValue(now)}); err != nil {
			if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
				return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("revoke replayed session family: %w", errors.Join(err, rollbackErr))
			}
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("revoke replayed session family: %w", err)
		}
		if err := recordAuditEvent(ctx, queries, identity.AuditRefreshReuseDetected, state.UserID, state.SessionID, now); err != nil {
			if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
				return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("record refresh-reuse audit event: %w", errors.Join(err, rollbackErr))
			}
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("record refresh-reuse audit event: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("commit replay revocation: %w", err)
		}
		return identity.RotationResult{Outcome: identity.RotationReused}, nil
	}
	if replacement == nil || len(replacement.Hash) != 32 || len(replacement.IdempotencyKeyHash) != 32 ||
		len(replacement.DerivationKeyID) == 0 || len(replacement.DerivationKeyID) > 64 ||
		subtle.ConstantTimeCompare(replacement.IdempotencyKeyHash, idempotencyKeyHash) != 1 {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("finish invalid refresh token: %w", rollbackErr)
		}
		return identity.RotationResult{Outcome: identity.RotationInvalid}, nil
	}
	consumed, err := queries.ConsumeRefreshToken(ctx, dbgen.ConsumeRefreshTokenParams{
		ID:                 uuidValue(state.RefreshTokenID),
		ReplacedByTokenID:  uuidValue(replacement.ID),
		ConsumedAt:         timestampValue(now),
		IdempotencyKeyHash: replacement.IdempotencyKeyHash,
		DerivationKeyID:    pgtype.Text{String: replacement.DerivationKeyID, Valid: true},
	})
	if err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("consume old refresh token: %w", errors.Join(err, rollbackErr))
		}
		return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("consume old refresh token: %w", err)
	}
	if consumed != 1 {
		if err := queries.RevokeSessionFamily(ctx, dbgen.RevokeSessionFamilyParams{ID: uuidValue(state.SessionID), RevokedAt: timestampValue(now)}); err != nil {
			if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
				return identity.RotationResult{Outcome: identity.RotationInvalid}, errors.Join(err, rollbackErr)
			}
			return identity.RotationResult{Outcome: identity.RotationInvalid}, err
		}
		if err := recordAuditEvent(ctx, queries, identity.AuditRefreshReuseDetected, state.UserID, state.SessionID, now); err != nil {
			if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
				return identity.RotationResult{Outcome: identity.RotationInvalid}, errors.Join(err, rollbackErr)
			}
			return identity.RotationResult{Outcome: identity.RotationInvalid}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("commit concurrent replay revocation: %w", err)
		}
		return identity.RotationResult{Outcome: identity.RotationReused}, nil
	}
	if err := queries.CreateRefreshToken(ctx, dbgen.CreateRefreshTokenParams{
		ID:        uuidValue(replacement.ID),
		SessionID: uuidValue(replacement.SessionID),
		TokenHash: replacement.Hash,
		CreatedAt: timestampValue(replacement.CreatedAt),
	}); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("insert replacement refresh token: %w", errors.Join(err, rollbackErr))
		}
		return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("insert replacement refresh token: %w", err)
	}
	if err := queries.UpdateSessionLastUsed(ctx, dbgen.UpdateSessionLastUsedParams{ID: uuidValue(state.SessionID), LastUsedAt: timestampValue(now)}); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("update session activity: %w", errors.Join(err, rollbackErr))
		}
		return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("update session activity: %w", err)
	}
	if err := recordAuditEvent(ctx, queries, identity.AuditRefreshRotated, state.UserID, state.SessionID, now); err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("record refresh-rotation audit event: %w", errors.Join(err, rollbackErr))
		}
		return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("record refresh-rotation audit event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return identity.RotationResult{Outcome: identity.RotationInvalid}, fmt.Errorf("commit refresh rotation: %w", err)
	}
	return identity.RotationResult{Outcome: identity.RotationSucceeded}, nil
}

func (r *Repository) RevokeSession(ctx context.Context, userID, sessionID uuid.UUID, now time.Time) error {
	tx, queries, err := r.begin(ctx)
	if err != nil {
		return fmt.Errorf("begin session revocation: %w", err)
	}
	rowsAffected, err := queries.RevokeSession(ctx, dbgen.RevokeSessionParams{
		ID:        uuidValue(sessionID),
		UserID:    uuidValue(userID),
		RevokedAt: timestampValue(now),
	})
	if err != nil {
		if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
			return fmt.Errorf("revoke user session: %w", errors.Join(err, rollbackErr))
		}
		return fmt.Errorf("revoke user session: %w", err)
	}
	if rowsAffected > 0 {
		if err := recordAuditEvent(ctx, queries, identity.AuditSessionRevoked, userID, sessionID, now); err != nil {
			if rollbackErr := rollback(ctx, tx); rollbackErr != nil {
				return fmt.Errorf("record session-revocation audit event: %w", errors.Join(err, rollbackErr))
			}
			return fmt.Errorf("record session-revocation audit event: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit session revocation: %w", err)
	}
	return nil
}

func (r *Repository) SessionActive(ctx context.Context, userID, sessionID uuid.UUID, now time.Time) (bool, error) {
	active, err := dbgen.New(r.pool).IsSessionActive(ctx, dbgen.IsSessionActiveParams{
		ID:        uuidValue(sessionID),
		UserID:    uuidValue(userID),
		ExpiresAt: timestampValue(now),
	})
	if err != nil {
		return false, fmt.Errorf("check active session: %w", err)
	}
	return active, nil
}

func (r *Repository) begin(ctx context.Context) (pgx.Tx, *dbgen.Queries, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	return tx, dbgen.New(tx), nil
}

func createSessionAndRefresh(ctx context.Context, queries *dbgen.Queries, session identity.SessionRecord) error {
	if err := queries.CreateSession(ctx, dbgen.CreateSessionParams{
		ID:        uuidValue(session.ID),
		UserID:    uuidValue(session.UserID),
		CreatedAt: timestampValue(session.CreatedAt),
		ExpiresAt: timestampValue(session.ExpiresAt),
	}); err != nil {
		return fmt.Errorf("insert session: %w", err)
	}
	if err := queries.CreateRefreshToken(ctx, dbgen.CreateRefreshTokenParams{
		ID:        uuidValue(session.RefreshTokenID),
		SessionID: uuidValue(session.ID),
		TokenHash: session.RefreshTokenHash,
		CreatedAt: timestampValue(session.CreatedAt),
	}); err != nil {
		return fmt.Errorf("insert initial refresh token: %w", err)
	}
	return nil
}

func recordAuditEvent(ctx context.Context, queries *dbgen.Queries, eventType identity.AuditEventType, userID, sessionID uuid.UUID, occurredAt time.Time) error {
	if err := queries.RecordAuthAuditEvent(ctx, dbgen.RecordAuthAuditEventParams{
		EventType:  string(eventType),
		UserID:     nullableUUIDValue(userID),
		SessionID:  nullableUUIDValue(sessionID),
		OccurredAt: timestampValue(occurredAt),
	}); err != nil {
		return fmt.Errorf("insert %s event: %w", eventType, err)
	}
	return nil
}

func refreshState(tokenID, sessionID, userID pgtype.UUID, consumedAt, expiresAt, revokedAt, disabledAt pgtype.Timestamptz, idempotencyHash []byte, derivationKeyID pgtype.Text) (identity.RefreshTokenState, error) {
	tokenUUID, err := uuidValueFromDB(tokenID)
	if err != nil {
		return identity.RefreshTokenState{}, fmt.Errorf("decode refresh-token ID: %w", err)
	}
	sessionUUID, err := uuidValueFromDB(sessionID)
	if err != nil {
		return identity.RefreshTokenState{}, fmt.Errorf("decode session ID: %w", err)
	}
	userUUID, err := uuidValueFromDB(userID)
	if err != nil {
		return identity.RefreshTokenState{}, fmt.Errorf("decode user ID: %w", err)
	}
	if !expiresAt.Valid {
		return identity.RefreshTokenState{}, errors.New("database session expiry is null")
	}
	return identity.RefreshTokenState{
		RefreshTokenID:     tokenUUID,
		UserID:             userUUID,
		SessionID:          sessionUUID,
		Consumed:           consumedAt.Valid,
		SessionRevoked:     revokedAt.Valid,
		UserDisabled:       disabledAt.Valid,
		ExpiresAt:          expiresAt.Time.UTC(),
		IdempotencyKeyHash: append([]byte(nil), idempotencyHash...),
		DerivationKeyID:    derivationKeyID.String,
	}, nil
}

func uuidValue(value uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: [16]byte(value), Valid: true}
}

func nullableUUIDValue(value uuid.UUID) pgtype.UUID {
	if value == uuid.Nil {
		return pgtype.UUID{}
	}
	return uuidValue(value)
}

func uuidValueFromDB(value pgtype.UUID) (uuid.UUID, error) {
	if !value.Valid {
		return uuid.Nil, errors.New("database UUID is null")
	}
	return uuid.UUID(value.Bytes), nil
}

func timestampValue(value time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: value.UTC(), Valid: true}
}

func rollback(ctx context.Context, tx pgx.Tx) error {
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		return err
	}
	return nil
}
