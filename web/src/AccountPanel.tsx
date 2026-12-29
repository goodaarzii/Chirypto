import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from 'react';
import {
  addWatchlistAsset,
  createMyAlert,
  createWatchlist,
  deleteMyAlert,
  deleteWatchlist,
  getMyProfile,
  getMyPreferences,
  listAlertTriggerHistory,
  listMyAlerts,
  listMySessions,
  listWatchlists,
  removeWatchlistAsset,
  reorderWatchlistItems,
  revokeMySession,
  renameWatchlist,
  updateMyAlert,
  updateMyPreferences,
  type AlertRule,
  type AlertRuleType,
  type AlertTriggerPage,
  type UserPreferences,
  type UserProfile,
  type UserSessionPage,
  type Watchlist,
} from './accountApi';
import { AuthRequestError } from './authErrors';
import { useAuth } from './useAuth';
import type { MarketAsset } from './market';

interface AccountPanelProps {
  readonly assets: readonly MarketAsset[];
  readonly onThemeChange: (theme: 'system' | 'light' | 'dark') => void;
}

interface AccountData {
  readonly watchlists: readonly Watchlist[] | null;
  readonly preferences: UserPreferences | null;
  readonly alerts: Awaited<ReturnType<typeof listMyAlerts>> | null;
  readonly profile: UserProfile | null;
  readonly sessions: UserSessionPage | null;
}

const emptyAccountData: AccountData = {
  watchlists: null,
  preferences: null,
  alerts: null,
  profile: null,
  sessions: null,
};

const accountTabs = [
  { id: 'profile', label: 'Profile' },
  { id: 'sessions', label: 'Sessions' },
  { id: 'watchlists', label: 'Watchlists' },
  { id: 'preferences', label: 'Preferences' },
  { id: 'alerts', label: 'Alerts' },
] as const;

type AccountTab = (typeof accountTabs)[number]['id'];

const alertRuleTypes: readonly {
  readonly value: AlertRuleType;
  readonly label: string;
}[] = [
  { value: 'price_above', label: 'Price rises above' },
  { value: 'price_below', label: 'Price falls below' },
  { value: 'percent_up', label: 'Daily change rises above' },
  { value: 'percent_down', label: 'Daily change falls below' },
];

function accountErrorMessage(error: unknown): string {
  if (error instanceof AuthRequestError && error.status === 401) {
    return 'Your browser session expired. Sign in again to continue.';
  }
  if (error instanceof AuthRequestError && error.status === 429) {
    return 'Too many account requests. Wait briefly, then retry.';
  }
  return 'The account request could not be completed. Retry without changing the request.';
}

function formatAccountTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return 'Time unavailable';
  return `${new Intl.DateTimeFormat('en-US', {
    dateStyle: 'medium',
    timeStyle: 'short',
    timeZone: 'UTC',
  }).format(date)} UTC`;
}

function alertTypeLabel(type: AlertRuleType): string {
  return alertRuleTypes.find((option) => option.value === type)?.label ?? type;
}

function useAccountData() {
  const { request, status, userId } = useAuth();
  const [loaded, setLoaded] = useState<{
    readonly userId: string;
    readonly revision: number;
    readonly data: AccountData;
    readonly error: string | null;
  } | null>(null);
  const [revision, setRevision] = useState(0);

  const reload = useCallback(() => setRevision((value) => value + 1), []);

  useEffect(() => {
    if (status !== 'authenticated' || userId === null) return;
    let active = true;
    Promise.allSettled([
      listWatchlists(request),
      getMyPreferences(request),
      listMyAlerts(request),
      getMyProfile(request),
      listMySessions(request),
    ]).then((results) => {
      if (!active) return;
      const next: AccountData = {
        watchlists: results[0].status === 'fulfilled' ? results[0].value : null,
        preferences:
          results[1].status === 'fulfilled' ? results[1].value : null,
        alerts: results[2].status === 'fulfilled' ? results[2].value : null,
        profile: results[3].status === 'fulfilled' ? results[3].value : null,
        sessions: results[4].status === 'fulfilled' ? results[4].value : null,
      };
      const failed = results.some((result) => result.status === 'rejected');
      setLoaded({
        userId,
        revision,
        data: next,
        error: failed ? 'Some account sections could not be loaded.' : null,
      });
    });
    return () => {
      active = false;
    };
  }, [request, revision, status, userId]);

  const currentUserData = loaded?.userId === userId ? loaded : null;
  const currentRevision = currentUserData?.revision === revision;

  return {
    data: currentUserData?.data ?? emptyAccountData,
    error: currentRevision ? currentUserData.error : null,
    loading:
      status === 'authenticated' && (!currentUserData || !currentRevision),
    reload,
    setData: (update: (current: AccountData) => AccountData) => {
      setLoaded((current) => {
        if (!current || current.userId !== userId) return current;
        return { ...current, data: update(current.data) };
      });
    },
  };
}

