import { expect, test } from '@playwright/test';

test('public market journey reads the local synthetic backend contract', async ({
  page,
}) => {
  const apiHealth = await page.request
    .get('http://127.0.0.1:8080/health/ready', { timeout: 1_000 })
    .catch(() => null);
  test.skip(
    !apiHealth?.ok(),
    'the local Public API is not running on port 8080',
  );

  await page.goto('/');

  await expect(
    page.getByRole('heading', { name: 'Market overview' }),
  ).toBeVisible();
  await expect(page.getByText('Local synthetic backend')).toBeVisible();
  await expect(
    page.getByText(/These locally seeded backend values are synthetic/),
  ).toBeVisible();
  await expect(page.getByText('demo.seed.v1').first()).toBeVisible();

  await page
    .getByRole('link', { name: /Bitcoin Sample \(BTC\)/ })
    .first()
    .click();
  await expect(
    page.getByRole('heading', { name: 'Bitcoin Sample BTC' }),
  ).toBeVisible();
  await expect(page.getByText('demo.seed.v1').first()).toBeVisible();
  await expect(page.getByText(/delayed|fresh|stale/).first()).toBeVisible();
  await expect(page.getByText(/Daily close history/)).toBeVisible();
});
