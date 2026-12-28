import { test, expect } from './fixtures';

test('charts linked pull requests by state and lines changed', async ({ mockedPage: page }) => {
  const daily = Array.from({ length: 30 }, (_, i) => {
    const quiet = i % 7 > 4;
    return {
      date: new Date(Date.UTC(2026, 10, 29 + i)).toISOString().slice(0, 10),
      merged: quiet ? 0 : 2 + ((i * 5) % 7),
      open: i > 22 ? i % 4 : 0,
      draft: i > 24 ? i % 3 : 0,
      closed: i % 6 === 1 ? 1 : 0,
      additions: quiet ? 40 : 400 + ((i * 733) % 2100),
      deletions: quiet ? 10 : 90 + ((i * 419) % 900),
    };
  });
  await page.route('/api/analytics/pull-requests*', (route) =>
    route.fulfill({ json: { daily, undated: 0, unsized: 0, unavailableMachines: 0 } }),
  );
  await page.goto('/analytics/overview');
  await page.getByRole('navigation', { name: 'Analytics sections' }).getByRole('link', { name: 'Pull requests' }).click();
  await expect(page.getByRole('heading', { name: 'Pull requests created per day' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Lines added and removed per day' })).toBeVisible();
  await expect(page.locator('canvas')).toHaveCount(2);
});
