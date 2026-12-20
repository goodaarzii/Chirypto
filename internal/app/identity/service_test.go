package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRegisterCreatesHashedAccountAndSession(t *testing.T) {
	service, repository, _, now := newTestService(t)
	pair, err := service.Register(context.Background(), "  Person@Example.com ", "a sufficiently long password")
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if pair.Email != "Person@Example.com" || pair.UserID == uuid.Nil || pair.AccessToken == "" || len(pair.RefreshToken) != 43 {
		t.Fatalf("registration response missing expected identity/session fields: %+v", pair)
	}
	if repository.registeredUser.Email != pair.Email || repository.registeredUser.PasswordHash == "a sufficiently long password" {
		t.Fatalf("registered user was not normalized/hashed: %+v", repository.registeredUser)
	}
	if !repository.registeredUser.CreatedAt.Equal(now) || !repository.session.ExpiresAt.Equal(now.Add(SessionLifetime)) {
		t.Fatalf("unexpected UTC account/session times: user=%s session expiry=%s", repository.registeredUser.CreatedAt, repository.session.ExpiresAt)
	}
	storedHash := hashRefreshToken(pair.RefreshToken)
	if len(repository.session.RefreshTokenHash) != sha256.Size || string(repository.session.RefreshTokenHash) != string(storedHash[:]) {
		t.Fatal("repository did not receive only the refresh-token SHA-256 hash")
	}
	if _, err := service.ValidateAccess(context.Background(), pair.AccessToken); err != nil {
		t.Fatalf("validate issued access token: %v", err)
	}
}

func TestRegisterRejectsInvalidInputAndDuplicateEmail(t *testing.T) {
	service, _, _, _ := newTestService(t)
	if _, err := service.Register(context.Background(), "display name <person@example.com>", "a sufficiently long password"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid email error = %v, want ErrInvalidInput", err)
	}
	if _, err := service.Register(context.Background(), "person@example.com", "short"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("short password error = %v, want ErrInvalidInput", err)
	}
	pair, err := service.Register(context.Background(), "person@example.com", "a sufficiently long password")
	if err != nil {
		t.Fatalf("first registration: %v", err)
	}
	if _, err := service.Register(context.Background(), "PERSON@example.com", "another sufficiently long password"); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("duplicate email error = %v, want ErrEmailTaken", err)
	}
	if pair.UserID == uuid.Nil {
		t.Fatal("first registration returned a nil user ID")
	}
}

func TestPasswordHashConcurrencyIsBounded(t *testing.T) {
	service, _, _, _ := newTestService(t)
	blocker := &blockingHasher{started: make(chan struct{}, maximumPasswordHashConcurrency), release: make(chan struct{})}
	t.Cleanup(func() {
		select {
		case <-blocker.release:
		default:
			close(blocker.release)
		}
	})
	service.hasher = blocker
	results := make([]chan error, maximumPasswordHashConcurrency)
	for index := range results {
		results[index] = make(chan error, 1)
		go func(index int) {
			_, err := service.Register(context.Background(), fmt.Sprintf("person-%d@example.com", index), "first password is long enough")
			results[index] <- err
		}(index)
	}
	for range results {
		select {
		case <-blocker.started:
		case <-time.After(time.Second):
			t.Fatal("password hash did not start")
		}
	}
	thirdResult := make(chan error, 1)
	go func() {
		_, err := service.Register(context.Background(), "third@example.com", "third password is long enough")
		thirdResult <- err
	}()
	select {
	case err := <-thirdResult:
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("over-capacity registration error = %v, want ErrUnavailable", err)
		}
	case <-time.After(time.Second):
		t.Fatal("over-capacity password hash did not fail fast")
	}
	close(blocker.release)
	for _, result := range results {
		if err := <-result; err != nil {
			t.Fatalf("registration failed after releasing hash slots: %v", err)
		}
	}
}

