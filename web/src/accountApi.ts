export interface AuthenticatedRequest {
  <T>(path: string, init?: RequestInit): Promise<T | null>;
}

export interface WatchlistItem {
  readonly asset_id: string;
  readonly position: number;
  readonly added_at: string;
}

export interface Watchlist {
  readonly id: string;
  readonly name: string;
  readonly items: readonly WatchlistItem[];
  readonly created_at: string;
  readonly updated_at: string;
}

export interface UserPreferences {
  readonly user_id: string;
  readonly default_quote_currency: string;
  readonly theme: 'system' | 'light' | 'dark';
  readonly compact_mode: boolean;
  readonly notifications_enabled: boolean;
  readonly notification_frequency: 'immediate' | 'daily' | 'never';
  readonly updated_at: string;
}

export interface UserProfile {
  readonly user_id: string;
  readonly email: string;
  readonly created_at: string;
}

export interface UserSession {
  readonly session_id: string;
  readonly created_at: string;
  readonly last_used_at: string;
  readonly expires_at: string;
  readonly current: boolean;
}

export interface UserSessionPage {
  readonly sessions: readonly UserSession[];
  readonly limit: number;
  readonly offset: number;
  readonly has_more: boolean;
}

export type AlertRuleType =
  'price_above' | 'price_below' | 'percent_up' | 'percent_down';

export interface AlertRule {
  readonly id: string;
  readonly asset_id: string;
  readonly rule_type: AlertRuleType;
  readonly threshold: string;
  readonly quote_currency: 'USD';
  readonly cooldown_seconds: number;
  readonly revision: number;
  readonly created_at: string;
  readonly updated_at: string;
}

export interface AlertPage {
  readonly alerts: readonly AlertRule[];
  readonly total_count: number;
  readonly limit: number;
  readonly offset: number;
  readonly has_more: boolean;
}

export interface AlertTrigger {
  readonly trigger_id: string;
  readonly notification_id: string;
  readonly alert_rule_id: string;
  readonly asset_id: string;
  readonly rule_type: AlertRuleType;
  readonly rule_revision: number;
  readonly quote_currency: 'USD';
  readonly provider_id: string;
  readonly quote_event_id: string;
  readonly threshold: string;
  readonly price: string;
  readonly percent_change?: string;
  readonly reference_close?: string;
  readonly reference_close_time?: string;
  readonly reference_provider_asset_id?: string;
  readonly triggered_at: string;
  readonly detected_at: string;
  readonly notification_status:
    | 'provider_not_configured'
    | 'pending'
    | 'retrying'
    | 'delivered'
    | 'failed'
    | 'dead_letter';
  readonly notification_revision: number;
  readonly delivery_attempts: number;
  readonly last_attempt_at?: string;
  readonly last_error_code?: string;
}

export interface AlertTriggerPage {
  readonly triggers: readonly AlertTrigger[];
  readonly total_count: number;
  readonly limit: number;
  readonly offset: number;
  readonly has_more: boolean;
}

async function requestData<T>(
  request: AuthenticatedRequest,
  path: string,
  init?: RequestInit,
): Promise<T> {
  const result = await request<T>(path, init);
  if (result === null) throw new Error('The API returned no response body.');
  return result;
}

export async function listWatchlists(
  request: AuthenticatedRequest,
): Promise<readonly Watchlist[]> {
  const result = await requestData<{ watchlists: readonly Watchlist[] }>(
    request,
    '/api/v1/me/watchlists',
  );
  return result.watchlists;
}

export function getMyProfile(
  request: AuthenticatedRequest,
): Promise<UserProfile> {
  return requestData(request, '/api/v1/me/profile');
}

export function listMySessions(
  request: AuthenticatedRequest,
  offset = 0,
): Promise<UserSessionPage> {
  return requestData(request, `/api/v1/me/sessions?limit=50&offset=${offset}`);
}

export async function revokeMySession(
  request: AuthenticatedRequest,
  sessionId: string,
): Promise<void> {
  await request(`/api/v1/me/sessions/${sessionId}`, { method: 'DELETE' });
}

