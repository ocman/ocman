import { test, expect } from './fixtures';

// WebKit bug 315804: in an installed PWA with push enabled, a transaction held
// by a suspended page keeps later readwrite transactions pending for minutes.
test('the app renders while the draft database hangs', async ({ mockedPage: page }) => {
  await page.addInitScript(() => {
    IDBDatabase.prototype.transaction = () => ({
      objectStore: () => ({ get: () => ({}), getAll: () => ({}), getAllKeys: () => ({}), put: () => ({}), delete: () => ({}) }),
      abort() {},
    }) as unknown as IDBTransaction;
  });
  await page.goto('/sessions');
  await expect(page.getByTestId('page-content')).toBeVisible();
});

// iPadOS reloads a backgrounded web app, often before its network is back. The
// boot screen in index.html is plain HTML and CSS because no script may arrive.
// Its icon must stay inline and large: WebKit does not paint a page with only a
// few words until its scripts have loaded.
test('a reload shows progress, then a way out, before any script runs', async ({ page }) => {
  await page.route('**/assets/*.js', () => { /* A resumed iPad waits on a dead network. */ });
  await page.goto('/sessions', { waitUntil: 'commit' });
  await expect(page.getByText('Loading ocman…')).toBeVisible();
  // Present in the DOM is not painted.
  await expect.poll(() => page.evaluate(() => performance.getEntriesByType('paint').length)).toBeGreaterThan(0);
  const reload = page.getByRole('link', { name: 'Reload' });
  await expect(reload).toBeHidden();
  await expect(reload).toBeVisible({ timeout: 12_000 });
  await expect(reload).toHaveAttribute('href', '');
});
