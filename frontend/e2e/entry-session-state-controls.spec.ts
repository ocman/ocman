import { test, expect, MOCK_SESSION } from './fixtures';

for (const width of [1280, 390]) {
  test(`entry and session read failures retry without creating a session at ${width}px`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height: 844 });
    let listFailed = true;
    let sessionFailed = true;
    await page.route(/\/api\/sessions(?:\?.*)?$/, route => listFailed
      ? route.fulfill({ status: 400, contentType: 'text/plain', body: 'Could not load sessions. Restore the connection and retry.' })
      : route.fulfill({ json: [MOCK_SESSION] }));
    await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(?:\\?.*)?$`), route => sessionFailed
      ? route.fulfill({ status: 400, contentType: 'text/plain', body: 'Could not load this session from its owner.' })
      : route.fulfill({ json: { session: MOCK_SESSION, messages: [], parts: [], totalMessages: 0 } }));
    let creates = 0;
    await page.route(/\/api\/(?:session\/create|sessions\/start)(?:\?.*)?$/, route => { creates++; return route.fulfill({ status: 400 }); });
    await page.goto('/');
    const entryError = page.getByRole('alert').filter({ hasText: 'Could not load sessions' });
    await expect(entryError).toBeVisible();
    await expect(page).toHaveURL(width <= 640 ? '/sessions' : '/');
    listFailed = false;
    await entryError.getByRole('button', { name: 'Retry', exact: true }).click();
    if (width <= 640) {
      await expect(page).toHaveURL('/sessions');
      await page.getByRole('link', { name: /Fix the login bug/ }).click();
    }
    await expect(page).toHaveURL(new RegExp(`/session/${MOCK_SESSION.id}$`));
    const sessionError = page.getByTestId('error-banner');
    await expect(sessionError.getByRole('alert')).toContainText('Could not load this session');
    await expect(sessionError.getByRole('button', { name: 'Retry', exact: true })).toHaveCSS('font-size', '12px');
    sessionFailed = false;
    await sessionError.getByRole('button', { name: 'Retry', exact: true }).click();
    await expect(sessionError).toBeHidden();
    await expect(page.getByRole('group', { name: 'Conversation actions' })).toBeVisible();
    await page.goto('/session/new');
    await expect(page.getByRole('region', { name: 'Start a session', exact: true })).toBeVisible();
    expect(creates).toBe(0);
  });
}

test('the empty workspace points to the sidebar without duplicating its action', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1280, height: 844 });
  await page.route(/\/api\/sessions(?:\?.*)?$/, route => route.fulfill({ json: [] }));
  await page.goto('/');

  await expect(page).toHaveURL('/session/new');
  const empty = page.getByRole('region', { name: 'Start a session', exact: true });
  await expect(empty).toContainText('Pick New session in the sidebar.');
  await expect(empty.getByRole('button')).toHaveCount(0);
});

test('the empty sidebar shows the shortcut and opens the project picker', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1280, height: 844 });
  await page.route(/\/api\/sessions(?:\?.*)?$/, route => route.fulfill({ json: [] }));
  await page.goto('/session/new');

  const empty = page.getByTestId('session-sidebar').getByRole('region', { name: 'No sessions yet' });
  await expect(empty).toContainText(/Or press (Alt|⌥)\+N/);
  await empty.getByRole('button', { name: 'New session' }).press('Enter');
  await expect(page.getByPlaceholder('Select a project to start a session...')).toBeFocused();
});

for (const width of [390, 700, 768]) {
  test(`Details keeps keyboard focus out of the empty workspace at ${width}px`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.route(/\/api\/sessions(?:\?.*)?$/, route => route.fulfill({ json: [] }));
    await page.goto('/session/new');

    const start = page.getByRole('region', { name: 'Start a session' }).getByRole('button', { name: 'Open sidebar' });
    const openDetails = page.getByRole('button', { name: 'Open session details' });
    const closeDetails = page.getByRole('button', { name: 'Close session details' });
    await expect(start).toBeVisible();
    await openDetails.press('Enter');
    await expect(closeDetails).toBeFocused();
    await page.keyboard.press('Tab');
    await expect(start).not.toBeFocused();
    // The covered button must also reject direct focus, not just move later in the tab order.
    await start.evaluate((button: HTMLButtonElement) => button.focus());
    await expect(start).not.toBeFocused();

    await closeDetails.press('Enter');
    await expect(openDetails).toBeFocused();
    // Unlike Tab order, direct focus does not depend on the browser's keyboard navigation preferences.
    await start.focus();
    await expect(start).toBeFocused();
    await page.keyboard.press('Enter');
    const sidebarEmpty = page.getByTestId('session-sidebar').getByRole('region', { name: 'No sessions yet' });
    await sidebarEmpty.getByRole('button', { name: 'New session' }).press('Enter');
    await expect(page.getByPlaceholder('Select a project to start a session...')).toBeFocused();
  });
}
