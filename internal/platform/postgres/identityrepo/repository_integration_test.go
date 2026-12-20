package identityrepo

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/goodaarzii/Chirypto/internal/app/identity"
)

func TestRefreshRotationIsIdempotentAndRevokesOnReplay(t *testing.T) {
	connectionURL := os.Getenv("CHIRYPTO_TEST_DATABASE_URL")
	if connectionURL == "" {
		t.Skip("set CHIRYPTO_TEST_DATABASE_URL to a disposable migrated app_db to run PostgreSQL integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, connectionURL)
	if err != nil {
		t.Fatalf("connect to integration database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping integration database: %v", err)
	}
	var schemaReady bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('users') IS NOT NULL AND to_regclass('sessions') IS NOT NULL AND to_regclass('refresh_tokens') IS NOT NULL AND to_regclass('auth_audit_events') IS NOT NULL AND to_regclass('user_preferences') IS NOT NULL AND to_regclass('user_preference_audit_events') IS NOT NULL`).Scan(&schemaReady); err != nil {
		t.Fatalf("check identity schema: %v", err)
	}
	if !schemaReady {
		t.Fatal("identity schema is missing; apply app_db Goose migrations before running this test")
	}
	repository, err := New(pool)
	if err != nil {
		t.Fatalf("create repository: %v", err)
	}
	userID, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate user ID: %v", err)
	}
	sessionID, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate session ID: %v", err)
	}
	refreshID, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate refresh-token ID: %v", err)
	}
	var rawBytes [32]byte
	if _, err := rand.Read(rawBytes[:]); err != nil {
		t.Fatalf("generate initial refresh token: %v", err)
	}
	initialToken := base64.RawURLEncoding.EncodeToString(rawBytes[:])
	initialHash := sha256.Sum256([]byte(initialToken))
	now := time.Now().UTC().Truncate(time.Microsecond)
	user := identity.NewUser{
		ID:           userID,
		Email:        fmt.Sprintf("auth-test-%s@example.invalid", userID.String()),
		PasswordHash: "integration-hash",
		CreatedAt:    now,
	}
	session := identity.SessionRecord{
		ID:               sessionID,
		UserID:           userID,
		CreatedAt:        now,
		ExpiresAt:        now.Add(identity.SessionLifetime),
		RefreshTokenID:   refreshID,
		RefreshTokenHash: initialHash[:],
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM user_preferences WHERE user_id = $1`, userID); err != nil {
			t.Errorf("delete integration user preferences: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM user_preference_audit_events WHERE owner_id = $1`, userID); err != nil {
			t.Errorf("delete integration preference audit events: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM auth_audit_events WHERE user_id = $1`, userID); err != nil {
			t.Errorf("delete integration audit events: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM refresh_tokens WHERE session_id IN (SELECT id FROM sessions WHERE user_id = $1)`, userID); err != nil {
			t.Errorf("delete integration refresh tokens: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM sessions WHERE user_id = $1`, userID); err != nil {
			t.Errorf("delete integration session: %v", err)
		}
		if _, err := pool.Exec(cleanupCtx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
			t.Errorf("delete integration user: %v", err)
		}
	})
	if err := repository.Register(ctx, user, session); err != nil {
		t.Fatalf("register integration identity: %v", err)
	}
	preferences, err := repository.UserPreferences(ctx, userID, userID)
	if err != nil || preferences.UserID != userID || preferences.DefaultQuoteCurrency != identity.DefaultQuoteCurrency ||
		preferences.Theme != identity.DefaultDisplayTheme || preferences.CompactMode != identity.DefaultCompactMode ||
		preferences.NotificationsEnabled != identity.DefaultNotificationsEnabled ||
		preferences.NotificationFrequency != identity.DefaultNotificationFrequency || preferences.UpdatedAt.IsZero() {
		t.Fatalf("default owner preferences=%+v error=%v", preferences, err)
	}
	otherPreferences, err := repository.UserPreferences(ctx, userID, uuid.New())
	if !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("cross-user preferences=%+v error=%v, want ErrNotFound", otherPreferences, err)
	}
	settings := identity.PreferenceSettings{
		DefaultQuoteCurrency: "CAD", Theme: identity.DisplayThemeDark, CompactMode: true,
		NotificationsEnabled: true, NotificationFrequency: identity.NotificationFrequencyDaily,
	}
	updatedPreferences, err := repository.UpdateUserPreferenceSettings(ctx, userID, userID, settings, now.Add(time.Second))
	if err != nil || updatedPreferences.DefaultQuoteCurrency != "CAD" || updatedPreferences.Theme != identity.DisplayThemeDark ||
		!updatedPreferences.CompactMode || !updatedPreferences.NotificationsEnabled ||
		updatedPreferences.NotificationFrequency != identity.NotificationFrequencyDaily || !updatedPreferences.UpdatedAt.Equal(now.Add(time.Second)) {
		t.Fatalf("updated preference settings=%+v error=%v", updatedPreferences, err)
	}
	legacyUpdatedPreferences, err := repository.UpdateUserPreferences(ctx, userID, userID, "EUR", now.Add(2*time.Second))
	if err != nil || legacyUpdatedPreferences.DefaultQuoteCurrency != "EUR" || legacyUpdatedPreferences.Theme != identity.DisplayThemeDark ||
		!legacyUpdatedPreferences.CompactMode || !legacyUpdatedPreferences.NotificationsEnabled ||
		legacyUpdatedPreferences.NotificationFrequency != identity.NotificationFrequencyDaily || !legacyUpdatedPreferences.UpdatedAt.Equal(now.Add(2*time.Second)) {
		t.Fatalf("legacy quote-currency update changed other preference settings: %+v error=%v", legacyUpdatedPreferences, err)
	}
	if _, err := repository.UpdateUserPreferences(ctx, userID, uuid.New(), "CAD", now.Add(2*time.Second)); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("cross-user preference update error=%v, want ErrNotFound", err)
	}
	if _, err := repository.UpdateUserPreferenceSettings(ctx, userID, uuid.New(), settings, now.Add(3*time.Second)); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("cross-user typed preference update error=%v, want ErrNotFound", err)
	}
	preferences, err = repository.UserPreferences(ctx, userID, userID)
	if err != nil || preferences.DefaultQuoteCurrency != "EUR" || preferences.Theme != identity.DisplayThemeDark || !preferences.CompactMode ||
		!preferences.NotificationsEnabled || preferences.NotificationFrequency != identity.NotificationFrequencyDaily {
		t.Fatalf("persisted owner preferences=%+v error=%v", preferences, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE user_preferences SET theme = 'sepia' WHERE user_id = $1`, userID); err == nil {
		t.Fatal("database accepted an invalid display theme")
	}
	var preferenceAuditCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM user_preference_audit_events WHERE owner_id = $1 AND event_type = 'preferences_updated'`, userID).Scan(&preferenceAuditCount); err != nil {
		t.Fatalf("count preference audit events: %v", err)
	}
	if preferenceAuditCount != 2 {
		t.Fatalf("preference audit event count=%d, want 2 successful updates", preferenceAuditCount)
	}
	profile, err := repository.UserProfile(ctx, userID, userID)
	if err != nil || profile.ID != userID || profile.Email != user.Email || profile.CreatedAt.IsZero() {
		t.Fatalf("owner profile=%+v error=%v", profile, err)
	}
	otherUserID, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate other user ID: %v", err)
	}
	if _, err := repository.UserProfile(ctx, userID, otherUserID); !errors.Is(err, identity.ErrNotFound) {
		t.Fatalf("cross-user profile error=%v, want ErrNotFound", err)
	}
	sessions, err := repository.ListActiveSessions(ctx, userID, userID, now, 10, 0)
	if err != nil || len(sessions) != 1 || sessions[0].ID != sessionID || !sessions[0].CreatedAt.Equal(now) || !sessions[0].LastUsedAt.Equal(now) {
		t.Fatalf("owner active sessions=%+v error=%v", sessions, err)
	}
	otherSessions, err := repository.ListActiveSessions(ctx, userID, otherUserID, now, 10, 0)
	if err != nil || len(otherSessions) != 0 {
		t.Fatalf("cross-user active sessions=%+v error=%v, want no rows", otherSessions, err)
	}
	if err := repository.RevokeSession(ctx, otherUserID, sessionID, now.Add(time.Second)); err != nil {
		t.Fatalf("attempt cross-user session revocation: %v", err)
	}
	active, err := repository.SessionActive(ctx, userID, sessionID, now.Add(time.Second))
	if err != nil || !active {
		t.Fatalf("session active after cross-user revocation attempt = %t, %v; want true", active, err)
	}
	var storedHash []byte
	if err := pool.QueryRow(ctx, `SELECT token_hash FROM refresh_tokens WHERE id = $1`, refreshID).Scan(&storedHash); err != nil {
		t.Fatalf("read stored refresh hash: %v", err)
	}
	if len(storedHash) != sha256.Size || string(storedHash) != string(initialHash[:]) {
		t.Fatal("database did not persist the initial refresh-token hash")
	}
	idempotencyKey, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate idempotency key: %v", err)
	}
	idempotencyHash := sha256.Sum256(idempotencyKey[:])
	successorID, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate successor ID: %v", err)
	}
	var successorBytes [32]byte
	if _, err := rand.Read(successorBytes[:]); err != nil {
		t.Fatalf("generate successor refresh token: %v", err)
	}
	successorToken := base64.RawURLEncoding.EncodeToString(successorBytes[:])
	successorHash := sha256.Sum256([]byte(successorToken))
	replacement := &identity.RefreshTokenRecord{
		ID:                 successorID,
		SessionID:          sessionID,
		Hash:               successorHash[:],
		IdempotencyKeyHash: idempotencyHash[:],
		DerivationKeyID:    "integration-key",
		CreatedAt:          now,
	}
	first, err := repository.RotateRefreshToken(ctx, initialHash[:], idempotencyHash[:], replacement, now)
	if err != nil || first.Outcome != identity.RotationSucceeded {
		t.Fatalf("first rotation result=%+v error=%v", first, err)
	}
	retry, err := repository.RotateRefreshToken(ctx, initialHash[:], idempotencyHash[:], nil, now.Add(time.Second))
	if err != nil || retry.Outcome != identity.RotationDuplicate || retry.DerivationKeyID != replacement.DerivationKeyID || string(retry.SuccessorHash) != string(successorHash[:]) {
		t.Fatalf("idempotent retry result=%+v error=%v", retry, err)
	}
	differentIdempotencyHash := sha256.Sum256([]byte("different-request-key"))
	replay, err := repository.RotateRefreshToken(ctx, initialHash[:], differentIdempotencyHash[:], nil, now.Add(2*time.Second))
	if err != nil || replay.Outcome != identity.RotationReused {
		t.Fatalf("replay result=%+v error=%v", replay, err)
	}
	active, err = repository.SessionActive(ctx, userID, sessionID, now.Add(3*time.Second))
	if err != nil || active {
		t.Fatalf("session active after replay = %t, error=%v", active, err)
	}
	for _, eventType := range []string{"registration_succeeded", "refresh_rotated", "refresh_reuse_detected"} {
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM auth_audit_events WHERE user_id = $1 AND session_id = $2 AND event_type = $3`, userID, sessionID, eventType).Scan(&count); err != nil {
			t.Fatalf("count %s audit events: %v", eventType, err)
		}
		if count != 1 {
			t.Errorf("%s audit event count = %d, want 1", eventType, count)
		}
	}
	loginSessionID, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate login session ID: %v", err)
	}
	loginRefreshID, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate login refresh-token ID: %v", err)
	}
	var loginRefreshHash [sha256.Size]byte
	if _, err := rand.Read(loginRefreshHash[:]); err != nil {
		t.Fatalf("generate login refresh-token hash: %v", err)
	}
	loginAt := now.Add(3 * time.Second)
	if err := repository.CreateSession(ctx, identity.SessionRecord{
		ID:               loginSessionID,
		UserID:           userID,
		CreatedAt:        loginAt,
		ExpiresAt:        loginAt.Add(identity.SessionLifetime),
		RefreshTokenID:   loginRefreshID,
		RefreshTokenHash: loginRefreshHash[:],
	}); err != nil {
		t.Fatalf("create login session: %v", err)
	}
	if err := repository.RevokeSession(ctx, userID, loginSessionID, loginAt.Add(time.Second)); err != nil {
		t.Fatalf("revoke login session: %v", err)
	}
	for _, eventType := range []string{"login_succeeded", "session_revoked"} {
		var count int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM auth_audit_events WHERE user_id = $1 AND session_id = $2 AND event_type = $3`, userID, loginSessionID, eventType).Scan(&count); err != nil {
			t.Fatalf("count %s audit events: %v", eventType, err)
		}
		if count != 1 {
			t.Errorf("%s audit event count = %d, want 1", eventType, count)
		}
	}
}
