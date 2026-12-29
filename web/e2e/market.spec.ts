import { expect, test } from '@playwright/test';
import type { Page } from '@playwright/test';

const assets = [
  ['00000000-0000-4000-8000-000000000001', 'Avalanche', 'AVAX', '0.500000'],
  ['00000000-0000-4000-8000-000000000002', 'Polkadot', 'DOT', '0.100000'],
  ['00000000-0000-4000-8000-000000000003', 'Ethereum', 'ETH', '0.600000'],
  ['00000000-0000-4000-8000-000000000004', 'Solana', 'SOL', '0.700000'],
  ['00000000-0000-4000-8000-000000000005', 'Dogecoin', 'DOGE', '0.800000'],
  ['00000000-0000-4000-8000-000000000006', 'Cardano', 'ADA', '0.200000'],
  ['00000000-0000-4000-8000-000000000007', 'Chainlink', 'LINK', '0.300000'],
  ['00000000-0000-4000-8000-000000000008', 'Litecoin', 'LTC', '0.400000'],
  ['00000000-0000-4000-8000-000000000009', 'Uniswap', 'UNI', '-0.500000'],
  ['00000000-0000-4000-8000-000000000010', 'XRP', 'XRP', '0.000000'],
] as const;

const chainlinkId = assets[6][0];
const syntheticProviderId = 'demo.seed.v1';
const browserRefreshCookieName = '__Host-chirypto_refresh';

function utcDateDaysAgo(days: number): string {
  const date = new Date();
  date.setUTCHours(0, 0, 0, 0);
  date.setUTCDate(date.getUTCDate() - days);
  return date.toISOString().slice(0, 10);
}

function makeMover(
  [id, name, symbol]: (typeof assets)[number],
  change: string,
) {
  return {
    asset: { id, name, symbol, asset_type: 'crypto' },
    quote_currency: 'USD',
    window: '1d',
    latest_close: symbol === 'LINK' ? '18.12' : '100.00',
    comparison_close: '99.00',
    percent_change: change,
    provider_id: syntheticProviderId,
    provider_asset_id: `${symbol}-USD`,
    latest_candle_close_time: new Date(Date.now() - 2_000).toISOString(),
    received_at: new Date(Date.now() - 1_000).toISOString(),
    processed_at: new Date().toISOString(),
    freshness: 'fresh',
  };
}

async function mockMarketAPI(
  page: Page,
  options: {
    readonly staleCache?: boolean;
    readonly staleQuote?: boolean;
  } = {},
) {
  await page.route('**/api/v1/auth/browser/**', async (route) => {
    await route.fulfill({
      status: 401,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'UNAUTHENTICATED' } }),
    });
  });
  await page.route('**/api/v1/market/**', async (route) => {
    const url = new URL(route.request().url());
    const pathname = url.pathname;
    if (pathname === '/api/v1/market/assets') {
      await route.fulfill({
        json: {
          assets: assets.map(([id, name, symbol]) => ({
            id,
            name,
            symbol,
            asset_type: 'crypto',
          })),
          total_count: assets.length,
          limit: 100,
          offset: 0,
          is_stale_cache: options.staleCache ?? false,
        },
      });
      return;
    }
    if (pathname === '/api/v1/market/overview') {
      await route.fulfill({
        json: {
          quote_currency: 'USD',
          canonical_asset_count: assets.length,
          quoted_asset_count: assets.length - 1,
          fresh_quote_count: assets.length - 1,
          delayed_quote_count: 0,
          stale_quote_count: options.staleQuote ? 1 : 0,
          unquoted_asset_count: 1,
          is_stale_cache: options.staleCache ?? false,
        },
      });
      return;
    }
    if (pathname === '/api/v1/market/movers') {
      const direction = url.searchParams.get('direction');
      const movers = assets
        .filter(([, , , change]) =>
          direction === 'gainers' ? Number(change) > 0 : Number(change) < 0,
        )
        .map((asset, index) => {
          const mover = makeMover(asset, asset[3]);
          return options.staleQuote && direction === 'gainers' && index === 0
            ? { ...mover, freshness: 'stale' as const }
            : mover;
        });
      await route.fulfill({
        json: {
          movers,
          total_count: movers.length,
          limit: 100,
          offset: 0,
          is_stale_cache: options.staleCache ?? false,
        },
      });
      return;
    }

    const detailMatch = pathname.match(/^\/api\/v1\/market\/assets\/([^/]+)$/);
    const detailAsset = detailMatch
      ? assets.find(([id]) => id === detailMatch[1])
      : undefined;
    if (detailMatch && detailAsset) {
      await route.fulfill({
        json: {
          asset: {
            id: detailAsset[0],
            name: detailAsset[1],
            symbol: detailAsset[2],
            asset_type: 'crypto',
          },
          is_stale_cache: false,
        },
      });
      return;
    }

    const quoteMatch = pathname.match(
      /^\/api\/v1\/market\/assets\/([^/]+)\/quote$/,
    );
    const quoteAsset = quoteMatch
      ? assets.find(([id]) => id === quoteMatch[1])
      : undefined;
    if (quoteMatch && quoteAsset && quoteAsset[3] !== '0.00') {
      await route.fulfill({
        json: {
          quote: {
            asset_id: quoteAsset[0],
            quote_currency: 'USD',
            price: quoteAsset[2] === 'LINK' ? '18.12' : '100.00',
            provider_id: syntheticProviderId,
            event_time: new Date().toISOString(),
            received_at: new Date(Date.now() + 1_000).toISOString(),
            processed_at: new Date(Date.now() + 2_000).toISOString(),
            freshness: 'fresh',
          },
          is_stale_cache: false,
        },
      });
      return;
    }
    if (quoteMatch) {
      await route.fulfill({
        status: 404,
        contentType: 'application/json',
        body: JSON.stringify({ error: { code: 'NOT_FOUND' } }),
      });
      return;
    }

    if (pathname.endsWith('/candles')) {
      const assetId = pathname.split('/').at(-2);
      const sampleDates =
        assetId === chainlinkId
          ? [
              [utcDateDaysAgo(6), '17.82'],
              [utcDateDaysAgo(5), '17.95'],
              [utcDateDaysAgo(4), '18.00'],
              [utcDateDaysAgo(2), '18.05'],
              [utcDateDaysAgo(1), '18.08'],
              [utcDateDaysAgo(0), '18.12'],
            ]
          : [
              ['2026-03-01', '99.00'],
              ['2026-03-02', '100.00'],
            ];
      const symbol = assets.find(([id]) => id === assetId)?.[2] ?? 'UNKNOWN';
      const candles = sampleDates.map(([date, close]) => ({
        asset_id: assetId,
        quote_currency: 'USD',
        interval: '1d',
        close,
        open_time: `${date}T00:00:00Z`,
        close_time: `${date}T23:59:59Z`,
        provider_id: syntheticProviderId,
        provider_asset_id: `${symbol}-USD`,
        received_at: `${date}T23:59:59Z`,
        processed_at: `${date}T23:59:59Z`,
        freshness: 'fresh',
      }));
      await route.fulfill({
        json: {
          candles,
          total_count: candles.length,
          limit: 100,
          offset: 0,
          is_stale_cache: false,
        },
      });
      return;
    }

    await route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'NOT_FOUND' } }),
    });
  });
}