func TestLoginDoesNotDistinguishUnknownAndIncorrectCredentials(t *testing.T) {
	service, repository, _, _ := newTestService(t)
	_, unknownErr := service.Login(context.Background(), "unknown@example.com", "a sufficiently long password")
	repository.users[strings.ToLower("known@example.com")] = User{
		ID: uuid.New(), Email: "known@example.com", PasswordHash: "hash:the correct password",
	}
	_, incorrectErr := service.Login(context.Background(), "known@example.com", "a sufficiently long password")
	if !errors.Is(unknownErr, ErrInvalidCredentials) || !errors.Is(incorrectErr, ErrInvalidCredentials) {
		t.Fatalf("unknown account error=%v, incorrect password error=%v", unknownErr, incorrectErr)
	}
	if unknownErr.Error() != incorrectErr.Error() {
		t.Fatalf("credential failures differ: unknown=%q incorrect=%q", unknownErr, incorrectErr)
	}
	if repository.loginFailureCalls != 2 {
		t.Fatalf("login failure audit calls = %d, want 2", repository.loginFailureCalls)
	}
}

func TestLoginFailsClosedWhenFailureAuditCannotBeStored(t *testing.T) {
	service, repository, _, _ := newTestService(t)
	repository.loginFailureErr = errors.New("audit storage unavailable")

	_, err := service.Login(context.Background(), "unknown@example.com", "a sufficiently long password")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("login error = %v, want ErrUnavailable when audit write fails", err)
	}
}

func TestLoginRejectsDisabledUser(t *testing.T) {
	service, repository, _, _ := newTestService(t)
	repository.users["disabled@example.com"] = User{
		ID: uuid.New(), Email: "disabled@example.com", PasswordHash: "hash:a sufficiently long password", Disabled: true,
	}
	if _, err := service.Login(context.Background(), "disabled@example.com", "a sufficiently long password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("disabled-user login error = %v, want ErrInvalidCredentials", err)
	}
}

func TestRefreshRetriesAreIdempotentAndDifferentKeyIsReplay(t *testing.T) {
	service, repository, _, now := newTestService(t)
	userID, sessionID, oldToken := seedRefreshToken(t, repository, now)
	idempotencyKey, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate idempotency key: %v", err)
	}
	first, err := service.Refresh(context.Background(), oldToken, idempotencyKey)
	if err != nil {
		t.Fatalf("first refresh: %v", err)
	}
	second, err := service.Refresh(context.Background(), oldToken, idempotencyKey)
	if err != nil {
		t.Fatalf("idempotent refresh retry: %v", err)
	}
	if first.RefreshToken != second.RefreshToken || first.UserID != userID || second.UserID != userID || first.RefreshToken == oldToken {
		t.Fatalf("refresh results do not preserve one successor: first=%+v second=%+v", first, second)
	}
	if first.AccessToken == second.AccessToken {
		t.Fatal("retry unexpectedly reused the prior access token rather than issuing a fresh short-lived token")
	}
	differentKey, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate second idempotency key: %v", err)
	}
	if _, err := service.Refresh(context.Background(), oldToken, differentKey); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("different-key reuse error = %v, want ErrInvalidToken", err)
	}
	active, err := repository.SessionActive(context.Background(), userID, sessionID, now)
	if err != nil {
		t.Fatalf("check revoked session: %v", err)
	}
	if active {
		t.Fatal("different-key reuse did not revoke the session family")
	}
}

func TestRefreshRejectsExpiredAndMalformedTokens(t *testing.T) {
	service, repository, _, now := newTestService(t)
	_, _, oldToken := seedRefreshToken(t, repository, now)
	oldHash := hashRefreshToken(oldToken)
	repository.refreshByHash[hashKey(oldHash[:])].state.ExpiresAt = now.Add(-time.Second)
	key, err := uuid.NewRandom()
	if err != nil {
		t.Fatalf("generate idempotency key: %v", err)
	}
	if _, err := service.Refresh(context.Background(), oldToken, key); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired token error = %v, want ErrInvalidToken", err)
	}
	if _, err := service.Refresh(context.Background(), "not-a-refresh-token", key); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("malformed token error = %v, want ErrInvalidToken", err)
	}
}

