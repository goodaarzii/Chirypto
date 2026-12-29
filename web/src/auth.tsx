import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { AuthContext, type AuthContextValue } from './authContext';
import { AuthRequestError } from './authErrors';

interface BrowserSession {
  readonly userId: string;
  readonly email: string;
  readonly accessToken: string;
  readonly csrfToken: string;
}

interface BrowserSessionResponse {
  readonly user_id: string;
  readonly email?: string;
  readonly token_type: 'Bearer';
  readonly access_token: string;
  readonly expires_in: number;
  readonly csrf_token: string;
}

const refreshKeyStorageName = 'chirypto-refresh-idempotency-key';

function readRefreshKey(): string | null {
  try {
    const key = window.localStorage.getItem(refreshKeyStorageName);
    return key &&
      /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i.test(
        key,
      )
      ? key
      : null;
  } catch {
    return null;
  }
}

async function responseError(response: Response): Promise<AuthRequestError> {
  const body = (await response.json().catch(() => null)) as {
    error?: { code?: string };
  } | null;
  const retryAfter = response.headers.get('Retry-After');
  const retryAfterSeconds =
    retryAfter && /^\d+$/.test(retryAfter) ? Number(retryAfter) : null;
  return new AuthRequestError(
    response.status,
    body?.error?.code ?? 'REQUEST_FAILED',
    retryAfterSeconds,
  );
}

function parseSession(body: BrowserSessionResponse): BrowserSession {
  if (
    body.token_type !== 'Bearer' ||
    !body.user_id ||
    !body.access_token ||
    !body.csrf_token
  ) {
    throw new AuthRequestError(502, 'INVALID_BROWSER_SESSION_RESPONSE');
  }
  return {
    userId: body.user_id,
    email: body.email ?? '',
    accessToken: body.access_token,
    csrfToken: body.csrf_token,
  };
}

async function fetchJSON<T>(path: string, init: RequestInit): Promise<T> {
  const timeoutSignal = AbortSignal.timeout(10_000);
  const response = await fetch(path, {
    ...init,
    credentials: 'same-origin',
    signal: init.signal
      ? AbortSignal.any([init.signal, timeoutSignal])
      : timeoutSignal,
    headers: {
      Accept: 'application/json',
      ...init.headers,
    },
  });
  if (!response.ok) throw await responseError(response);
  return (await response.json()) as T;
}

async function fetchCSRFToken(): Promise<string> {
  const body = await fetchJSON<{ csrf_token: string }>(
    '/api/v1/auth/browser/csrf',
    { method: 'POST' },
  );
  if (!body.csrf_token) {
    throw new AuthRequestError(502, 'INVALID_CSRF_RESPONSE');
  }
  return body.csrf_token;
}