async function mockBrowserAccount(
  page: Page,
  options: {
    readonly realtimeEvents?: string[];
    readonly disconnectAfterFirstSubscribe?: boolean;
    readonly ignoreFirstSubscribeAcknowledgement?: boolean;
    readonly csrfBootstraps?: string[];
    readonly refreshKeys?: string[];
    readonly unavailableRefreshAttempts?: number;
  } = {},
) {
  const accessToken = 'access-token-for-browser-test-only';
  const refreshCookie =
    '__Host-chirypto_refresh=refresh-token-for-browser-test-only; Path=/; HttpOnly; Secure; SameSite=Lax';
  const userId = '00000000-0000-4000-8000-000000000101';
  const watchlistId = '00000000-0000-4000-8000-000000000201';
  let watchlists: Array<{
    id: string;
    name: string;
    items: Array<{ asset_id: string; position: number; added_at: string }>;
    created_at: string;
    updated_at: string;
  }> = [];
  let preferences = {
    user_id: userId,
    default_quote_currency: 'USD',
    theme: 'system',
    compact_mode: false,
    notifications_enabled: false,
    notification_frequency: 'immediate',
    updated_at: '2026-03-08T00:00:00Z',
  };
  let alerts: Array<Record<string, unknown>> = [];
  let sessions = [
    {
      session_id: '00000000-0000-4000-8000-000000000401',
      created_at: new Date(Date.now() - 24 * 60 * 60 * 1000).toISOString(),
      last_used_at: new Date().toISOString(),
      expires_at: new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString(),
      current: true,
    },
    {
      session_id: '00000000-0000-4000-8000-000000000402',
      created_at: new Date(Date.now() - 48 * 60 * 60 * 1000).toISOString(),
      last_used_at: new Date(Date.now() - 12 * 60 * 60 * 1000).toISOString(),
      expires_at: new Date(Date.now() + 12 * 60 * 60 * 1000).toISOString(),
      current: false,
    },
  ];
  let refreshCount = 0;
  let subscribeCount = 0;

  await page.route('**/api/v1/auth/browser/**', async (route) => {
    const path = new URL(route.request().url()).pathname;
    if (
      path === '/api/v1/auth/browser/login' ||
      path === '/api/v1/auth/browser/register'
    ) {
      await route.fulfill({
        status: path.endsWith('/register') ? 201 : 200,
        headers: { 'Set-Cookie': refreshCookie },
        json: {
          user_id: userId,
          email: 'person@example.test',
          token_type: 'Bearer',
          access_token: accessToken,
          expires_in: 900,
          csrf_token: 'csrf-token-for-browser-test-only',
        },
      });
      return;
    }
    if (path === '/api/v1/auth/browser/logout') {
      await route.fulfill({
        status: 204,
        headers: {
          'Set-Cookie': `${refreshCookie.split('=')[0]}=; Path=/; Max-Age=0; HttpOnly; Secure; SameSite=Lax`,
        },
      });
      return;
    }
    const cookie = route.request().headers().cookie ?? '';
    if (
      path === '/api/v1/auth/browser/csrf' &&
      cookie.includes(browserRefreshCookieName)
    ) {
      options.csrfBootstraps?.push('csrf');
      await route.fulfill({ json: { csrf_token: 'csrf-token-after-reload' } });
      return;
    }
    if (
      path === '/api/v1/auth/browser/refresh' &&
      cookie.includes(browserRefreshCookieName)
    ) {
      const idempotencyKey = route.request().headers()['idempotency-key'] ?? '';
      if (
        !/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i.test(
          idempotencyKey,
        )
      ) {
        await route.fulfill({
          status: 400,
          contentType: 'application/json',
          body: JSON.stringify({ error: { code: 'INVALID_IDEMPOTENCY_KEY' } }),
        });
        return;
      }
      options.refreshKeys?.push(idempotencyKey);
      refreshCount += 1;
      if (refreshCount <= (options.unavailableRefreshAttempts ?? 0)) {
        await route.fulfill({
          status: 503,
          contentType: 'application/json',
          body: JSON.stringify({ error: { code: 'TEMPORARILY_UNAVAILABLE' } }),
        });
        return;
      }
      await route.fulfill({
        headers: { 'Set-Cookie': refreshCookie },
        json: {
          user_id: userId,
          email: 'person@example.test',
          token_type: 'Bearer',
          access_token: `access-token-after-refresh-${refreshCount}`,
          expires_in: 900,
          csrf_token: 'csrf-token-after-refresh',
        },
      });
      return;
    }
    await route.fulfill({
      status: 401,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'UNAUTHENTICATED' } }),
    });
  });

  await page.routeWebSocket(/^ws:\/\/127\.0\.0\.1:4173\/ws$/, (webSocket) => {
    webSocket.onMessage((payload) => {
      if (typeof payload !== 'string') return;
      let message: { type?: string; request_id?: string };
      try {
        message = JSON.parse(payload) as { type?: string; request_id?: string };
      } catch {
        return;
      }
      if (message.type !== 'subscribe' || !message.request_id) return;
      subscribeCount += 1;
      options.realtimeEvents?.push('subscribe');
      if (options.ignoreFirstSubscribeAcknowledgement && subscribeCount === 1) {
        return;
      }
      webSocket.send(
        JSON.stringify({
          type: 'subscribed',
          request_id: message.request_id,
          subscription_id: 'subscription-test',
          asset_ids: assets.map(([id]) => id),
          quote_currency: 'USD',
        }),
      );
      webSocket.send(
        JSON.stringify({
          type: 'quote_update',
          asset_id: assets[0][0],
          quote_currency: 'USD',
          price: '101.75',
          provider_id: syntheticProviderId,
          event_time: new Date(Date.now() + 10_000).toISOString(),
          received_at: new Date(Date.now() + 11_000).toISOString(),
          processed_at: new Date(Date.now() + 12_000).toISOString(),
          is_stale: false,
        }),
      );
      if (options.disconnectAfterFirstSubscribe && subscribeCount === 1) {
        webSocket.close({ code: 1012, reason: 'simulated gateway restart' });
      }
    });
  });

  await page.route('**/api/v1/me/**', async (route) => {
    const request = route.request();
    const method = request.method();
    const path = new URL(request.url()).pathname;
    if (path === '/api/v1/me/realtime/ticket' && method === 'POST') {
      options.realtimeEvents?.push('ticket');
      await route.fulfill({
        json: {
          ticket: 'one-time-test-ticket',
          expires_at: '2027-01-01T00:00:00Z',
        },
      });
      return;
    }
    if (path === '/api/v1/me/profile' && method === 'GET') {
      await route.fulfill({
        json: {
          user_id: userId,
          email: 'person@example.test',
          created_at: '2026-03-08T00:00:00Z',
        },
      });
      return;
    }
    if (path === '/api/v1/me/sessions' && method === 'GET') {
      const offset = Number(
        new URL(request.url()).searchParams.get('offset') ?? '0',
      );
      await route.fulfill({
        json: {
          sessions: sessions.slice(offset, offset + 50),
          limit: 50,
          offset,
          has_more: offset + 50 < sessions.length,
        },
      });
      return;
    }
    if (path.startsWith('/api/v1/me/sessions/') && method === 'DELETE') {
      const sessionId = path.split('/').at(-1);
      sessions = sessions.filter((session) => session.session_id !== sessionId);
      await route.fulfill({ status: 204 });
      return;
    }
    if (path === '/api/v1/me/watchlists' && method === 'GET') {
      await route.fulfill({ json: { watchlists } });
      return;
    }
    if (path === '/api/v1/me/watchlists' && method === 'POST') {
      const body = route.request().postDataJSON() as { name: string };
      watchlists = [
        {
          id: watchlistId,
          name: body.name,
          items: [],
          created_at: '2026-03-08T00:00:00Z',
          updated_at: '2026-03-08T00:00:00Z',
        },
      ];
      await route.fulfill({ status: 201, json: watchlists[0] });
      return;
    }
    if (path === `/api/v1/me/watchlists/${watchlistId}` && method === 'PATCH') {
      const body = route.request().postDataJSON() as { name: string };
      watchlists = watchlists.map((watchlist) => ({
        ...watchlist,
        name: body.name,
      }));
      await route.fulfill({ json: watchlists[0] });
      return;
    }
    if (
      path === `/api/v1/me/watchlists/${watchlistId}/items` &&
      method === 'POST'
    ) {
      const body = route.request().postDataJSON() as { asset_id: string };
      const item = {
        asset_id: body.asset_id,
        position: 0,
        added_at: '2026-03-08T00:00:00Z',
      };
      watchlists = watchlists.map((watchlist) => ({
        ...watchlist,
        items: [item],
      }));
      await route.fulfill({ status: 201, json: item });
      return;
    }
    if (path === '/api/v1/me/preferences' && method === 'GET') {
      await route.fulfill({ json: preferences });
      return;
    }
    if (path === '/api/v1/me/preferences' && method === 'PUT') {
      const body = route.request().postDataJSON() as Omit<
        typeof preferences,
        'user_id' | 'updated_at'
      >;
      preferences = {
        ...preferences,
        ...body,
        updated_at: '2026-03-08T00:01:00Z',
      };
      await route.fulfill({ json: preferences });
      return;
    }
    if (path === '/api/v1/me/alerts' && method === 'GET') {
      await route.fulfill({
        json: {
          alerts,
          total_count: alerts.length,
          limit: 100,
          offset: 0,
          has_more: false,
        },
      });
      return;
    }
    if (path === '/api/v1/me/alerts' && method === 'POST') {
      const body = route.request().postDataJSON() as Record<string, unknown>;
      const alert = {
        id: '00000000-0000-4000-8000-000000000301',
        ...body,
        quote_currency: 'USD',
        revision: 1,
        created_at: '2026-03-08T00:00:00Z',
        updated_at: '2026-03-08T00:00:00Z',
      };
      alerts = [alert];
      await route.fulfill({ status: 201, json: alert });
      return;
    }
    if (path.startsWith('/api/v1/me/alerts/') && method === 'PATCH') {
      const alertId = path.split('/').at(-1);
      const body = route.request().postDataJSON() as Record<string, unknown>;
      alerts = alerts.map((alert) =>
        alert.id === alertId
          ? {
              ...alert,
              ...body,
              revision: Number(alert.revision) + 1,
              updated_at: '2026-03-08T00:01:00Z',
            }
          : alert,
      );
      const updatedAlert = alerts.find((alert) => alert.id === alertId);
      if (!updatedAlert) {
        await route.fulfill({
          status: 404,
          contentType: 'application/json',
          body: JSON.stringify({ error: { code: 'NOT_FOUND' } }),
        });
        return;
      }
      await route.fulfill({ json: updatedAlert });
      return;
    }
    if (path.startsWith('/api/v1/me/alerts/') && method === 'DELETE') {
      const alertId = path.split('/').at(-1);
      alerts = alerts.filter((alert) => alert.id !== alertId);
      await route.fulfill({ status: 204 });
      return;
    }
    if (path.endsWith('/triggers') && method === 'GET') {
      await route.fulfill({
        json: {
          triggers: [],
          total_count: 0,
          limit: 100,
          offset: 0,
          has_more: false,
        },
      });
      return;
    }
    await route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'NOT_FOUND' } }),
    });
  });
  return () => refreshCount;
}