func TestLogoutRevokesSessionAndAccessValidationRejectsIt(t *testing.T) {
	service, _, _, _ := newTestService(t)
	pair, err := service.Register(context.Background(), "person@example.com", "a sufficiently long password")
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := service.Logout(context.Background(), pair.AccessToken); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := service.ValidateAccess(context.Background(), pair.AccessToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("validate after logout error = %v, want ErrInvalidToken", err)
	}
}

func TestNormalizeEmailTrimsAndRejectsDisplayNames(t *testing.T) {
	email, err := NormalizeEmail("  person@example.com  ")
	if err != nil || email != "person@example.com" {
		t.Fatalf("NormalizeEmail = %q, %v", email, err)
	}
	if _, err := NormalizeEmail("Person <person@example.com>"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("display-name email error = %v, want ErrInvalidInput", err)
	}
}

func TestGetProfileUsesOwnerScopedRepositoryLookup(t *testing.T) {
	service, repository, _, _ := newTestService(t)
	ownerID := uuid.New()
	profile := Profile{ID: ownerID, Email: "owner@example.com", CreatedAt: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
	repository.profile = profile

	got, err := service.GetProfile(context.Background(), ownerID, ownerID)
	if err != nil || got != profile {
		t.Fatalf("GetProfile = %+v, %v; want %+v", got, err, profile)
	}
	if repository.profileOwnerID != ownerID || repository.profileTargetID != ownerID {
		t.Fatalf("repository owner/target = %s/%s, want %s/%s", repository.profileOwnerID, repository.profileTargetID, ownerID, ownerID)
	}

	otherID := uuid.New()
	if _, err := service.GetProfile(context.Background(), ownerID, otherID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user profile error = %v, want ErrNotFound", err)
	}
	if repository.profileOwnerID != ownerID || repository.profileTargetID != ownerID {
		t.Fatalf("repository was called for cross-user profile: %s/%s", repository.profileOwnerID, repository.profileTargetID)
	}
}

func TestGetPreferencesUsesOwnerScopedRepositoryLookup(t *testing.T) {
	service, repository, _, _ := newTestService(t)
	ownerID := uuid.New()
	preferences := Preferences{
		UserID:               ownerID,
		DefaultQuoteCurrency: "USD",
		UpdatedAt:            time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC),
	}
	repository.preferences = preferences

	got, err := service.GetPreferences(context.Background(), ownerID, ownerID)
	if err != nil || got != preferences {
		t.Fatalf("GetPreferences = %+v, %v; want %+v", got, err, preferences)
	}
	if repository.preferencesOwnerID != ownerID || repository.preferencesTargetID != ownerID {
		t.Fatalf("repository preferences owner/target = %s/%s, want %s/%s", repository.preferencesOwnerID, repository.preferencesTargetID, ownerID, ownerID)
	}

	otherID := uuid.New()
	if _, err := service.GetPreferences(context.Background(), ownerID, otherID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user preferences error = %v, want ErrNotFound", err)
	}
	if repository.preferencesOwnerID != ownerID || repository.preferencesTargetID != ownerID {
		t.Fatalf("repository was called for cross-user preferences: %s/%s", repository.preferencesOwnerID, repository.preferencesTargetID)
	}
}

