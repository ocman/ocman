import { test, expect, MOCK_SESSION, MOCK_SESSION_2 } from './fixtures';

test('composer keeps its usual background while typing and darkens on blur', async ({ mockedPage: page }) => {
  await page.goto(`/session/new?dir=${encodeURIComponent(MOCK_SESSION.directory)}&platform=opencode`);
  const composer = page.getByTestId('conversation-composer');
  const prompt = composer.getByRole('textbox');
  const box = composer.locator('.oc-composer');
  await prompt.click();
  await expect(prompt).toBeFocused();
  await expect(box).toHaveCSS('background-color', 'rgb(49, 50, 68)');
  await prompt.blur();
  await expect(box).not.toHaveCSS('background-color', 'rgb(49, 50, 68)');
});

test('session sidebar search highlights its row while focused', async ({ mockedPage: page }) => {
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const row = page.getByTestId('sidebar-search');
  const search = row.getByRole('searchbox', { name: 'Search sessions' });
  await search.click();
  await expect(row).not.toHaveCSS('box-shadow', 'none');
  await search.blur();
  await expect(row).toHaveCSS('box-shadow', 'none');
});

test.describe('narrow-screen mouse controls', () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: false });
  for (const view of ['page', 'drawer'] as const) {
    test(`${view} keeps archive and snooze clickable without touch gestures`, async ({ mockedPage: page }) => {
      const archives: unknown[] = [];
      const snoozes: unknown[] = [];
      const archivedIds = new Set<string>();
      await page.route(url => url.pathname === '/api/sessions', route =>
        route.fulfill({ json: [MOCK_SESSION, MOCK_SESSION_2].filter(session => !archivedIds.has(session.id)) }),
      );
      await page.route('/api/session/archive', route => {
        const archive = route.request().postDataJSON();
        archives.push(archive);
        if (archive.archived) archivedIds.add(archive.sessionId);
        return route.fulfill({ json: { ok: true } });
      });
      await page.route('/api/session/snooze', route => {
        snoozes.push(route.request().postDataJSON());
        return route.fulfill({ json: { ok: true } });
      });
      await page.goto(view === 'page' ? '/sessions' : `/session/${MOCK_SESSION.id}`);
      if (view === 'drawer') {
        await page.getByRole('button', { name: 'Open session details' }).click();
        await page.getByRole('button', { name: 'Open session list' }).click();
      }
      const row = view === 'page'
        ? page.getByRole('row').filter({ has: page.getByRole('link', { name: /Refactor auth module/ }) })
        : page.getByTestId('session-sidebar').getByRole('button', { name: /Refactor auth module/ });
      await row.hover();
      await row.getByRole('button', { name: 'Snooze conversation' }).click();
      await page.getByRole('menuitem', { name: 'In 1 hour', exact: true }).click();
      await expect.poll(() => snoozes.length).toBe(1);
      await row.getByRole('button', { name: 'Archive session' }).click();
      await expect.poll(() => archives.length).toBe(1);
      await expect(row).toHaveCount(0);
    });
  }
});

for (const width of [641, 768]) {
  test(`tablet session drawer has an explicit dismissal at ${width}px`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto(`/session/${MOCK_SESSION.id}`);
    await page.getByRole('button', { name: 'Open session list' }).click();
    await expect(page.getByTestId('session-sidebar')).toBeVisible();
    await page.getByRole('button', { name: 'Close session list' }).click();
    await expect(page.getByTestId('session-sidebar')).toBeHidden();
    await expect(page.getByTestId('conversation-composer')).toBeVisible();
    await expect(page).toHaveURL(`/session/${MOCK_SESSION.id}`);
  });
}