export function AuthProvider({ children }: { readonly children: ReactNode }) {
  const [status, setStatus] = useState<AuthContextValue['status']>('loading');
  const [session, setSession] = useState<BrowserSession | null>(null);
  const [error, setError] = useState<string | null>(null);
  const sessionRef = useRef<BrowserSession | null>(null);
  const refreshFlight = useRef<Promise<BrowserSession> | null>(null);
  const refreshKey = useRef<string | null>(readRefreshKey());

  const saveRefreshKey = useCallback((key: string | null): boolean => {
    refreshKey.current = key;
    try {
      if (key) {
        window.localStorage.setItem(refreshKeyStorageName, key);
        return window.localStorage.getItem(refreshKeyStorageName) === key;
      }
      window.localStorage.removeItem(refreshKeyStorageName);
      return true;
    } catch {
      return false;
    }
  }, []);

  const saveSession = useCallback((next: BrowserSession | null) => {
    sessionRef.current = next;
    setSession(next);
    setStatus(next ? 'authenticated' : 'anonymous');
    setError(null);
  }, []);

  const refreshOnce = useCallback((): Promise<BrowserSession> => {
    if (refreshFlight.current) return refreshFlight.current;
    const rotate = async () => {
      const idempotencyKey =
        readRefreshKey() ?? refreshKey.current ?? crypto.randomUUID();
      if (!saveRefreshKey(idempotencyKey)) {
        saveRefreshKey(null);
        throw new AuthRequestError(
          503,
          'REFRESH_IDEMPOTENCY_KEY_STORAGE_UNAVAILABLE',
        );
      }
      const csrfToken = await fetchCSRFToken();
      const response = await fetchJSON<BrowserSessionResponse>(
        '/api/v1/auth/browser/refresh',
        {
          method: 'POST',
          headers: {
            'X-CSRF-Token': csrfToken,
            'Idempotency-Key': idempotencyKey,
          },
        },
      );
      const refreshed = parseSession(response);
      saveRefreshKey(null);
      saveSession(refreshed);
      return refreshed;
    };
    const coordinated =
      'locks' in navigator
        ? navigator.locks
            .request('chirypto-browser-refresh', rotate)
            .then((session) => session)
        : rotate();
    refreshFlight.current = coordinated;
    const clearFlight = () => {
      if (refreshFlight.current === coordinated) refreshFlight.current = null;
    };
    void coordinated.then(clearFlight, clearFlight);
    return coordinated;
  }, [saveRefreshKey, saveSession]);

  const restoreSession = useCallback(
    async (signal?: AbortSignal) => {
      try {
        const restored = await refreshOnce();
        if (signal?.aborted) saveSession(null);
        else saveSession(restored);
      } catch (requestError) {
        if (signal?.aborted) return;
        if (
          requestError instanceof AuthRequestError &&
          requestError.status === 401
        ) {
          saveRefreshKey(null);
          saveSession(null);
          return;
        }
        setError('Account session could not be restored. Retry or sign in.');
        setStatus('error');
      }
    },
    [refreshOnce, saveRefreshKey, saveSession],
  );

  const retrySession = useCallback(async () => {
    setError(null);
    setStatus('loading');
    await restoreSession();
  }, [restoreSession]);

  useEffect(() => {
    const controller = new AbortController();
    queueMicrotask(() => void restoreSession(controller.signal));
    return () => controller.abort();
  }, [restoreSession]);

  const authenticate = useCallback(
    async (path: '/login' | '/register', email: string, password: string) => {
      setError(null);
      const next = await fetchJSON<BrowserSessionResponse>(
        `/api/v1/auth/browser${path}`,
        {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ email, password }),
        },
      );
      saveRefreshKey(null);
      saveSession(parseSession(next));
    },
    [saveRefreshKey, saveSession],
  );

  const signIn = useCallback(
    (email: string, password: string) =>
      authenticate('/login', email, password),
    [authenticate],
  );
  const register = useCallback(
    (email: string, password: string) =>
      authenticate('/register', email, password),
    [authenticate],
  );

  const request = useCallback(
    async <T,>(path: string, init: RequestInit = {}): Promise<T | null> => {
      const execute = async (current: BrowserSession) => {
        const headers = new Headers(init.headers);
        headers.set('Authorization', `Bearer ${current.accessToken}`);
        if (
          headers.has('X-CSRF-Token') &&
          headers.get('X-CSRF-Token') !== current.csrfToken
        ) {
          headers.set('X-CSRF-Token', current.csrfToken);
        }
        if (init.body && !headers.has('Content-Type')) {
          headers.set('Content-Type', 'application/json');
        }
        return fetch(path, {
          ...init,
          headers,
          credentials: 'same-origin',
          signal: init.signal
            ? AbortSignal.any([init.signal, AbortSignal.timeout(10_000)])
            : AbortSignal.timeout(10_000),
        });
      };

      const current = sessionRef.current;
      if (!current) throw new AuthRequestError(401, 'UNAUTHENTICATED');
      let response = await execute(current);
      if (response.status === 401) {
        let nextSession = sessionRef.current;
        if (!nextSession || nextSession.accessToken === current.accessToken) {
          try {
            nextSession = await refreshOnce();
          } catch (requestError) {
            if (
              requestError instanceof AuthRequestError &&
              requestError.status === 401
            ) {
              saveRefreshKey(null);
              saveSession(null);
            }
            throw requestError;
          }
        }
        response = await execute(nextSession);
      }
      if (!response.ok) throw await responseError(response);
      if (response.status === 204) return null;
      return (await response.json()) as T;
    },
    [refreshOnce, saveRefreshKey, saveSession],
  );

  const signOut = useCallback(async () => {
    const current = sessionRef.current;
    if (!current) {
      saveRefreshKey(null);
      saveSession(null);
      return;
    }
    await request<void>('/api/v1/auth/browser/logout', {
      method: 'POST',
      headers: { 'X-CSRF-Token': current.csrfToken },
    });
    saveRefreshKey(null);
    saveSession(null);
  }, [request, saveRefreshKey, saveSession]);

  const value: AuthContextValue = {
    status,
    userId: session?.userId ?? null,
    email: session?.email ?? null,
    error,
    signIn,
    register,
    retrySession,
    signOut,
    request,
  };

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}