func TestUpdatePreferencesNormalizesCurrencyAndRejectsInvalidInput(t *testing.T) {
	service, repository, _, now := newTestService(t)
	ownerID := uuid.New()

	preferences, err := service.UpdatePreferences(context.Background(), ownerID, ownerID, "  eur ")
	if err != nil {
		t.Fatalf("UpdatePreferences: %v", err)
	}
	if preferences.UserID != ownerID || preferences.DefaultQuoteCurrency != "EUR" || !preferences.UpdatedAt.Equal(now) {
		t.Fatalf("unexpected updated preferences: %+v", preferences)
	}
	if repository.updatedCurrency != "EUR" || repository.preferencesOwnerID != ownerID || repository.preferencesTargetID != ownerID {
		t.Fatalf("repository update currency/owner/target = %q/%s/%s", repository.updatedCurrency, repository.preferencesOwnerID, repository.preferencesTargetID)
	}

	for _, value := range []string{"", "US", "USDD", "U$D", "€UR"} {
		if _, err := service.UpdatePreferences(context.Background(), ownerID, ownerID, value); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("UpdatePreferences(%q) error = %v, want ErrInvalidInput", value, err)
		}
	}
	if repository.updatePreferencesCalls != 1 {
		t.Fatalf("repository update calls = %d, want 1 after rejecting invalid currencies", repository.updatePreferencesCalls)
	}
	if _, err := service.UpdatePreferences(context.Background(), ownerID, uuid.New(), "USD"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user preference update error = %v, want ErrNotFound", err)
	}
	if repository.updatePreferencesCalls != 1 {
		t.Fatalf("repository update calls after cross-user request = %d, want 1", repository.updatePreferencesCalls)
	}
}

func TestUpdatePreferenceSettingsValidatesTypedChoicesAndUsesUTC(t *testing.T) {
	service, repository, _, now := newTestService(t)
	ownerID := uuid.New()
	settings := PreferenceSettings{
		DefaultQuoteCurrency:  " eur ",
		Theme:                 DisplayThemeDark,
		CompactMode:           true,
		NotificationsEnabled:  true,
		NotificationFrequency: NotificationFrequencyDaily,
	}
	preferences, err := service.UpdatePreferenceSettings(context.Background(), ownerID, settings)
	if err != nil {
		t.Fatalf("UpdatePreferenceSettings: %v", err)
	}
	if preferences.UserID != ownerID || preferences.DefaultQuoteCurrency != "EUR" || preferences.Theme != DisplayThemeDark ||
		!preferences.CompactMode || !preferences.NotificationsEnabled || preferences.NotificationFrequency != NotificationFrequencyDaily ||
		!preferences.UpdatedAt.Equal(now) {
		t.Fatalf("unexpected updated preference settings: %+v", preferences)
	}
	if repository.updatedSettings.DefaultQuoteCurrency != "EUR" || repository.updatedSettings.Theme != DisplayThemeDark ||
		!repository.updatedSettings.CompactMode || !repository.updatedSettings.NotificationsEnabled ||
		repository.updatedSettings.NotificationFrequency != NotificationFrequencyDaily ||
		repository.preferencesOwnerID != ownerID || repository.preferencesTargetID != ownerID {
		t.Fatalf("repository settings/owner/target = %+v/%s/%s", repository.updatedSettings, repository.preferencesOwnerID, repository.preferencesTargetID)
	}

	for _, invalid := range []PreferenceSettings{
		{DefaultQuoteCurrency: "US", Theme: DisplayThemeSystem, NotificationFrequency: NotificationFrequencyImmediate},
		{DefaultQuoteCurrency: "USD", Theme: "sepia", NotificationFrequency: NotificationFrequencyImmediate},
		{DefaultQuoteCurrency: "USD", Theme: DisplayThemeSystem, NotificationFrequency: "weekly"},
	} {
		if _, err := service.UpdatePreferenceSettings(context.Background(), ownerID, invalid); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("UpdatePreferenceSettings(%+v) error = %v, want ErrInvalidInput", invalid, err)
		}
	}
	if _, err := service.UpdatePreferenceSettings(context.Background(), uuid.Nil, settings); !errors.Is(err, ErrNotFound) {
		t.Fatalf("zero owner preference update error = %v, want ErrNotFound", err)
	}
	if repository.updatePreferenceSettingsCalls != 1 {
		t.Fatalf("repository settings update calls=%d, want 1", repository.updatePreferenceSettingsCalls)
	}
}

