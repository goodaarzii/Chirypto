import { env } from 'node:process';
import { expect, test, type Page } from '@playwright/test';

const apiBaseURL = 'http://127.0.0.1:8080';
const webBaseURL = 'http://127.0.0.1:4173';
const refreshCookieName = '__Host-chirypto_refresh';

test.use({ trace: 'off' });

async function localAPIIsReady(page: Page): Promise<boolean> {
  const response = await page.request
    .get(`${apiBaseURL}/health/ready`, { timeout: 1_000 })
    .catch(() => null);
  return response?.ok() ?? false;
}

async function localMarketDataIsReady(page: Page): Promise<boolean> {
  const response = await page.request
    .get('http://127.0.0.1:8081/health/ready', { timeout: 1_000 })
    .catch(() => null);
  return response?.ok() ?? false;
}

test('rejects browser account mutations from an untrusted origin', async ({
  page,
}) => {
  if (!(await localAPIIsReady(page))) {
    test.skip(true, 'the local Public API is not running on port 8080');
  }

  const response = await page.request.post(
    `${webBaseURL}/api/v1/auth/browser/register`,
    {
      headers: {
        'Content-Type': 'application/json',
        Origin: 'https://untrusted.example',
      },
      data: {
        email: 'origin-check@example.test',
        password: 'not-a-real-account-password',
      },
    },
  );

  expect(response.status()).toBe(403);
  expect(response.headers()['set-cookie'] ?? '').not.toContain(
    refreshCookieName,
  );
});

test('completes browser session refresh and logout against the real API', async ({
  page,
}) => {
  const email = env.CHIRYPTO_E2E_EMAIL?.trim();
  const password = env.CHIRYPTO_E2E_PASSWORD;
  if (!email || !password) {
    test.skip(
      true,
      'set CHIRYPTO_E2E_EMAIL and CHIRYPTO_E2E_PASSWORD for a dedicated local test account',
    );
  }
  if (!(await localAPIIsReady(page))) {
    test.skip(true, 'the local Public API is not running on port 8080');
  }

  const authRequests: string[] = [];
  const refreshStatuses: number[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (path.startsWith('/api/v1/auth/browser/')) authRequests.push(path);
  });
  page.on('response', (response) => {
    if (new URL(response.url()).pathname === '/api/v1/auth/browser/refresh') {
      refreshStatuses.push(response.status());
    }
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
    page
      .getByRole('region', { name: 'Account profile' })
      .getByText(email, { exact: true }),
  ).toBeVisible();
  await expect(
    page.getByRole('heading', { name: 'Account profile' }),
  ).toBeVisible();

  const refreshCookie = (await page.context().cookies()).find(
    (cookie) => cookie.name === refreshCookieName,
  );
  expect(refreshCookie).toMatchObject({
    httpOnly: true,
    path: '/',
    sameSite: 'Lax',
    secure: true,
  });

  const invalidCSRFStatus = await page.evaluate(async () => {
    const response = await fetch('/api/v1/auth/browser/refresh', {
      method: 'POST',
      headers: {
        'X-CSRF-Token': 'invalid-csrf-token',
        'Idempotency-Key': crypto.randomUUID(),
      },
    });
    return response.status;
  });
  expect(invalidCSRFStatus).toBe(403);

  await page.reload();
  await page.getByRole('link', { name: 'Account' }).click();
  await expect(
    page
      .getByRole('region', { name: 'Account profile' })
      .getByText(email, { exact: true }),
  ).toBeVisible();
  await page.getByRole('tab', { name: 'Preferences' }).click();
  await expect(
    page.locator('.preferences-grid select[name="theme"]'),
  ).toBeVisible();
  expect(authRequests).toContain('/api/v1/auth/browser/csrf');
  expect(authRequests).toContain('/api/v1/auth/browser/refresh');
  expect(refreshStatuses).toContain(200);

  const persistedCredentialKeys = await page.evaluate(() => {
    const entries = [
      ...Object.entries(window.localStorage),
      ...Object.entries(window.sessionStorage),
    ];
    return entries
      .filter(
        ([key, value]) =>
          /access.?token|refresh.?token|csrf.?token/i.test(key) ||
          /\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\b/.test(value),
      )
      .map(([key]) => key);
  });
  expect(persistedCredentialKeys).toEqual([]);

  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(
    page.getByRole('button', { name: 'Create account', exact: true }),
  ).toBeVisible();
  expect(
    (await page.context().cookies()).some(
      (cookie) => cookie.name === refreshCookieName,
    ),
  ).toBe(false);
});