test.beforeEach(async ({ page }) => {
  await mockMarketAPI(page);
});

test('does not rotate a browser session when the refresh retry key cannot be stored', async ({
  page,
}) => {
  let csrfBootstrapCount = 0;
  let refreshCount = 0;
  await page.addInitScript(() => {
    const originalSetItem = Storage.prototype.setItem;
    Storage.prototype.setItem = function (key, value) {
      if (key === 'chirypto-refresh-idempotency-key') {
        throw new DOMException('Storage is unavailable', 'QuotaExceededError');
      }
      originalSetItem.call(this, key, value);
    };
  });
  await page.route('**/api/v1/auth/browser/csrf', async (route) => {
    csrfBootstrapCount += 1;
    await route.fulfill({
      json: { csrf_token: 'csrf-token-for-browser-test-only' },
    });
  });
  await page.route('**/api/v1/auth/browser/refresh', async (route) => {
    refreshCount += 1;
    await route.fulfill({
      json: {
        user_id: '00000000-0000-4000-8000-000000000101',
        email: 'person@example.test',
        token_type: 'Bearer',
        access_token: 'access-token-for-browser-test-only',
        expires_in: 900,
        csrf_token: 'csrf-token-for-browser-test-only',
      },
    });
  });

  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await expect(page.getByRole('alert')).toContainText(
    'Account session could not be restored',
  );
  expect(csrfBootstrapCount).toBe(0);
  expect(refreshCount).toBe(0);
});