func TestListSessionsUsesBoundedOwnerScopedPagination(t *testing.T) {
	service, repository, _, now := newTestService(t)
	ownerID := uuid.New()
	repository.activeSessions = []Session{
		{ID: uuid.New(), CreatedAt: now.Add(-time.Hour), LastUsedAt: now, ExpiresAt: now.Add(SessionLifetime)},
		{ID: uuid.New(), CreatedAt: now.Add(-2 * time.Hour), LastUsedAt: now.Add(-time.Hour), ExpiresAt: now.Add(SessionLifetime)},
		{ID: uuid.New(), CreatedAt: now.Add(-3 * time.Hour), LastUsedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(SessionLifetime)},
	}

	page, err := service.ListSessions(context.Background(), ownerID, ownerID, 1, 1)
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if len(page.Sessions) != 1 || page.Sessions[0].ID != repository.activeSessions[1].ID || !page.HasMore || page.Limit != 1 || page.Offset != 1 {
		t.Fatalf("unexpected session page: %+v", page)
	}
	if repository.listOwnerID != ownerID || repository.listTargetID != ownerID || repository.listLimit != 2 || repository.listOffset != 1 {
		t.Fatalf("repository list owner/target/limit/offset = %s/%s/%d/%d", repository.listOwnerID, repository.listTargetID, repository.listLimit, repository.listOffset)
	}

	if _, err := service.ListSessions(context.Background(), ownerID, uuid.New(), 1, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user list error = %v, want ErrNotFound", err)
	}
	for _, test := range []struct {
		limit  int
		offset int
	}{{limit: 0}, {limit: MaximumSessionPageSize + 1}, {limit: 1, offset: -1}, {limit: 1, offset: MaximumSessionOffset + 1}} {
		if _, err := service.ListSessions(context.Background(), ownerID, ownerID, test.limit, test.offset); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ListSessions(%d, %d) error = %v, want ErrInvalidInput", test.limit, test.offset, err)
		}
	}
	if repository.listCalls != 1 {
		t.Fatalf("repository list calls = %d, want 1 after rejecting cross-user and invalid pagination", repository.listCalls)
	}
}

func TestRevokeUserSessionOnlyRevokesOwnedSession(t *testing.T) {
	service, repository, _, _ := newTestService(t)
	pair, err := service.Register(context.Background(), "session-owner@example.com", "a sufficiently long password")
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	sessionID := repository.session.ID

	if err := service.RevokeUserSession(context.Background(), pair.UserID, uuid.New(), sessionID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user revoke error = %v, want ErrNotFound", err)
	}
	active, err := repository.SessionActive(context.Background(), pair.UserID, sessionID, time.Now().UTC())
	if err != nil || !active {
		t.Fatalf("session active after rejected cross-user revoke = %t, %v; want true", active, err)
	}

	if err := service.RevokeUserSession(context.Background(), pair.UserID, pair.UserID, sessionID); err != nil {
		t.Fatalf("revoke selected session: %v", err)
	}
	if err := service.RevokeUserSession(context.Background(), pair.UserID, pair.UserID, sessionID); err != nil {
		t.Fatalf("repeat selected-session revoke: %v", err)
	}
	active, err = repository.SessionActive(context.Background(), pair.UserID, sessionID, time.Now().UTC())
	if err != nil || active {
		t.Fatalf("session active after revoke = %t, %v; want false", active, err)
	}
}

