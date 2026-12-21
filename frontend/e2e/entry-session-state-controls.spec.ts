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

for (const hasSessions of [false, true]) {
  test(`the empty workspace points to the New session action (has sessions: ${hasSessions})`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width: 1280, height: 844 });
    await page.route(/\/api\/sessions(?:\?.*)?$/, route => route.fulfill({ json: hasSessions ? [MOCK_SESSION] : [] }));
    await page.goto(hasSessions ? '/session/new' : '/');

    await expect(page).toHaveURL('/session/new');
    const empty = page.getByRole('region', { name: 'Start a session', exact: true });
    await expect(empty).toContainText('Pick New session in the sidebar.');
    await expect(empty.getByRole('button')).toHaveCount(0);
    const action = page.getByTestId('session-sidebar').getByRole('button', { name: 'New session' });
    await expect(action).toBeVisible();
    const arrow = empty.getByTestId('new-session-arrow');
    await expect(arrow).toBeVisible();
    await expect.poll(async () => {
      const tipY = await arrow.evaluate((svg: SVGSVGElement) => {
        const head = svg.querySelectorAll('path')[1];
        const tip = head.getPointAtLength(head.getTotalLength() / 2);
        return tip.matrixTransform(head.getScreenCTM()!).y;
      });
      const button = (await action.boundingBox())!;
      return Math.abs(tipY - (button.y + button.height / 2));
    }).toBeLessThan(2);
  });
}

test('the empty workspace hint remains readable in a short desktop window', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1280, height: 320 });
  await page.route(/\/api\/sessions(?:\?.*)?$/, route => route.fulfill({ json: [] }));
  await page.goto('/session/new');

  const instructions = page.getByRole('region', { name: 'Start a session' }).getByText("I'll keep this spot warm.", { exact: false });
  await expect(instructions).toBeInViewport({ ratio: 1 });
});

test('the empty sidebar shows the shortcut and opens the project picker', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1280, height: 844 });
  await page.route(/\/api\/sessions(?:\?.*)?$/, route => route.fulfill({ json: [] }));
  await page.goto('/session/new');

  const empty = page.getByTestId('session-sidebar').getByRole('region', { name: 'No sessions yet' });
  await expect(empty).toContainText(/Or press (Alt|⌥)\+N/);
  await expect(page.getByTestId('session-sidebar').getByRole('button', { name: 'New session' })).toHaveCount(1);
  await empty.getByRole('button', { name: 'New session' }).press('Enter');
  await expect(page.getByPlaceholder('Select a project to start a session...')).toBeFocused();
});

for (const width of [390, 700, 768]) {
  test(`empty workspace hands off and restores focus at ${width}px`, async ({ mockedPage: page, browserName }) => {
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
    await page.keyboard.press('Enter');
    const sidebar = page.getByTestId('session-sidebar');
    const filters = sidebar.getByRole('button', { name: 'Filter sessions' });
    await expect(filters).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(start).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(filters).toBeFocused();
    await expect(sidebar.getByRole('region', { name: 'No sessions yet' })).toBeVisible();
    // macOS WebKit uses Option+Tab to reach buttons with default keyboard settings.
    const tab = browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+Tab' : 'Tab';
    await page.keyboard.press(tab);
    await expect(sidebar.getByRole('button', { name: 'New session' })).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(page.getByPlaceholder('Select a project to start a session...')).toBeFocused();
  });
}