test('clears an expired browser session and returns to sign-in', async ({
  page,
}) => {
  let csrfBootstrapCount = 0;
  let refreshCount = 0;
  await page.addInitScript(() => {
    window.localStorage.setItem(
      'chirypto-refresh-idempotency-key',
      '00000000-0000-4000-8000-000000000301',
    );
  });
  await page.route('**/api/v1/auth/browser/csrf', async (route) => {
    csrfBootstrapCount += 1;
    await route.fulfill({
      json: { csrf_token: 'csrf-token-for-browser-test-only' },
    });
  });
  await page.route('**/api/v1/auth/browser/refresh', async (route) => {
    refreshCount += 1;
    expect(route.request().headers()['idempotency-key']).toBe(
      '00000000-0000-4000-8000-000000000301',
    );
    await route.fulfill({
      status: 401,
      contentType: 'application/json',
      body: JSON.stringify({ error: { code: 'UNAUTHENTICATED' } }),
    });
  });

  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await expect(page.getByLabel('Email')).toBeVisible();
  await expect(
    page.getByRole('button', { name: 'Sign in', exact: true }).last(),
  ).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
  await expect
    .poll(() =>
      page.evaluate(() =>
        window.localStorage.getItem('chirypto-refresh-idempotency-key'),
      ),
    )
    .toBeNull();
  expect(csrfBootstrapCount).toBe(1);
  expect(refreshCount).toBe(1);
});

test('retries browser session restoration after a temporary refresh failure', async ({
  page,
}) => {
  const refreshKeys: string[] = [];
  const csrfBootstraps: string[] = [];
  await mockMarketAPI(page);
  await mockBrowserAccount(page, {
    csrfBootstraps,
    refreshKeys,
    unavailableRefreshAttempts: 1,
  });

  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.getByLabel('Email').fill('person@example.test');
  await page.getByLabel('Password').fill('a sufficiently long password');
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .last()
    .click();
  await expect(
    page.locator('.account-identity').getByText('person@example.test'),
  ).toBeVisible();
  await page.reload();
  await page.getByRole('link', { name: 'Account' }).click();
  await expect(page.getByRole('alert')).toContainText(
    'Account session could not be restored',
  );
  expect(refreshKeys).toHaveLength(1);
  expect(csrfBootstraps).toHaveLength(1);
  await expect
    .poll(() =>
      page.evaluate(() =>
        window.localStorage.getItem('chirypto-refresh-idempotency-key'),
      ),
    )
    .toBe(refreshKeys[0]);
  await page.getByRole('button', { name: 'Retry session' }).click();

  await expect(
    page.locator('.account-identity').getByText('person@example.test'),
  ).toBeVisible();
  expect(csrfBootstraps).toHaveLength(2);
  expect(refreshKeys).toHaveLength(2);
  expect(refreshKeys[1]).toBe(refreshKeys[0]);
  await expect
    .poll(() =>
      page.evaluate(() =>
        window.localStorage.getItem('chirypto-refresh-idempotency-key'),
      ),
    )
    .toBeNull();
});