type fakeRepository struct {
	mu                            sync.Mutex
	users                         map[string]User
	refreshByHash                 map[string]*fakeRefreshRecord
	sessions                      map[uuid.UUID]bool
	registeredUser                NewUser
	session                       SessionRecord
	profile                       Profile
	profileOwnerID                uuid.UUID
	profileTargetID               uuid.UUID
	profileErr                    error
	preferences                   Preferences
	preferencesOwnerID            uuid.UUID
	preferencesTargetID           uuid.UUID
	preferencesErr                error
	updatedCurrency               string
	updatePreferencesCalls        int
	updatePreferencesErr          error
	updatedSettings               PreferenceSettings
	updatePreferenceSettingsCalls int
	updatePreferenceSettingsErr   error
	activeSessions                []Session
	listOwnerID                   uuid.UUID
	listTargetID                  uuid.UUID
	listLimit                     int32
	listOffset                    int32
	listCalls                     int
	loginFailureCalls             int
	loginFailureErr               error
}

type fakeRefreshRecord struct {
	state         RefreshTokenState
	successorHash []byte
}

func newFakeRepository() *fakeRepository {
	return &fakeRepository{
		users:         make(map[string]User),
		refreshByHash: make(map[string]*fakeRefreshRecord),
		sessions:      make(map[uuid.UUID]bool),
	}
}

func (r *fakeRepository) Register(_ context.Context, user NewUser, session SessionRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := strings.ToLower(user.Email)
	if _, exists := r.users[key]; exists {
		return ErrEmailTaken
	}
	r.users[key] = User{ID: user.ID, Email: user.Email, PasswordHash: user.PasswordHash}
	r.registeredUser = user
	r.saveSession(session)
	return nil
}

func (r *fakeRepository) RecordLoginFailure(_ context.Context, _ time.Time) error {
	r.loginFailureCalls++
	return r.loginFailureErr
}

func (r *fakeRepository) UserByEmail(_ context.Context, email string) (User, error) {
	user, ok := r.users[strings.ToLower(email)]
	if !ok {
		return User{}, ErrNotFound
	}
	return user, nil
}

func (r *fakeRepository) UserProfile(_ context.Context, ownerID, targetID uuid.UUID) (Profile, error) {
	r.profileOwnerID = ownerID
	r.profileTargetID = targetID
	if r.profileErr != nil {
		return Profile{}, r.profileErr
	}
	if ownerID != targetID || r.profile.ID != targetID {
		return Profile{}, ErrNotFound
	}
	return r.profile, nil
}

func (r *fakeRepository) UserPreferences(_ context.Context, ownerID, targetID uuid.UUID) (Preferences, error) {
	r.preferencesOwnerID = ownerID
	r.preferencesTargetID = targetID
	if r.preferencesErr != nil {
		return Preferences{}, r.preferencesErr
	}
	if ownerID != targetID || r.preferences.UserID != targetID {
		return Preferences{}, ErrNotFound
	}
	return r.preferences, nil
}

func (r *fakeRepository) UpdateUserPreferences(_ context.Context, ownerID, targetID uuid.UUID, currency string, updatedAt time.Time) (Preferences, error) {
	r.updatePreferencesCalls++
	r.preferencesOwnerID = ownerID
	r.preferencesTargetID = targetID
	r.updatedCurrency = currency
	if r.updatePreferencesErr != nil {
		return Preferences{}, r.updatePreferencesErr
	}
	if ownerID != targetID {
		return Preferences{}, ErrNotFound
	}
	r.preferences.UserID = targetID
	r.preferences.DefaultQuoteCurrency = currency
	r.preferences.UpdatedAt = updatedAt
	return r.preferences, nil
}

func (r *fakeRepository) UpdateUserPreferenceSettings(_ context.Context, ownerID, targetID uuid.UUID, settings PreferenceSettings, updatedAt time.Time) (Preferences, error) {
	r.updatePreferenceSettingsCalls++
	r.preferencesOwnerID = ownerID
	r.preferencesTargetID = targetID
	r.updatedSettings = settings
	if r.updatePreferenceSettingsErr != nil {
		return Preferences{}, r.updatePreferenceSettingsErr
	}
	if ownerID != targetID {
		return Preferences{}, ErrNotFound
	}
	r.preferences = Preferences{
		UserID:                targetID,
		DefaultQuoteCurrency:  settings.DefaultQuoteCurrency,
		Theme:                 settings.Theme,
		CompactMode:           settings.CompactMode,
		NotificationsEnabled:  settings.NotificationsEnabled,
		NotificationFrequency: settings.NotificationFrequency,
		UpdatedAt:             updatedAt,
	}
	return r.preferences, nil
}

