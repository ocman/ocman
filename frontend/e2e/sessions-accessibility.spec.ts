import { test, expect, MOCK_SESSION } from './fixtures';

test.use({ serviceWorkers: 'block' });

const sessionsPath = /\/api\/sessions(?:\?.*)?$/;

for (const width of [1280, 390]) {
  test(`Sessions navigation searches active conversations at ${width}px`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height: 844 });
    const release = { ...MOCK_SESSION, title: 'Release conversation' };
    await page.route(sessionsPath, route => route.fulfill({ json: [
      release,
      { ...release, id: 'release-archived', title: 'Release background', archived: true, status: 'busy', backgroundTaskCount: 1 },
      { ...release, id: 'release-plugin', title: 'Release plugin', origin: 'plugin', pinned: true },
      { ...release, id: 'release-routine', title: 'Release routine', routineId: 'routine', pendingQuestion: true },
      { ...release, id: 'release-factory', title: 'Release factory', factoryAttemptId: 'attempt' },
      { ...release, id: 'release-snoozed', title: 'Release snoozed', archived: true, snoozedUntil: Date.now() + 60_000 },
      { ...release, id: 'different', title: 'Fix auth bug', pinned: true },
    ] }));
    await page.goto('/');
    await page.getByRole('link', { name: 'Sessions', exact: true }).click();
    await page.getByRole('searchbox', { name: 'Search sessions' }).fill('Release');
    await expect(page.getByRole('link', { name: /Release conversation/ })).toBeVisible();
    await expect(page.getByRole('link', { name: /Release (background|plugin|routine|factory|snoozed)|Fix auth bug/ })).toHaveCount(0);
  });
}

test('session search keeps origin opt-ins when switching between phone and desktop', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route(sessionsPath, route => route.fulfill({ json: [
    { ...MOCK_SESSION, title: 'Release conversation' },
    { ...MOCK_SESSION, id: 'release-plugin', title: 'Release plugin', origin: 'plugin' },
  ] }));
  await page.goto('/sessions');
  const search = page.getByRole('searchbox', { name: 'Search sessions' });
  const pluginSession = page.getByRole('link', { name: /Release plugin/ });
  await search.fill('Release');
  await expect(page.getByRole('link', { name: /Release conversation/ })).toBeVisible();
  await expect(pluginSession).toHaveCount(0);
  const phoneFilters = page.getByRole('button', { name: 'Filter sessions' });
  await phoneFilters.click();
  await page.getByRole('checkbox', { name: 'Show plugins' }).check();
  await phoneFilters.click();
  await expect(pluginSession).toBeVisible();

  await page.setViewportSize({ width: 1280, height: 844 });
  await expect(phoneFilters).toHaveCount(0);
  await expect(search).toHaveValue('Release');
  await expect(pluginSession).toBeVisible();
  const desktopPlugins = page.getByRole('checkbox', { name: 'Show plugins' });
  await expect(desktopPlugins).toBeChecked();
  await desktopPlugins.uncheck();
  await expect(pluginSession).toHaveCount(0);
  await desktopPlugins.check();
  await expect(pluginSession).toBeVisible();
});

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