test('uses browser sessions and account APIs without storing tokens in web storage', async ({
  page,
}) => {
  await mockBrowserAccount(page);
  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.getByLabel('Email').fill('person@example.test');
  await page.getByLabel('Password').fill('a sufficiently long password');
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .last()
    .click();

  await expect(
    page.locator('.account-identity').getByText('person@example.test'),
  ).toBeVisible();
  await expect(
    page.getByRole('heading', { name: 'Account profile' }),
  ).toBeVisible();
  await page.getByRole('tab', { name: 'Sessions' }).click();
  await expect(page.getByText(/This browser session/)).toBeVisible();
  await expect(page.getByText(/Created .* UTC/).first()).toBeVisible();
  page.once('dialog', (dialog) => void dialog.accept());
  await page.getByRole('button', { name: 'Revoke session' }).click();
  await expect(page.getByText('Session revoked.')).toBeVisible();
  await page.getByRole('tab', { name: 'Watchlists' }).click();
  await page.getByLabel('New watchlist').fill('Research');
  await page.getByRole('button', { name: 'Create', exact: true }).click();
  const researchCard = page
    .locator('.watchlist-card')
    .filter({ has: page.getByRole('heading', { name: 'Research' }) });
  await expect(researchCard).toBeVisible();
  await page.getByLabel('Add asset').selectOption(assets[0][0]);
  await page.getByRole('button', { name: 'Add', exact: true }).click();
  await expect(
    researchCard.getByRole('link', { name: 'Avalanche (AVAX)', exact: true }),
  ).toBeVisible();

  await page.getByRole('tab', { name: 'Preferences' }).click();
  await page
    .locator('.preferences-grid select[name="theme"]')
    .selectOption('dark');
  await page.getByRole('button', { name: 'Save preferences' }).click();
  await expect(page.getByText('Preferences saved.')).toBeVisible();
  await page.getByRole('tab', { name: 'Alerts' }).click();
  await page
    .locator('.alert-create-form select[name="asset_id"]')
    .selectOption(assets[0][0]);
  await page
    .locator('.alert-create-form select[name="rule_type"]')
    .selectOption('price_above');
  await page.locator('.alert-create-form input[name="threshold"]').fill('150');
  await page.getByRole('button', { name: 'Create alert rule' }).click();
  await expect(page.getByText(/Price rises above 150 USD/)).toBeVisible();
  await page.getByRole('button', { name: 'Trigger history' }).click();
  await expect(page.getByText(/No trigger history recorded/)).toBeVisible();

  await page.getByRole('link', { name: 'Markets', exact: true }).click();
  await expect(page.locator('.live-connection')).toContainText('connected');
  await expect(
    page.getByRole('link', { name: /Avalanche \(AVAX\).*\$101\.75/ }),
  ).toBeVisible();
  await page.getByRole('link', { name: 'Account' }).click();

  const persistedValues = await page.evaluate(() =>
    JSON.stringify({
      local: Object.values(window.localStorage),
      session: Object.values(window.sessionStorage),
    }),
  );
  expect(persistedValues).not.toContain('access-token-for-browser-test-only');
  expect(persistedValues).not.toContain('refresh-token-for-browser-test-only');
  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(
    page.getByRole('button', { name: 'Create account' }),
  ).toBeVisible();
});

test('updates and deletes an alert rule', async ({ page }) => {
  await mockBrowserAccount(page);
  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.getByLabel('Email').fill('person@example.test');
  await page.getByLabel('Password').fill('a sufficiently long password');
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .last()
    .click();

  await page.getByRole('tab', { name: 'Alerts' }).click();
  const alertForm = page.locator('.alert-create-form');
  await alertForm.locator('select[name="asset_id"]').selectOption(assets[0][0]);
  await alertForm
    .locator('select[name="rule_type"]')
    .selectOption('price_above');
  await alertForm.locator('input[name="threshold"]').fill('150');
  await page.getByRole('button', { name: 'Create alert rule' }).click();

  const alertRule = page.locator('.alert-list li');
  await expect(alertRule).toContainText('Price rises above 150 USD');
  await alertRule.getByRole('button', { name: 'Edit' }).click();
  const editForm = alertRule.locator('form');
  await editForm
    .locator('select[name="rule_type"]')
    .selectOption('price_below');
  await editForm.locator('input[name="threshold"]').fill('175.50');
  await editForm.locator('input[name="cooldown_seconds"]').fill('900');
  await editForm.getByRole('button', { name: 'Save rule' }).click();

  await expect(alertRule).toContainText('Price falls below 175.50 USD');
  await expect(alertRule).toContainText('Cooldown 900s · revision 2');
  page.once('dialog', (dialog) => void dialog.accept());
  await alertRule.getByRole('button', { name: 'Delete' }).click();
  await expect(page.getByText('No alert rules yet.')).toBeVisible();
});

test('recovers account sections after a temporary watchlist load failure', async ({
  page,
}) => {
  let watchlistReadCount = 0;
  await mockBrowserAccount(page);
  await page.route('**/api/v1/me/watchlists', async (route) => {
    if (route.request().method() === 'GET' && watchlistReadCount++ === 0) {
      await route.fulfill({
        status: 503,
        contentType: 'application/json',
        body: JSON.stringify({ error: { code: 'SERVICE_UNAVAILABLE' } }),
      });
      return;
    }
    await route.fallback();
  });

  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.getByLabel('Email').fill('person@example.test');
  await page.getByLabel('Password').fill('a sufficiently long password');
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .last()
    .click();

  const accountContent = page.locator('.account-content');
  await expect(accountContent.getByRole('alert')).toContainText(
    'Some account sections could not be loaded.',
  );
  await expect(
    accountContent.getByRole('heading', { name: 'Account profile' }),
  ).toBeVisible();
  await accountContent.getByRole('tab', { name: 'Watchlists' }).click();
  await expect(
    accountContent.getByText('Watchlists are currently unavailable.'),
  ).toBeVisible();

  await accountContent
    .getByRole('button', { name: 'Reload account data' })
    .click();
  await expect(accountContent.getByLabel('New watchlist')).toBeVisible();
  await expect(accountContent.getByRole('alert')).toHaveCount(0);
  expect(watchlistReadCount).toBe(2);
});