func (r *fakeRepository) ListActiveSessions(_ context.Context, ownerID, targetID uuid.UUID, _ time.Time, limit, offset int32) ([]Session, error) {
	r.listCalls++
	r.listOwnerID = ownerID
	r.listTargetID = targetID
	r.listLimit = limit
	r.listOffset = offset
	if ownerID != targetID || int(offset) >= len(r.activeSessions) {
		return []Session{}, nil
	}
	end := int(offset + limit)
	if end > len(r.activeSessions) {
		end = len(r.activeSessions)
	}
	return append([]Session(nil), r.activeSessions[int(offset):end]...), nil
}

func (r *fakeRepository) CreateSession(_ context.Context, session SessionRecord) error {
	r.saveSession(session)
	return nil
}

func (r *fakeRepository) RefreshTokenByHash(_ context.Context, hash []byte) (RefreshTokenState, error) {
	record, ok := r.refreshByHash[hashKey(hash)]
	if !ok {
		return RefreshTokenState{}, ErrNotFound
	}
	return record.state, nil
}

func (r *fakeRepository) RotateRefreshToken(_ context.Context, oldHash, idempotencyKeyHash []byte, replacement *RefreshTokenRecord, now time.Time) (RotationResult, error) {
	record, ok := r.refreshByHash[hashKey(oldHash)]
	if !ok {
		return RotationResult{Outcome: RotationInvalid}, nil
	}
	if !record.state.ExpiresAt.After(now) || record.state.SessionRevoked || record.state.UserDisabled {
		return RotationResult{Outcome: RotationInvalid}, nil
	}
	if record.state.Consumed {
		if string(record.state.IdempotencyKeyHash) == string(idempotencyKeyHash) && r.sessions[record.state.SessionID] {
			return RotationResult{Outcome: RotationDuplicate, SuccessorHash: record.successorHash, DerivationKeyID: record.state.DerivationKeyID}, nil
		}
		r.sessions[record.state.SessionID] = false
		record.state.SessionRevoked = true
		return RotationResult{Outcome: RotationReused}, nil
	}
	if replacement == nil {
		return RotationResult{Outcome: RotationInvalid}, nil
	}
	record.state.Consumed = true
	record.state.IdempotencyKeyHash = append([]byte(nil), idempotencyKeyHash...)
	record.state.DerivationKeyID = replacement.DerivationKeyID
	record.successorHash = append([]byte(nil), replacement.Hash...)
	return RotationResult{Outcome: RotationSucceeded}, nil
}

func (r *fakeRepository) RevokeSession(_ context.Context, userID, sessionID uuid.UUID, _ time.Time) error {
	if _, ok := r.sessions[sessionID]; ok {
		if user, found := r.usersByID(userID); found && user.ID == userID {
			r.sessions[sessionID] = false
		}
	}
	return nil
}

func (r *fakeRepository) SessionActive(_ context.Context, userID, sessionID uuid.UUID, _ time.Time) (bool, error) {
	user, ok := r.usersByID(userID)
	return ok && user.ID == userID && r.sessions[sessionID], nil
}

func (r *fakeRepository) saveSession(session SessionRecord) {
	r.session = session
	r.sessions[session.ID] = true
	r.refreshByHash[hashKey(session.RefreshTokenHash)] = &fakeRefreshRecord{state: RefreshTokenState{
		RefreshTokenID: session.RefreshTokenID,
		UserID:         session.UserID,
		SessionID:      session.ID,
		ExpiresAt:      session.ExpiresAt,
	}}
}