export function AccountPanel({ assets, onThemeChange }: AccountPanelProps) {
  const {
    email,
    error: authError,
    register,
    request,
    retrySession,
    signIn,
    signOut,
    status,
  } = useAuth();
  const { data, error, loading, reload, setData } = useAccountData();
  const [authMode, setAuthMode] = useState<'login' | 'register'>('login');
  const [formError, setFormError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionMessage, setActionMessage] = useState<string | null>(null);
  const [authBusy, setAuthBusy] = useState(false);
  const [selectedTab, setSelectedTab] = useState<AccountTab>('profile');

  useEffect(() => {
    if (data.preferences) {
      onThemeChange(data.preferences.theme);
      document.documentElement.dataset.compact = String(
        data.preferences.compact_mode,
      );
    } else {
      delete document.documentElement.dataset.compact;
    }
  }, [data.preferences, onThemeChange]);

  async function submitAuth(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    setAuthBusy(true);
    setFormError(null);
    const formData = new FormData(event.currentTarget);
    const emailValue = String(formData.get('email') ?? '').trim();
    const password = String(formData.get('password') ?? '');
    try {
      if (authMode === 'login') await signIn(emailValue, password);
      else await register(emailValue, password);
      form.reset();
    } catch (requestError) {
      setFormError(
        requestError instanceof AuthRequestError && requestError.status === 401
          ? 'Email or password was not accepted.'
          : 'Unable to complete sign-in. Check the details and try again.',
      );
    } finally {
      setAuthBusy(false);
    }
  }

  function handleAccountTabKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    const currentIndex = accountTabs.findIndex((tab) => tab.id === selectedTab);
    let nextIndex: number;
    switch (event.key) {
      case 'ArrowRight':
        nextIndex = (currentIndex + 1) % accountTabs.length;
        break;
      case 'ArrowLeft':
        nextIndex =
          (currentIndex - 1 + accountTabs.length) % accountTabs.length;
        break;
      case 'Home':
        nextIndex = 0;
        break;
      case 'End':
        nextIndex = accountTabs.length - 1;
        break;
      default:
        return;
    }
    event.preventDefault();
    const nextTab = accountTabs[nextIndex];
    setSelectedTab(nextTab.id);
    document.getElementById(`account-tab-${nextTab.id}`)?.focus();
  }

  return (
    <section
      aria-labelledby="account-panel-title"
      className="account-panel"
      id="account-panel"
    >
      <div className="account-panel-heading">
        <div>
          <p className="eyebrow">PERSONAL SPACE</p>
          <h2 id="account-panel-title">Account settings</h2>
        </div>
        {status === 'authenticated' ? (
          <div className="account-identity">
            <span>{email}</span>
            <button
              className="text-button"
              onClick={() => {
                setSelectedTab('profile');
                void signOut().catch(() =>
                  setActionError(
                    'Sign-out could not be confirmed. Retry after checking your connection.',
                  ),
                );
              }}
              type="button"
            >
              Sign out
            </button>
          </div>
        ) : null}
      </div>

      {status === 'loading' ? (
        <p className="account-state" role="status">
          Checking browser session…
        </p>
      ) : status !== 'authenticated' ? (
        <div className="account-signin">
          <p>
            Sign in to manage your own watchlists, display preferences, and
            alert rules. The public market overview does not require an account.
          </p>
          {authError ? (
            <p className="account-error" role="alert">
              {authError}
            </p>
          ) : null}
          {status === 'error' ? (
            <button
              className="text-button"
              onClick={() => void retrySession()}
              type="button"
            >
              Retry session
            </button>
          ) : null}
          {formError ? (
            <p className="account-error" role="alert">
              {formError}
            </p>
          ) : null}
          <div
            aria-label="Account action"
            className="account-mode-switch"
            role="group"
          >
            <button
              aria-pressed={authMode === 'login'}
              className="filter-button"
              onClick={() => setAuthMode('login')}
              type="button"
            >
              Sign in
            </button>
            <button
              aria-pressed={authMode === 'register'}
              className="filter-button"
              onClick={() => setAuthMode('register')}
              type="button"
            >
              Create account
            </button>
          </div>
          <form
            className="account-form account-auth-form"
            onSubmit={submitAuth}
          >
            <label>
              Email
              <input
                autoComplete="email"
                maxLength={254}
                name="email"
                required
                type="email"
              />
            </label>
            <label>
              Password
              <input
                autoComplete={
                  authMode === 'login' ? 'current-password' : 'new-password'
                }
                maxLength={1024}
                minLength={authMode === 'register' ? 12 : 1}
                name="password"
                required
                type="password"
              />
            </label>
            <button
              className="primary-button"
              disabled={authBusy}
              type="submit"
            >
              {authBusy
                ? 'Working…'
                : authMode === 'login'
                  ? 'Sign in'
                  : 'Create account'}
            </button>
          </form>
          <p className="account-caution">
            Browser refresh tokens stay in an HttpOnly cookie. Access and CSRF
            tokens stay in memory; account email is not verified by this demo.
          </p>
        </div>
      ) : (
        <div className="account-content">
          {error ? (
            <p className="account-error" role="alert">
              {error}
            </p>
          ) : null}
          {error ? (
            <button className="secondary-button" onClick={reload} type="button">
              Reload account data
            </button>
          ) : null}
          {actionError ? (
            <p className="account-error" role="alert">
              {actionError}
            </p>
          ) : null}
          {actionMessage ? (
            <p className="account-success" role="status">
              {actionMessage}
            </p>
          ) : null}
          {loading ||
          (data.watchlists === null &&
            data.preferences === null &&
            data.alerts === null &&
            data.profile === null &&
            data.sessions === null &&
            !error) ? (
            <p className="account-state" role="status">
              Loading account data…
            </p>
          ) : (
            <>
              <div
                aria-label="Account sections"
                className="account-tabs"
                onKeyDown={handleAccountTabKeyDown}
                role="tablist"
              >
                {accountTabs.map((tab) => (
                  <button
                    aria-controls="account-tabpanel"
                    aria-selected={selectedTab === tab.id}
                    className="account-tab"
                    id={`account-tab-${tab.id}`}
                    key={tab.id}
                    onClick={() => setSelectedTab(tab.id)}
                    role="tab"
                    tabIndex={selectedTab === tab.id ? 0 : -1}
                    type="button"
                  >
                    {tab.label}
                  </button>
                ))}
              </div>
              <div
                aria-labelledby={`account-tab-${selectedTab}`}
                className="account-tabpanel"
                id="account-tabpanel"
                role="tabpanel"
                tabIndex={0}
              >
                {selectedTab === 'profile' ? (
                  data.profile ? (
                    <ProfileSummary profile={data.profile} />
                  ) : (
                    <p className="account-state">
                      Profile information is currently unavailable.
                    </p>
                  )
                ) : null}
                {selectedTab === 'sessions' ? (
                  data.sessions ? (
                    <SessionManager
                      onChange={reload}
                      onError={setActionError}
                      onSuccess={setActionMessage}
                      page={data.sessions}
                      request={request}
                    />
                  ) : (
                    <p className="account-state">
                      Session management is currently unavailable.
                    </p>
                  )
                ) : null}
                {selectedTab === 'watchlists' ? (
                  data.watchlists ? (
                    <WatchlistManager
                      assets={assets}
                      onChange={reload}
                      onError={setActionError}
                      onSuccess={setActionMessage}
                      request={request}
                      watchlists={data.watchlists}
                    />
                  ) : (
                    <p className="account-state">
                      Watchlists are currently unavailable.
                    </p>
                  )
                ) : null}
                {selectedTab === 'preferences' ? (
                  <PreferenceManager
                    onError={setActionError}
                    onSaved={(preferences) => {
                      setData((current) => ({ ...current, preferences }));
                      onThemeChange(preferences.theme);
                      setActionMessage('Preferences saved.');
                    }}
                    preferences={data.preferences}
                    request={request}
                  />
                ) : null}
                {selectedTab === 'alerts' ? (
                  data.alerts ? (
                    <AlertManager
                      alerts={data.alerts}
                      assets={assets}
                      onChange={reload}
                      onError={setActionError}
                      onSuccess={setActionMessage}
                      request={request}
                    />
                  ) : (
                    <p className="account-state">
                      Alert rules are currently unavailable.
                    </p>
                  )
                ) : null}
              </div>
            </>
          )}
        </div>
      )}
    </section>
  );
}