test('recovers the market snapshot before reconnecting the live quote stream', async ({
  page,
}) => {
  const realtimeEvents: string[] = [];
  await mockBrowserAccount(page, {
    realtimeEvents,
    disconnectAfterFirstSubscribe: true,
  });
  let snapshotParts = new Set<string>();
  await page.route('**/api/v1/market/**', async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    const snapshotPart =
      path === '/api/v1/market/assets' || path === '/api/v1/market/overview'
        ? path
        : path === '/api/v1/market/movers'
          ? `${path}:${url.searchParams.get('direction')}`
          : null;
    await route.fallback();
    if (snapshotPart === null) return;
    snapshotParts.add(snapshotPart);
    if (snapshotParts.size === 4) {
      realtimeEvents.push('snapshot');
      snapshotParts = new Set<string>();
    }
  });

  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.getByLabel('Email').fill('person@example.test');
  await page.getByLabel('Password').fill('a sufficiently long password');
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .last()
    .click();

  await page.getByRole('link', { name: 'Markets', exact: true }).click();
  await expect(page.locator('.live-connection')).toContainText('connected');
  await expect(
    page.getByRole('link', { name: /Avalanche \(AVAX\).*\$101\.75/ }),
  ).toBeVisible();
  await expect
    .poll(() => realtimeEvents.filter((event) => event === 'subscribe').length)
    .toBe(2);
  await expect(page.locator('.live-connection')).toContainText('connected');

  const snapshotIndexes = realtimeEvents.flatMap((event, index) =>
    event === 'snapshot' ? [index] : [],
  );
  const ticketIndexes = realtimeEvents.flatMap((event, index) =>
    event === 'ticket' ? [index] : [],
  );
  const subscribeIndexes = realtimeEvents.flatMap((event, index) =>
    event === 'subscribe' ? [index] : [],
  );
  expect(snapshotIndexes).toHaveLength(2);
  expect(ticketIndexes).toHaveLength(2);
  expect(subscribeIndexes).toHaveLength(2);
  expect(snapshotIndexes[0]).toBeLessThan(ticketIndexes[0]);
  expect(ticketIndexes[0]).toBeLessThan(subscribeIndexes[0]);
  expect(subscribeIndexes[0]).toBeLessThan(snapshotIndexes[1]);
  expect(snapshotIndexes[1]).toBeLessThan(ticketIndexes[1]);
  expect(ticketIndexes[1]).toBeLessThan(subscribeIndexes[1]);
});

test('recovers when the live stream never acknowledges its subscription', async ({
  page,
}) => {
  const realtimeEvents: string[] = [];
  await mockBrowserAccount(page, {
    realtimeEvents,
    ignoreFirstSubscribeAcknowledgement: true,
  });
  let snapshotParts = new Set<string>();
  await page.route('**/api/v1/market/**', async (route) => {
    const url = new URL(route.request().url());
    const path = url.pathname;
    const snapshotPart =
      path === '/api/v1/market/assets' || path === '/api/v1/market/overview'
        ? path
        : path === '/api/v1/market/movers'
          ? `${path}:${url.searchParams.get('direction')}`
          : null;
    await route.fallback();
    if (snapshotPart === null) return;
    snapshotParts.add(snapshotPart);
    if (snapshotParts.size === 4) {
      realtimeEvents.push('snapshot');
      snapshotParts = new Set<string>();
    }
  });

  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.getByLabel('Email').fill('person@example.test');
  await page.getByLabel('Password').fill('a sufficiently long password');
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .last()
    .click();

  await page.getByRole('link', { name: 'Markets', exact: true }).click();
  await expect
    .poll(
      () => realtimeEvents.filter((event) => event === 'subscribe').length,
      {
        timeout: 15_000,
      },
    )
    .toBe(2);
  await expect(page.locator('.live-connection')).toContainText('connected');

  const snapshotIndexes = realtimeEvents.flatMap((event, index) =>
    event === 'snapshot' ? [index] : [],
  );
  const ticketIndexes = realtimeEvents.flatMap((event, index) =>
    event === 'ticket' ? [index] : [],
  );
  const subscribeIndexes = realtimeEvents.flatMap((event, index) =>
    event === 'subscribe' ? [index] : [],
  );
  expect(snapshotIndexes).toHaveLength(2);
  expect(ticketIndexes).toHaveLength(2);
  expect(subscribeIndexes).toHaveLength(2);
  expect(snapshotIndexes[0]).toBeLessThan(ticketIndexes[0]);
  expect(ticketIndexes[0]).toBeLessThan(subscribeIndexes[0]);
  expect(subscribeIndexes[0]).toBeLessThan(snapshotIndexes[1]);
  expect(snapshotIndexes[1]).toBeLessThan(ticketIndexes[1]);
  expect(ticketIndexes[1]).toBeLessThan(subscribeIndexes[1]);
});

test('restores a browser session after reload using the HttpOnly refresh cookie', async ({
  page,
}) => {
  const getRefreshCount = await mockBrowserAccount(page);
  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.getByLabel('Email').fill('person@example.test');
  await page.getByLabel('Password').fill('a sufficiently long password');
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .last()
    .click();
  await expect(
    page.locator('.account-identity').getByText('person@example.test'),
  ).toBeVisible();

  await page.reload();
  await expect(
    page.locator('.account-identity').getByText('person@example.test'),
  ).toBeVisible();
  expect(getRefreshCount()).toBe(1);
  const storageValues = await page.evaluate(() =>
    JSON.stringify({
      local: Object.values(window.localStorage),
      session: Object.values(window.sessionStorage),
    }),
  );
  expect(storageValues).not.toContain('access-token-after-refresh-1');
  expect(storageValues).not.toContain('refresh-token-for-browser-test-only');
  expect(
    await page.evaluate(() =>
      window.localStorage.getItem('chirypto-refresh-idempotency-key'),
    ),
  ).toBeNull();
});