func (r *fakeRepository) usersByID(userID uuid.UUID) (User, bool) {
	for _, user := range r.users {
		if user.ID == userID {
			return user, true
		}
	}
	return User{}, false
}

type fakeHasher struct{}

func (fakeHasher) Hash(value []byte) (string, error) {
	return "hash:" + string(value), nil
}

func (fakeHasher) Verify(value []byte, encoded string) bool {
	return encoded == "hash:"+string(value)
}

type blockingHasher struct {
	started chan struct{}
	release chan struct{}
}

func (h *blockingHasher) Hash(value []byte) (string, error) {
	if string(value) != "chirypto-invalid-account-password" {
		select {
		case h.started <- struct{}{}:
		default:
		}
		<-h.release
	}
	return fakeHasher{}.Hash(value)
}

func (h *blockingHasher) Verify(value []byte, encoded string) bool {
	return fakeHasher{}.Verify(value, encoded)
}

type fakeAccessTokens struct {
	mu     sync.Mutex
	issued map[string]AccessClaims
	next   int
}

func (f *fakeAccessTokens) Issue(userID, sessionID uuid.UUID, issuedAt time.Time) (string, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	token := fmt.Sprintf("access-token-%d", f.next)
	expiresAt := issuedAt.Add(AccessTokenLifetime)
	f.issued[token] = AccessClaims{UserID: userID, SessionID: sessionID, ExpiresAt: expiresAt}
	return token, expiresAt, nil
}

func (f *fakeAccessTokens) Verify(token string, _ time.Time) (AccessClaims, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	claims, ok := f.issued[token]
	if !ok {
		return AccessClaims{}, ErrInvalidToken
	}
	return claims, nil
}

type fakeRefreshDeriver struct {
	activeKeyID string
}

func (d fakeRefreshDeriver) ActiveKeyID() string {
	return d.activeKeyID
}

func (d fakeRefreshDeriver) Derive(previousToken string, idempotencyKey uuid.UUID, keyID string) (string, error) {
	if keyID == "" || (keyID != d.activeKeyID && keyID != "old-key") {
		return "", errors.New("unknown key")
	}
	value := sha256.Sum256([]byte(previousToken + idempotencyKey.String() + keyID))
	return base64.RawURLEncoding.EncodeToString(value[:]), nil
}

func newTestService(t *testing.T) (*Service, *fakeRepository, *fakeAccessTokens, time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.FixedZone("test", -7*60*60))
	repository := newFakeRepository()
	access := &fakeAccessTokens{issued: make(map[string]AccessClaims)}
	service, err := NewService(repository, fakeHasher{}, access, fakeRefreshDeriver{activeKeyID: "current-key"}, func() time.Time { return now })
	if err != nil {
		t.Fatalf("create identity service: %v", err)
	}
	return service, repository, access, now.UTC()
}

func seedRefreshToken(t *testing.T, repository *fakeRepository, now time.Time) (uuid.UUID, uuid.UUID, string) {
	t.Helper()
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
	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		t.Fatalf("generate refresh token: %v", err)
	}
	oldToken := base64.RawURLEncoding.EncodeToString(tokenBytes[:])
	tokenHash := hashRefreshToken(oldToken)
	repository.users["refresh@example.com"] = User{ID: userID, Email: "refresh@example.com", PasswordHash: "hash:a sufficiently long password"}
	repository.sessions[sessionID] = true
	repository.refreshByHash[hashKey(tokenHash[:])] = &fakeRefreshRecord{state: RefreshTokenState{
		RefreshTokenID: refreshID,
		UserID:         userID,
		SessionID:      sessionID,
		ExpiresAt:      now.Add(SessionLifetime),
	}}
	return userID, sessionID, oldToken
}

func hashKey(value []byte) string {
	return fmt.Sprintf("%x", value)
}
