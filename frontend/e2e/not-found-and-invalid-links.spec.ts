import { test, expect } from './fixtures';

test('an unknown route explains itself and links home', async ({ mockedPage: page }) => {
  await page.goto('/does-not-exist');
  const state = page.getByRole('region', { name: 'Page not found' });
  await expect(state.getByRole('heading', { name: 'Page not found' })).toBeVisible();
  await state.getByRole('link', { name: /home/i }).click();
  await expect(page).not.toHaveURL(/does-not-exist/);
});

test('a guessed /activity route offers the Activity panel', async ({ mockedPage: page }) => {
  await page.goto('/activity');
  await page.getByRole('region', { name: 'Page not found' }).getByRole('link', { name: 'Open Activity' }).click();
  await expect(page.getByRole('dialog', { name: 'Activity', exact: true })).toBeVisible();
});

test('a malformed path still shows the not-found page', async ({ mockedPage: page }) => {
  // The Go server falls back to index.html for /%FF, but Vite preview 404s it,
  // so reach it through client-side navigation instead.
  await page.goto('/sessions');
  await page.evaluate(() => {
    history.pushState({}, '', '/%FF');
    dispatchEvent(new PopStateEvent('popstate'));
  });
  await expect(page.getByRole('region', { name: 'Page not found' }).getByRole('link', { name: 'Go to Home' })).toBeVisible();
});