test('shows the synthetic market overview and supports skip navigation', async ({
  page,
}) => {
  const response = await page.goto('/');
  expect(response?.headers()['x-content-type-options']).toBe('nosniff');
  expect(response?.headers()['x-frame-options']).toBe('DENY');

  await expect(
    page.getByRole('heading', { name: 'Market overview' }),
  ).toBeVisible();
  await expect(page.getByText('SYNTHETIC API DATA')).toBeVisible();
  await expect(page.getByText('Local synthetic backend')).toBeVisible();

  await page.keyboard.press('Tab');
  const skipLink = page.getByRole('link', { name: 'Skip to main content' });
  await expect(skipLink).toBeFocused();
  await skipLink.press('Enter');
  await expect(page.locator('#main-content')).toBeFocused();
});

test('opens account on its own page, separate from the market overview', async ({
  page,
}) => {
  await mockMarketAPI(page);
  await page.goto('/');

  await expect(
    page.getByRole('heading', { name: 'Daily movers' }),
  ).toBeVisible();
  await page.getByRole('link', { name: 'Account' }).click();

  await expect(page).toHaveURL(/#account$/);
  await expect(
    page.getByRole('heading', { name: 'Account', exact: true }),
  ).toBeVisible();
  await expect(page.locator('#main-content')).toBeFocused();
  await expect(page.getByRole('heading', { name: 'Daily movers' })).toHaveCount(
    0,
  );

  await page.getByRole('link', { name: 'Markets', exact: true }).click();
  await expect(
    page.getByRole('heading', { name: 'Market overview' }),
  ).toBeVisible();
  await expect(
    page.getByRole('heading', { name: 'Daily movers' }),
  ).toBeVisible();
});

test('navigates from a market tile to asset details and back', async ({
  page,
}) => {
  await page.goto('/');
  const avalancheLink = page
    .getByRole('link', { name: /Avalanche \(AVAX\)/ })
    .first();
  await avalancheLink.focus();
  await page.keyboard.press('Enter');

  await expect(page).toHaveURL(new RegExp(`#asset/${assets[0][0]}$`));
  await expect(page.locator('#main-content')).toBeFocused();
  await expect(
    page.getByRole('heading', { name: 'Avalanche AVAX' }),
  ).toBeVisible();
  await expect(page.getByText(syntheticProviderId)).toBeVisible();
  await page.getByRole('link', { name: 'Back to overview' }).press('Enter');
  await expect(page.locator('#main-content')).toBeFocused();
  await expect(
    page.getByRole('heading', { name: 'Market overview' }),
  ).toBeVisible();
});

test('persists the selected theme after reload', async ({ page }) => {
  await page.goto('/');
  const root = page.locator('html');
  const initialTheme = await root.getAttribute('data-theme');
  expect(['dark', 'light']).toContain(initialTheme);
  const selectedTheme = initialTheme === 'dark' ? 'light' : 'dark';
  await page
    .getByRole('button', { name: `Switch to ${selectedTheme} theme` })
    .click();

  await expect(root).toHaveAttribute('data-theme', selectedTheme);
  await page.reload();

  await expect(root).toHaveAttribute('data-theme', selectedTheme);
  await expect(
    page.getByRole('button', {
      name: `Switch to ${initialTheme} theme`,
    }),
  ).toBeVisible();
});

test('shows a useful empty state when search has no matches', async ({
  page,
}) => {
  await page.goto('/');
  await page
    .getByRole('searchbox', { name: 'Search assets by name or symbol' })
    .fill('not-a-market-asset');

  await expect(
    page.getByText('No assets match your search.').first(),
  ).toBeVisible();
  await expect(page.locator('.pagination-status')).toHaveText(
    'No matching assets.',
  );
});

test('filters, sorts, and paginates the asset directory', async ({ page }) => {
  await page.goto('/');

  const filterGroup = page.getByRole('group', {
    name: 'Filter by daily movement',
  });
  const unavailableFilter = filterGroup.getByRole('button', {
    name: 'Unavailable',
  });
  await unavailableFilter.click();
  await expect(unavailableFilter).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('.pagination-status')).toHaveText(
    'Showing 1–1 of 1 assets',
  );
  await expect(page.getByRole('table').getByRole('row').nth(1)).toContainText(
    'XRP',
  );

  const gainersFilter = filterGroup.getByRole('button', { name: 'Gainers' });
  await gainersFilter.focus();
  await page.keyboard.press('Enter');

  await expect(gainersFilter).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('.pagination-status')).toHaveText(
    'Showing 1–5 of 8 assets',
  );

  const assetRows = page.getByRole('table').getByRole('row');
  await expect(assetRows.nth(1)).toContainText('Avalanche');
  await page
    .getByRole('button', { name: 'Sort by daily change ascending' })
    .click();
  await expect(assetRows.nth(1)).toContainText('Polkadot');
  await expect(
    page.getByRole('columnheader', {
      name: 'Sort by daily change descending',
    }),
  ).toHaveAttribute('aria-sort', 'ascending');

  await page.getByRole('button', { name: 'Next asset page' }).click();
  await expect(page.locator('.pagination-status')).toHaveText(
    'Showing 6–8 of 8 assets',
  );
  await expect(assetRows.nth(1)).toContainText('Ethereum');
  await expect(assetRows.nth(2)).toContainText('Solana');
  await expect(assetRows.nth(3)).toContainText('Dogecoin');

  await page
    .getByRole('searchbox', { name: 'Search assets by name or symbol' })
    .fill('ETH');
  await expect(page.locator('.pagination-status')).toHaveText(
    'Showing 1–1 of 1 assets',
  );
  await expect(assetRows.nth(1)).toContainText('Ethereum');
});

test('exposes chart values and missing observations in an accessible table', async ({
  page,
}) => {
  await page.goto(`/#asset/${chainlinkId}`);
  await page.getByText('View daily values').click();

  const historyTable = page.getByRole('table', {
    name: 'Chainlink daily close values',
  });
  await expect(historyTable).toBeVisible();
  await expect(historyTable.getByRole('row').nth(1)).toContainText(
    utcDateDaysAgo(6),
  );
  await expect(historyTable.getByRole('row').nth(1)).toContainText('$17.82');
  await expect(historyTable.getByRole('row').nth(4)).toContainText(
    utcDateDaysAgo(3),
  );
  await expect(historyTable.getByRole('row').nth(4)).toContainText(
    'Unavailable',
  );
});