test('creates, updates, and deletes an alert rule against the real API', async ({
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
  if (!(await localAPIIsReady(page))) {
    test.skip(true, 'the local Public API is not running on port 8080');
    return;
  }
  if (!(await localMarketDataIsReady(page))) {
    test.skip(
      true,
      'the local Market Data service is not running on port 8081',
    );
    return;
  }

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

  await page.getByRole('tab', { name: 'Alerts' }).click();
  const alertForm = page.locator('.alert-create-form');
  const assetSelect = alertForm.locator('select[name="asset_id"]');
  const assetId = await assetSelect
    .locator('option')
    .first()
    .getAttribute('value');
  expect(assetId).toBeTruthy();
  const thresholdBefore = `${Date.now()}`;
  const thresholdAfter = `${thresholdBefore}.25`;
  let createdAlertId: string | null = null;
  const alertRow = page
    .locator('.alert-list li')
    .filter({ hasText: thresholdBefore })
    .or(page.locator('.alert-list li').filter({ hasText: thresholdAfter }))
    .first();

  try {
    await assetSelect.selectOption(assetId!);
    await alertForm
      .locator('select[name="rule_type"]')
      .selectOption('price_above');
    await alertForm.locator('input[name="threshold"]').fill(thresholdBefore);
    await alertForm
      .locator('select[name="cooldown_seconds"]')
      .selectOption('60');

    const createResponsePromise = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/v1/me/alerts' &&
        response.request().method() === 'POST',
    );
    await alertForm.getByRole('button', { name: 'Create alert rule' }).click();
    const createResponse = await createResponsePromise;
    expect(createResponse.status()).toBe(201);
    const createdAlert = (await createResponse.json()) as { id?: unknown };
    if (typeof createdAlert.id !== 'string') {
      throw new Error('The API did not return the created alert rule ID.');
    }
    createdAlertId = createdAlert.id;

    await expect(alertRow).toContainText(
      `Price rises above ${thresholdBefore} USD`,
    );

    await alertRow.getByRole('button', { name: 'Edit' }).click();
    const editForm = alertRow.locator('form');
    await editForm
      .locator('select[name="rule_type"]')
      .selectOption('price_below');
    await editForm.locator('input[name="threshold"]').fill(thresholdAfter);
    await editForm.locator('input[name="cooldown_seconds"]').fill('900');
    const updateResponsePromise = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname ===
          `/api/v1/me/alerts/${createdAlertId}` &&
        response.request().method() === 'PATCH',
    );
    await editForm.getByRole('button', { name: 'Save rule' }).click();
    const updateResponse = await updateResponsePromise;
    expect(updateResponse.status()).toBe(200);
    await expect(alertRow).toContainText(
      `Price falls below ${thresholdAfter} USD`,
    );
    await expect(alertRow).toContainText('Cooldown 900s · revision 2');

    const deleteResponsePromise = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname ===
          `/api/v1/me/alerts/${createdAlertId}` &&
        response.request().method() === 'DELETE',
    );
    page.once('dialog', (dialog) => void dialog.accept());
    await alertRow.getByRole('button', { name: 'Delete' }).click();
    const deleteResponse = await deleteResponsePromise;
    expect(deleteResponse.status()).toBe(204);
    createdAlertId = null;
    await expect(alertRow).toHaveCount(0);
  } finally {
    if (createdAlertId !== null) {
      if ((await alertRow.count()) === 0) {
        await page.reload();
        await page.getByRole('link', { name: 'Account' }).click();
        await expect(
          page.locator('.account-identity').getByText(email, { exact: true }),
        ).toBeVisible();
        await expect(
          page.getByRole('heading', { name: 'Account profile' }),
        ).toBeVisible();
        await page.getByRole('tab', { name: 'Alerts' }).click();
      }
      if ((await alertRow.count()) > 0) {
        const cleanupResponsePromise = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname ===
              `/api/v1/me/alerts/${createdAlertId}` &&
            response.request().method() === 'DELETE',
        );
        page.once('dialog', (dialog) => void dialog.accept());
        await alertRow.getByRole('button', { name: 'Delete' }).click();
        const cleanupResponse = await cleanupResponsePromise;
        expect(cleanupResponse.status()).toBe(204);
      }
    }
  }
});
