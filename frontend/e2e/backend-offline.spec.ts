import { test, expect } from './fixtures';

// Every panel used to show its own error while the backend was down.
for (const path of ['/', '/inbox', '/background-tasks', '/analytics', '/pull-requests']) {
  test(`shows one offline notice instead of panel errors on ${path}`, async ({ mockedPage: page }) => {
    await page.route('/api/background-tasks*', (route) => route.fulfill({
      json: route.request().url().includes('active-count') ? { count: 0 } : [] }));
    await page.route('/api/pull-requests*', (route) => route.fulfill({
      json: { pullRequests: [], unavailableMachines: [], refreshing: false } }));
    await page.goto('/');
    await expect(page.locator('.app-shell')).toBeVisible();
    await page.evaluate(() => {
      const state = window as unknown as { realFetch: typeof fetch };
      state.realFetch = window.fetch;
      window.fetch = (input, init) => String(input instanceof Request ? input.url : input).includes('/api/')
        ? Promise.reject(new TypeError('Failed to fetch')) : state.realFetch(input, init);
    });
    // Client-side navigation: the panels of this page load during the outage.
    await page.evaluate((to) => {
      history.pushState(null, '', to);
      dispatchEvent(new PopStateEvent('popstate'));
    }, path);
    const notice = page.getByTestId('backend-status-banner');
    await expect(notice).toBeVisible({ timeout: 15_000 });
    await expect(notice).toContainText('Offline');
    await expect(page.locator('.content [role="alert"]')).toHaveCount(0);

    await page.evaluate(() => { window.fetch = (window as unknown as { realFetch: typeof fetch }).realFetch; });
    await expect(notice).toBeHidden({ timeout: 10_000 });
    await expect(page.locator('.content [role="alert"]')).toHaveCount(0);
  });
}