test('shows account sections in separate keyboard-navigable tabs', async ({
  page,
}) => {
  await mockBrowserAccount(page);
  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.getByLabel('Email').fill('person@example.test');
  await page.getByLabel('Password').fill('a sufficiently long password');
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .last()
    .click();

  const tabs = page.getByRole('tablist', { name: 'Account sections' });
  const profileTab = tabs.getByRole('tab', { name: 'Profile' });
  await expect(profileTab).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('tabpanel')).toContainText('Account profile');
  await expect(
    page.getByRole('heading', { name: 'Active sessions' }),
  ).toHaveCount(0);

  await profileTab.press('ArrowRight');
  const sessionsTab = tabs.getByRole('tab', { name: 'Sessions' });
  await expect(sessionsTab).toBeFocused();
  await expect(sessionsTab).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('tabpanel')).toContainText('Active sessions');
  await expect(
    page.getByRole('heading', { name: 'Account profile' }),
  ).toHaveCount(0);

  await sessionsTab.press('ArrowRight');
  const watchlistsTab = tabs.getByRole('tab', { name: 'Watchlists' });
  await expect(watchlistsTab).toHaveAttribute('aria-selected', 'true');
  await expect(
    page.getByRole('tabpanel').getByLabel('New watchlist'),
  ).toBeVisible();
  await expect(
    page.getByRole('heading', { name: 'Active sessions' }),
  ).toHaveCount(0);

  await tabs.getByRole('tab', { name: 'Preferences' }).click();
  await expect(
    page
      .getByRole('tabpanel')
      .locator('.preferences-grid select[name="theme"]'),
  ).toBeVisible();
  await tabs.getByRole('tab', { name: 'Alerts' }).click();
  await expect(
    page.getByRole('tabpanel').locator('.alert-create-form'),
  ).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Watchlists' })).toHaveCount(
    0,
  );
});

test('distinguishes stale quote freshness from a stale API cache', async ({
  page,
}) => {
  await mockMarketAPI(page, { staleQuote: true });
  await page.goto('/');

  const marketSummary = page.locator('.summary-source');
  await expect(marketSummary).toContainText('Stale quotes');
  await expect(marketSummary).not.toContainText('Stale cache');
  await expect(
    page.getByRole('link', { name: /Avalanche \(AVAX\).*stale/ }).first(),
  ).toBeVisible();
});

test('reports stale API cache separately from quote freshness', async ({
  page,
}) => {
  await mockMarketAPI(page, { staleCache: true });
  await page.goto('/');

  const marketSummary = page.locator('.summary-source');
  await expect(marketSummary).toContainText('Stale cache');
  await expect(marketSummary).not.toContainText('Stale quotes');
});

test('shows a backend failure and recovers on retry', async ({ page }) => {
  let shouldFail = true;
  await page.route('**/api/v1/market/**', async (route) => {
    if (shouldFail) {
      await route.fulfill({
        status: 503,
        contentType: 'application/json',
        body: JSON.stringify({ error: { code: 'SERVICE_UNAVAILABLE' } }),
      });
      return;
    }
    await route.fallback();
  });
  await page.goto('/');

  await expect(page.getByRole('alert')).toContainText(
    'local synthetic market API is unavailable',
  );
  shouldFail = false;
  await page.getByRole('button', { name: 'Retry market data' }).click();
  await expect(
    page.getByRole('link', { name: /Avalanche \(AVAX\)/ }).first(),
  ).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
});

test('announces when the browser goes offline and clears the notice when it reconnects', async ({
  page,
}) => {
  await page.goto('/');

  const offlineNotice = page.getByRole('status').filter({
    hasText: 'Your browser reports that you are offline.',
  });
  await page.context().setOffline(true);
  await expect(offlineNotice).toContainText(
    'Market and account requests may fail.',
  );

  await page.context().setOffline(false);
  await expect(offlineNotice).toHaveCount(0);
});

test('recovers asset details after a request fails while the browser is offline', async ({
  page,
}) => {
  await mockMarketAPI(page);
  let failFirstCandleRequest = true;
  await page.route(
    `**/api/v1/market/assets/${chainlinkId}/candles**`,
    async (route) => {
      if (failFirstCandleRequest) {
        failFirstCandleRequest = false;
        await route.abort();
        return;
      }
      await route.fallback();
    },
  );

  await page.goto('/');
  await expect(
    page.getByRole('heading', { name: 'Market overview' }),
  ).toBeVisible();

  const offlineNotice = page.getByRole('status').filter({
    hasText: 'Your browser reports that you are offline.',
  });
  await page.context().setOffline(true);
  await expect(offlineNotice).toBeVisible();
  await page
    .getByRole('link', { name: /Chainlink \(LINK\)/ })
    .first()
    .click();

  await expect(
    page.getByRole('heading', { name: /Chainlink LINK/ }),
  ).toBeVisible();
  await expect(page.getByRole('alert')).toContainText(
    'Market data could not be loaded.',
  );
  await expect(
    page.getByRole('button', { name: 'Retry asset data' }),
  ).toBeVisible();

  await page.context().setOffline(false);
  await expect(offlineNotice).toHaveCount(0);
  await page.getByRole('button', { name: 'Retry asset data' }).click();

  await expect(page.getByText('View daily values')).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
});

test('shows a not-found page for an unknown asset and returns to overview', async ({
  page,
}) => {
  await page.goto('/#asset/not-a-market-asset');

  await expect(
    page.getByRole('heading', { name: 'Asset not found.' }),
  ).toBeVisible();
  await page.getByRole('link', { name: 'Return to market overview' }).click();
  await expect(
    page.getByRole('heading', { name: 'Market overview' }),
  ).toBeVisible();
});
