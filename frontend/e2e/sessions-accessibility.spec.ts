import { test, expect, MOCK_SESSION } from './fixtures';

test.use({ serviceWorkers: 'block' });

const sessionsPath = /\/api\/sessions(?:\?.*)?$/;

test('the viewport allows zoom without changing safe-area or keyboard layout', async ({ mockedPage: page }) => {
  await page.goto('/sessions');
  const viewport = page.locator('meta[name="viewport"]');
  await expect(viewport).not.toHaveAttribute('content', /maximum-scale|user-scalable/);
  await expect(viewport).toHaveAttribute('content', /viewport-fit=cover/);
  await expect(viewport).toHaveAttribute('content', /interactive-widget=resizes-content/);
});

test('first use offers to start a session from the empty state', async ({ mockedPage: page }) => {
  await page.route(sessionsPath, route => route.fulfill({ json: [] }));
  await page.goto('/sessions');
  const empty = page.getByRole('region', { name: 'No sessions yet' });
  await empty.getByRole('button', { name: 'New session', exact: true }).click();
  await expect(page.getByPlaceholder('Select a project to start a session...')).toBeVisible();
});

test('clear filters restores sessions and preserves unrelated URL parameters', async ({ mockedPage: page }) => {
  await page.goto('/sessions?t=12&dir=%2Fmissing&remoteId=build&sort=started');
  await page.getByRole('searchbox', { name: 'Search sessions' }).fill('missing query');
  const empty = page.getByRole('region', { name: 'No matching sessions' });
  await empty.getByRole('button', { name: 'Clear filters' }).click();
  await expect(page.getByRole('link', { name: /Fix the login bug/ })).toBeVisible();
  await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toHaveValue('');
  await expect(page).toHaveURL(url => url.searchParams.get('t') === '0'
    && !url.searchParams.has('dir') && url.searchParams.get('remoteId') === 'build'
    && url.searchParams.get('sort') === 'started');
});

test('an empty default time window is not first use when older sessions exist', async ({ mockedPage: page }) => {
  await page.route(sessionsPath, route => route.fulfill({ json:
    new URL(route.request().url()).searchParams.has('sinceHours') ? [] : [MOCK_SESSION],
  }));
  await page.goto('/sessions');
  const empty = page.getByRole('region', { name: 'No matching sessions' });
  await empty.getByRole('button', { name: 'Clear filters' }).click();
  await expect(page.getByRole('link', { name: /Fix the login bug/ })).toBeVisible();
});

test('a failed load is unavailable, not empty, and retry can reach first use', async ({ mockedPage: page }) => {
  let failed = true;
  await page.route(sessionsPath, route => failed
    ? route.fulfill({ status: 400, contentType: 'text/plain', body: 'Sessions could not be read.' })
    : route.fulfill({ json: [] }));
  await page.goto('/sessions');
  const error = page.getByRole('alert', { name: 'Could not load sessions' });
  await expect(error).toContainText('Sessions could not be read.');
  await expect(page.getByRole('heading', { name: /No (matching )?sessions/ })).toHaveCount(0);
  failed = false;
  await error.getByRole('button', { name: 'Retry' }).click();
  await expect(page.getByRole('heading', { name: 'No sessions yet' })).toBeVisible();
});