function ProfileSummary({ profile }: { readonly profile: UserProfile }) {
  return (
    <section aria-labelledby="profile-title" className="account-section">
      <h3 id="profile-title">Account profile</h3>
      <dl className="account-profile-list">
        <div>
          <dt>Email</dt>
          <dd>{profile.email}</dd>
        </div>
        <div>
          <dt>Created</dt>
          <dd>{formatAccountTime(profile.created_at)}</dd>
        </div>
      </dl>
      <p className="account-caution">
        Email verification is not implemented in this demo.
      </p>
    </section>
  );
}

function SessionManager({
  page,
  onChange,
  onError,
  onSuccess,
  request,
}: {
  readonly page: UserSessionPage;
  readonly onChange: () => void;
  readonly onError: (message: string | null) => void;
  readonly onSuccess: (message: string | null) => void;
  readonly request: ReturnType<typeof useAuth>['request'];
}) {
  const [additionalSessions, setAdditionalSessions] = useState<{
    readonly pageKey: string;
    readonly sessions: readonly UserSessionPage['sessions'][number][];
    readonly hasMore: boolean;
    readonly nextOffset: number;
  } | null>(null);
  const [loadingMore, setLoadingMore] = useState(false);
  const pageKey = `${page.offset}:${page.sessions.map((session) => session.session_id).join(',')}`;
  const currentAdditional =
    additionalSessions?.pageKey === pageKey ? additionalSessions : null;
  const sessions = [...page.sessions, ...(currentAdditional?.sessions ?? [])];
  const hasMore = currentAdditional?.hasMore ?? page.has_more;
  const nextOffset = currentAdditional?.nextOffset ?? page.offset + page.limit;

  async function loadMore() {
    setLoadingMore(true);
    onError(null);
    try {
      const next = await listMySessions(request, nextOffset);
      setAdditionalSessions((current) => ({
        pageKey,
        sessions: [
          ...(current?.pageKey === pageKey ? current.sessions : []),
          ...next.sessions,
        ],
        hasMore: next.has_more,
        nextOffset: next.offset + next.limit,
      }));
    } catch (requestError) {
      onError(accountErrorMessage(requestError));
    } finally {
      setLoadingMore(false);
    }
  }

  return (
    <section aria-labelledby="sessions-title" className="account-section">
      <div className="account-section-heading">
        <h3 id="sessions-title">Active sessions</h3>
        <span>{sessions.length} shown</span>
      </div>
      <p className="account-caution">
        Session records show lifecycle timestamps only; this API does not
        collect device names or user-agent details.
      </p>
      {sessions.length === 0 ? (
        <p className="account-state">No active sessions.</p>
      ) : (
        <ul className="session-list">
          {sessions.map((session) => (
            <li key={session.session_id}>
              <div>
                <strong>
                  {session.current ? 'This browser session' : 'Other session'}
                </strong>
                <span>Created {formatAccountTime(session.created_at)}</span>
                <span>Last used {formatAccountTime(session.last_used_at)}</span>
                <span>Expires {formatAccountTime(session.expires_at)}</span>
              </div>
              {session.current ? (
                <span className="current-session-label">
                  Current · use Sign out above
                </span>
              ) : (
                <button
                  className="danger-button"
                  onClick={() => {
                    if (window.confirm('Revoke this session?')) {
                      void runAccountActionWithCallbacks(
                        () => revokeMySession(request, session.session_id),
                        'Session revoked.',
                        onChange,
                        onError,
                        onSuccess,
                      );
                    }
                  }}
                  type="button"
                >
                  Revoke session
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
      {hasMore ? (
        <button
          className="secondary-button"
          disabled={loadingMore}
          onClick={() => void loadMore()}
          type="button"
        >
          {loadingMore ? 'Loading…' : 'Load more sessions'}
        </button>
      ) : null}
    </section>
  );
}

function WatchlistManager({
  assets,
  onChange,
  onError,
  onSuccess,
  request,
  watchlists,
}: {
  readonly assets: readonly MarketAsset[];
  readonly onChange: () => void;
  readonly onError: (message: string | null) => void;
  readonly onSuccess: (message: string | null) => void;
  readonly request: ReturnType<typeof useAuth>['request'];
  readonly watchlists: readonly Watchlist[];
}) {
  const [name, setName] = useState('');

  return (
    <section aria-labelledby="watchlists-title" className="account-section">
      <div className="account-section-heading">
        <h3 id="watchlists-title">Watchlists</h3>
        <span>{watchlists.length}/20</span>
      </div>
      <form
        className="account-inline-form"
        onSubmit={(event) => {
          event.preventDefault();
          void runAccountActionWithCallbacks(
            () => createWatchlist(request, name),
            'Watchlist created.',
            () => {
              setName('');
              onChange();
            },
            onError,
            onSuccess,
          );
        }}
      >
        <label>
          New watchlist
          <input
            maxLength={64}
            onChange={(event) => setName(event.currentTarget.value)}
            required
            value={name}
          />
        </label>
        <button className="secondary-button" type="submit">
          Create
        </button>
      </form>
      {watchlists.length === 0 ? (
        <p className="account-state">No watchlists yet.</p>
      ) : (
        <div className="watchlist-grid">
          {watchlists.map((watchlist) => (
            <article className="watchlist-card" key={watchlist.id}>
              <header>
                <h4>{watchlist.name}</h4>
                <span>{watchlist.items.length}/100 assets</span>
              </header>
              <form
                className="account-inline-form"
                onSubmit={(event) => {
                  event.preventDefault();
                  const formData = new FormData(event.currentTarget);
                  const nextName = String(formData.get('name') ?? '');
                  void runAccountActionWithCallbacks(
                    () => renameWatchlist(request, watchlist.id, nextName),
                    'Watchlist renamed.',
                    onChange,
                    onError,
                    onSuccess,
                  );
                }}
              >
                <label>
                  Rename
                  <input
                    defaultValue={watchlist.name}
                    maxLength={64}
                    name="name"
                    required
                  />
                </label>
                <button className="text-button" type="submit">
                  Save
                </button>
              </form>
              {watchlist.items.length ? (
                <ol className="watchlist-items">
                  {watchlist.items.map((item, index) => {
                    const asset = assets.find(
                      (candidate) => candidate.id === item.asset_id,
                    );
                    return (
                      <li key={item.asset_id}>
                        <a href={`#asset/${item.asset_id}`}>
                          {asset
                            ? `${asset.name} (${asset.symbol})`
                            : item.asset_id}
                        </a>
                        <button
                          aria-label={`Remove ${asset?.name ?? item.asset_id} from ${watchlist.name}`}
                          className="text-button"
                          onClick={() => {
                            void runAccountActionWithCallbacks(
                              () =>
                                removeWatchlistAsset(
                                  request,
                                  watchlist.id,
                                  item.asset_id,
                                ),
                              'Asset removed from watchlist.',
                              onChange,
                              onError,
                              onSuccess,
                            );
                          }}
                          type="button"
                        >
                          Remove
                        </button>
                        <button
                          aria-label={`Move ${asset?.name ?? item.asset_id} up in ${watchlist.name}`}
                          className="text-button"
                          disabled={index === 0}
                          onClick={() => {
                            const reordered = [
                              ...watchlist.items.map(
                                (current) => current.asset_id,
                              ),
                            ];
                            [reordered[index - 1], reordered[index]] = [
                              reordered[index],
                              reordered[index - 1],
                            ];
                            void runAccountActionWithCallbacks(
                              () =>
                                reorderWatchlistItems(
                                  request,
                                  watchlist.id,
                                  reordered,
                                ),
                              'Watchlist order saved.',
                              onChange,
                              onError,
                              onSuccess,
                            );
                          }}
                          type="button"
                        >
                          Move up
                        </button>
                        <button
                          aria-label={`Move ${asset?.name ?? item.asset_id} down in ${watchlist.name}`}
                          className="text-button"
                          disabled={index === watchlist.items.length - 1}
                          onClick={() => {
                            const reordered = [
                              ...watchlist.items.map(
                                (current) => current.asset_id,
                              ),
                            ];
                            [reordered[index], reordered[index + 1]] = [
                              reordered[index + 1],
                              reordered[index],
                            ];
                            void runAccountActionWithCallbacks(
                              () =>
                                reorderWatchlistItems(
                                  request,
                                  watchlist.id,
                                  reordered,
                                ),
                              'Watchlist order saved.',
                              onChange,
                              onError,
                              onSuccess,
                            );
                          }}
                          type="button"
                        >
                          Move down
                        </button>
                      </li>
                    );
                  })}
                </ol>
              ) : (
                <p className="account-state">No assets in this list.</p>
              )}
              {watchlist.items.length < 100 && assets.length ? (
                <form
                  className="account-inline-form"
                  onSubmit={(event) => {
                    event.preventDefault();
                    const formData = new FormData(event.currentTarget);
                    const assetId = String(formData.get('asset_id') ?? '');
                    void runAccountActionWithCallbacks(
                      () => addWatchlistAsset(request, watchlist.id, assetId),
                      'Asset added to watchlist.',
                      onChange,
                      onError,
                      onSuccess,
                    );
                  }}
                >
                  <label>
                    Add asset
                    <select name="asset_id" required>
                      {assets
                        .filter(
                          (asset) =>
                            !watchlist.items.some(
                              (item) => item.asset_id === asset.id,
                            ),
                        )
                        .map((asset) => (
                          <option key={asset.id} value={asset.id}>
                            {asset.name} ({asset.symbol})
                          </option>
                        ))}
                    </select>
                  </label>
                  <button className="secondary-button" type="submit">
                    Add
                  </button>
                </form>
              ) : null}
              <button
                className="danger-button"
                onClick={() => {
                  if (
                    window.confirm(`Delete the ${watchlist.name} watchlist?`)
                  ) {
                    void runAccountActionWithCallbacks(
                      () => deleteWatchlist(request, watchlist.id),
                      'Watchlist deleted.',
                      onChange,
                      onError,
                      onSuccess,
                    );
                  }
                }}
                type="button"
              >
                Delete watchlist
              </button>
            </article>
          ))}
        </div>
      )}
    </section>
  );
}

function PreferenceManager({
  preferences,
  onError,
  onSaved,
  request,
}: {
  readonly preferences: UserPreferences | null;
  readonly onError: (message: string | null) => void;
  readonly onSaved: (preferences: UserPreferences) => void;
  readonly request: ReturnType<typeof useAuth>['request'];
}) {
  if (!preferences) {
    return (
      <section aria-labelledby="preferences-title" className="account-section">
        <h3 id="preferences-title">Preferences</h3>
        <p className="account-state">Preferences are currently unavailable.</p>
      </section>
    );
  }

  return (
    <section aria-labelledby="preferences-title" className="account-section">
      <h3 id="preferences-title">Preferences</h3>
      <form
        className="preferences-grid"
        onSubmit={(event) => {
          event.preventDefault();
          const formData = new FormData(event.currentTarget);
          const theme = String(
            formData.get('theme'),
          ) as UserPreferences['theme'];
          const compactMode = formData.get('compact_mode') === 'on';
          const notificationsEnabled =
            formData.get('notifications_enabled') === 'on';
          const notificationFrequency = String(
            formData.get('notification_frequency'),
          ) as UserPreferences['notification_frequency'];
          void updateMyPreferences(request, {
            default_quote_currency: preferences.default_quote_currency,
            theme,
            compact_mode: compactMode,
            notifications_enabled: notificationsEnabled,
            notification_frequency: notificationFrequency,
          })
            .then(onSaved)
            .catch((requestError: unknown) =>
              onError(accountErrorMessage(requestError)),
            );
        }}
      >
        <label>
          Theme
          <select defaultValue={preferences.theme} name="theme">
            <option value="system">System</option>
            <option value="light">Light</option>
            <option value="dark">Dark</option>
          </select>
        </label>
        <label>
          Quote currency
          <input disabled readOnly value={preferences.default_quote_currency} />
        </label>
        <label className="checkbox-label">
          <input
            defaultChecked={preferences.compact_mode}
            name="compact_mode"
            type="checkbox"
          />
          Compact display
        </label>
        <label className="checkbox-label">
          <input
            defaultChecked={preferences.notifications_enabled}
            name="notifications_enabled"
            type="checkbox"
          />
          Enable notification preference
        </label>
        <label>
          Notification frequency
          <select
            defaultValue={preferences.notification_frequency}
            name="notification_frequency"
          >
            <option value="immediate">Immediate</option>
            <option value="daily">Daily</option>
            <option value="never">Never</option>
          </select>
        </label>
        <button className="secondary-button" type="submit">
          Save preferences
        </button>
      </form>
      <p className="account-caution">
        Notification choices are stored preferences only; this client does not
        send notifications.
      </p>
    </section>
  );
}

function AlertManager({
  alerts,
  assets,
  onChange,
  onError,
  onSuccess,
  request,
}: {
  readonly alerts: Awaited<ReturnType<typeof listMyAlerts>> | null;
  readonly assets: readonly MarketAsset[];
  readonly onChange: () => void;
  readonly onError: (message: string | null) => void;
  readonly onSuccess: (message: string | null) => void;
  readonly request: ReturnType<typeof useAuth>['request'];
}) {
  const [histories, setHistories] = useState<Record<string, AlertTriggerPage>>(
    {},
  );
  const [historyLoading, setHistoryLoading] = useState<string | null>(null);
  const [editing, setEditing] = useState<AlertRule | null>(null);
  const createAlertKey = useRef<{
    readonly body: string;
    readonly key: string;
  } | null>(null);

  async function showHistory(alertId: string, offset = 0) {
    setHistoryLoading(alertId);
    onError(null);
    try {
      const page = await listAlertTriggerHistory(request, alertId, offset);
      setHistories((current) => ({
        ...current,
        [alertId]:
          offset === 0
            ? page
            : {
                ...page,
                triggers: [
                  ...(current[alertId]?.triggers ?? []),
                  ...page.triggers,
                ],
              },
      }));
    } catch (requestError) {
      onError(accountErrorMessage(requestError));
    } finally {
      setHistoryLoading(null);
    }
  }

  if (!alerts) {
    return (
      <section aria-labelledby="alerts-title" className="account-section">
        <h3 id="alerts-title">Alert rules &amp; trigger history</h3>
        <p className="account-state">Alert rules are currently unavailable.</p>
      </section>
    );
  }

  return (
    <section aria-labelledby="alerts-title" className="account-section">
      <div className="account-section-heading">
        <h3 id="alerts-title">Alert rules &amp; trigger history</h3>
        <span>{alerts.total_count}/100 rules</span>
      </div>
      <p className="account-caution">
        The local synthetic fixture does not publish market events to the alert
        worker. Rules can be managed here, but this demo will not trigger them
        or send notifications.
      </p>
      <form
        className="alert-create-form"
        onSubmit={(event) => {
          event.preventDefault();
          const form = event.currentTarget;
          const formData = new FormData(form);
          const input = {
            asset_id: String(formData.get('asset_id') ?? ''),
            rule_type: String(formData.get('rule_type')) as AlertRuleType,
            threshold: String(formData.get('threshold') ?? ''),
            cooldown_seconds: Number(formData.get('cooldown_seconds')),
          };
          const serializedInput = JSON.stringify(input);
          const idempotencyKey =
            createAlertKey.current?.body === serializedInput
              ? createAlertKey.current.key
              : crypto.randomUUID();
          createAlertKey.current = {
            body: serializedInput,
            key: idempotencyKey,
          };
          void runAccountActionWithCallbacks(
            () => createMyAlert(request, input, idempotencyKey),
            'Alert rule created.',
            () => {
              createAlertKey.current = null;
              form.reset();
              onChange();
            },
            onError,
            onSuccess,
          );
        }}
      >
        <label>
          Asset
          <select name="asset_id" required>
            {assets.map((asset) => (
              <option key={asset.id} value={asset.id}>
                {asset.name} ({asset.symbol})
              </option>
            ))}
          </select>
        </label>
        <label>
          Condition
          <select name="rule_type">
            {alertRuleTypes.map((option) => (
              <option key={option.value} value={option.value}>
                {option.label}
              </option>
            ))}
          </select>
        </label>
        <label>
          Threshold
          <input
            inputMode="decimal"
            maxLength={128}
            name="threshold"
            pattern="(?=.*[1-9])(0|[1-9][0-9]*)(\.[0-9]+)?"
            required
            type="text"
          />
        </label>
        <label>
          Cooldown
          <select defaultValue="300" name="cooldown_seconds">
            <option value="60">1 minute</option>
            <option value="300">5 minutes</option>
            <option value="900">15 minutes</option>
            <option value="3600">1 hour</option>
          </select>
        </label>
        <button
          className="primary-button"
          type="submit"
          disabled={alerts.total_count >= 100}
        >
          Create alert rule
        </button>
      </form>
      {alerts.alerts.length === 0 ? (
        <p className="account-state">No alert rules yet.</p>
      ) : (
        <ul className="alert-list">
          {alerts.alerts.map((alert) => {
            const asset = assets.find(
              (candidate) => candidate.id === alert.asset_id,
            );
            const history = histories[alert.id];
            return (
              <li key={alert.id}>
                <div className="alert-rule-summary">
                  <strong>
                    {asset ? `${asset.name} (${asset.symbol})` : alert.asset_id}
                  </strong>
                  <span>
                    {alertTypeLabel(alert.rule_type)} {alert.threshold}
                    {alert.rule_type.startsWith('percent_') ? '%' : ' USD'}
                  </span>
                  <span>
                    Cooldown {alert.cooldown_seconds}s · revision{' '}
                    {alert.revision}
                  </span>
                </div>
                <div className="alert-actions">
                  <button
                    className="text-button"
                    onClick={() =>
                      setEditing(editing?.id === alert.id ? null : alert)
                    }
                    type="button"
                  >
                    {editing?.id === alert.id ? 'Cancel edit' : 'Edit'}
                  </button>
                  <button
                    className="danger-button"
                    onClick={() => {
                      if (window.confirm('Delete this alert rule?')) {
                        void runAccountActionWithCallbacks(
                          () => deleteMyAlert(request, alert.id),
                          'Alert rule deleted.',
                          onChange,
                          onError,
                          onSuccess,
                        );
                      }
                    }}
                    type="button"
                  >
                    Delete
                  </button>
                  <button
                    className="text-button"
                    disabled={historyLoading === alert.id}
                    onClick={() => void showHistory(alert.id)}
                    type="button"
                  >
                    {historyLoading === alert.id
                      ? 'Loading…'
                      : 'Trigger history'}
                  </button>
                </div>
                {editing?.id === alert.id ? (
                  <form
                    className="account-inline-form"
                    onSubmit={(event) => {
                      event.preventDefault();
                      const formData = new FormData(event.currentTarget);
                      void runAccountActionWithCallbacks(
                        () =>
                          updateMyAlert(request, alert.id, {
                            rule_type: String(
                              formData.get('rule_type'),
                            ) as AlertRuleType,
                            threshold: String(formData.get('threshold') ?? ''),
                            cooldown_seconds: Number(
                              formData.get('cooldown_seconds'),
                            ),
                          }),
                        'Alert rule updated.',
                        () => {
                          setEditing(null);
                          onChange();
                        },
                        onError,
                        onSuccess,
                      );
                    }}
                  >
                    <label>
                      Condition
                      <select defaultValue={alert.rule_type} name="rule_type">
                        {alertRuleTypes.map((option) => (
                          <option key={option.value} value={option.value}>
                            {option.label}
                          </option>
                        ))}
                      </select>
                    </label>
                    <label>
                      Threshold
                      <input
                        defaultValue={alert.threshold}
                        maxLength={128}
                        name="threshold"
                        pattern="(?=.*[1-9])(0|[1-9][0-9]*)(\.[0-9]+)?"
                        required
                        type="text"
                      />
                    </label>
                    <label>
                      Cooldown seconds
                      <input
                        defaultValue={alert.cooldown_seconds}
                        max="86400"
                        min="60"
                        name="cooldown_seconds"
                        required
                        type="number"
                      />
                    </label>
                    <button className="secondary-button" type="submit">
                      Save rule
                    </button>
                  </form>
                ) : null}
                {history ? (
                  <div className="trigger-history">
                    {history.triggers.length === 0 ? (
                      <p className="account-state">
                        No trigger history recorded. Local synthetic data does
                        not create trigger events.
                      </p>
                    ) : (
                      <ul>
                        {history.triggers.map((trigger) => (
                          <li key={trigger.trigger_id}>
                            <span>
                              {alertTypeLabel(trigger.rule_type)} at{' '}
                              {trigger.price} USD
                            </span>
                            <span>
                              {formatAccountTime(trigger.triggered_at)}
                            </span>
                            <span>
                              Source: {trigger.provider_id} · delivery:{' '}
                              {trigger.notification_status}
                            </span>
                          </li>
                        ))}
                      </ul>
                    )}
                    {history.has_more ? (
                      <button
                        className="text-button"
                        onClick={() =>
                          void showHistory(
                            alert.id,
                            history.offset + history.limit,
                          )
                        }
                        type="button"
                      >
                        Load more trigger history
                      </button>
                    ) : null}
                  </div>
                ) : null}
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}

async function runAccountActionWithCallbacks(
  action: () => Promise<unknown>,
  message: string,
  onSuccessAction: () => void,
  onError: (message: string | null) => void,
  onSuccess: (message: string | null) => void,
): Promise<void> {
  onError(null);
  onSuccess(null);
  try {
    await action();
    onSuccess(message);
    onSuccessAction();
  } catch (requestError) {
    onError(accountErrorMessage(requestError));
  }
}
