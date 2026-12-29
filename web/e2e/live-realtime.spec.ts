import { env } from 'node:process';
import { expect, test, type Page } from '@playwright/test';

const realtimeTarget =
  env.VITE_REALTIME_PROXY_TARGET ?? 'http://127.0.0.1:8082';

const requiredServices = [
  { name: 'Public API', url: 'http://127.0.0.1:8080/health/ready' },
  { name: 'Market Data', url: 'http://127.0.0.1:8081/health/ready' },
  {
    name: 'Realtime Gateway',
    url: `${realtimeTarget.replace(/\/$/, '')}/health/ready`,
  },
] as const;

async function unavailableServices(page: Page): Promise<string[]> {
  const responses = await Promise.all(
    requiredServices.map(({ url }) =>
      page.request.get(url, { timeout: 1_000 }).catch(() => null),
    ),
  );

  return requiredServices.flatMap(({ name }, index) =>
    responses[index]?.ok() ? [] : [name],
  );
}

test('subscribes to synthetic quotes through the live browser gateway', async ({
  page,
}) => {
  const email = env.CHIRYPTO_E2E_EMAIL?.trim();
  const password = env.CHIRYPTO_E2E_PASSWORD;
  if (!email || !password) {
    test.skip(
      true,
      'set CHIRYPTO_E2E_EMAIL and CHIRYPTO_E2E_PASSWORD for a dedicated local test account',
    );
    return;
  }

  const unavailable = await unavailableServices(page);
  if (unavailable.length > 0) {
    test.skip(
      true,
      `start the local services before the live realtime test: ${unavailable.join(', ')}`,
    );
    return;
  }

  const ticketStatuses: number[] = [];
  const recoveryResponses: string[] = [];
  let observingRecovery = false;
  page.on('response', (response) => {
    const path = new URL(response.url()).pathname;
    if (path === '/api/v1/me/realtime/ticket') {
      ticketStatuses.push(response.status());
      if (observingRecovery && response.status() === 200) {
        recoveryResponses.push('ticket');
      }
    }
    if (
      observingRecovery &&
      response.request().method() === 'GET' &&
      path === '/api/v1/market/assets' &&
      response.status() === 200
    ) {
      recoveryResponses.push('snapshot');
    }
  });
  await page.addInitScript(() => {
    const sockets: WebSocket[] = [];
    const NativeWebSocket = window.WebSocket;
    const TrackedWebSocket = new Proxy(NativeWebSocket, {
      construct(target, args, newTarget) {
        const socket = Reflect.construct(target, args, newTarget) as WebSocket;
        sockets.push(socket);
        return socket;
      },
    });
    window.WebSocket = TrackedWebSocket;
    Object.defineProperty(window, 'disconnectRealtimeForTest', {
      value: () => {
        const socket = sockets.at(-1);
        if (socket?.readyState === WebSocket.OPEN) {
          socket.close(4000, 'test reconnect');
        }
      },
    });
  });

  await page.goto('/');
  await page.getByRole('link', { name: 'Account' }).click();
  await page.locator('.account-auth-form input[name="email"]').fill(email);
  await page
    .locator('.account-auth-form input[name="password"]')
    .fill(password);
  await page
    .getByRole('button', { name: 'Sign in', exact: true })
    .last()
    .click();

  await expect(
    page.locator('.account-identity').getByText(email, { exact: true }),
  ).toBeVisible();

  const liveConnection = page.locator('.live-connection');
  await expect(liveConnection).toContainText('Live quote stream: connected', {
    timeout: 20_000,
  });
  const subscriptionCount = liveConnection.getByText(/\d+ assets subscribed/);
  await expect(subscriptionCount).toBeVisible();
  const count = Number(
    (await subscriptionCount.textContent())?.match(/\d+/)?.[0],
  );
  expect(count).toBeGreaterThan(0);
  expect(count).toBeLessThanOrEqual(100);
  expect(ticketStatuses).toContain(200);

  observingRecovery = true;
  await page.evaluate(() => {
    const disconnect = (
      window as Window & { disconnectRealtimeForTest?: () => void }
    ).disconnectRealtimeForTest;
    if (!disconnect) throw new Error('The realtime test hook is unavailable.');
    disconnect();
  });
  await expect(liveConnection).toContainText(
    'Live quote stream: reconnecting',
    {
      timeout: 20_000,
    },
  );
  await expect(liveConnection).toContainText('Live quote stream: connected', {
    timeout: 30_000,
  });

  const recoveredSnapshotIndex = recoveryResponses.indexOf('snapshot');
  const refreshedTicketIndex = recoveryResponses.indexOf('ticket');
  expect(recoveredSnapshotIndex).toBeGreaterThanOrEqual(0);
  expect(refreshedTicketIndex).toBeGreaterThan(recoveredSnapshotIndex);
  expect(
    ticketStatuses.filter((status) => status === 200).length,
  ).toBeGreaterThan(1);

  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(
    page.getByRole('button', { name: 'Sign in', exact: true }).last(),
  ).toBeVisible();
});