export function createWatchlist(
  request: AuthenticatedRequest,
  name: string,
): Promise<Watchlist> {
  return requestData(request, '/api/v1/me/watchlists', {
    method: 'POST',
    body: JSON.stringify({ name }),
  });
}

export function renameWatchlist(
  request: AuthenticatedRequest,
  watchlistId: string,
  name: string,
): Promise<Watchlist> {
  return requestData(request, `/api/v1/me/watchlists/${watchlistId}`, {
    method: 'PATCH',
    body: JSON.stringify({ name }),
  });
}

export async function deleteWatchlist(
  request: AuthenticatedRequest,
  watchlistId: string,
): Promise<void> {
  await request(`/api/v1/me/watchlists/${watchlistId}`, {
    method: 'DELETE',
  });
}

export function addWatchlistAsset(
  request: AuthenticatedRequest,
  watchlistId: string,
  assetId: string,
): Promise<WatchlistItem> {
  return requestData(request, `/api/v1/me/watchlists/${watchlistId}/items`, {
    method: 'POST',
    body: JSON.stringify({ asset_id: assetId }),
  });
}

export async function removeWatchlistAsset(
  request: AuthenticatedRequest,
  watchlistId: string,
  assetId: string,
): Promise<void> {
  await request<null>(`/api/v1/me/watchlists/${watchlistId}/items/${assetId}`, {
    method: 'DELETE',
  });
}

export function reorderWatchlistItems(
  request: AuthenticatedRequest,
  watchlistId: string,
  assetIds: readonly string[],
): Promise<{ readonly items: readonly WatchlistItem[] }> {
  return requestData(
    request,
    `/api/v1/me/watchlists/${watchlistId}/items/order`,
    {
      method: 'PUT',
      body: JSON.stringify({ asset_ids: assetIds }),
    },
  );
}

export function getMyPreferences(
  request: AuthenticatedRequest,
): Promise<UserPreferences> {
  return requestData(request, '/api/v1/me/preferences');
}

export function updateMyPreferences(
  request: AuthenticatedRequest,
  preferences: Omit<UserPreferences, 'user_id' | 'updated_at'>,
): Promise<UserPreferences> {
  return requestData(request, '/api/v1/me/preferences', {
    method: 'PUT',
    body: JSON.stringify(preferences),
  });
}

export function listMyAlerts(
  request: AuthenticatedRequest,
): Promise<AlertPage> {
  return requestData(request, '/api/v1/me/alerts?limit=100&offset=0');
}

export function createMyAlert(
  request: AuthenticatedRequest,
  input: {
    readonly asset_id: string;
    readonly rule_type: AlertRuleType;
    readonly threshold: string;
    readonly cooldown_seconds: number;
  },
  idempotencyKey: string,
): Promise<AlertRule> {
  return requestData(request, '/api/v1/me/alerts', {
    method: 'POST',
    headers: { 'Idempotency-Key': idempotencyKey },
    body: JSON.stringify(input),
  });
}

export function updateMyAlert(
  request: AuthenticatedRequest,
  alertId: string,
  input: {
    readonly rule_type: AlertRuleType;
    readonly threshold: string;
    readonly cooldown_seconds: number;
  },
): Promise<AlertRule> {
  return requestData(request, `/api/v1/me/alerts/${alertId}`, {
    method: 'PATCH',
    body: JSON.stringify(input),
  });
}

export async function deleteMyAlert(
  request: AuthenticatedRequest,
  alertId: string,
): Promise<void> {
  await request(`/api/v1/me/alerts/${alertId}`, {
    method: 'DELETE',
  });
}

export function listAlertTriggerHistory(
  request: AuthenticatedRequest,
  alertId: string,
  offset = 0,
): Promise<AlertTriggerPage> {
  return requestData(
    request,
    `/api/v1/me/alerts/${alertId}/triggers?limit=100&offset=${offset}`,
  );
}
