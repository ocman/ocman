import { test, expect, MOCK_SESSION } from './fixtures';

for (const width of [390, 1280]) test(`conversation actions open on the thread at ${width}px`, async ({ mockedPage: page }) => {
  await page.setViewportSize({ width, height: 850 });
  await page.route('/api/session/*/share-links*', (route) => route.fulfill({ json: [] }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const bar = page.getByTestId('session-main').getByRole('group', { name: 'Conversation actions' });
  const explore = bar.getByRole('button', { name: 'Explore' });
  await explore.click();
  const explorer = page.getByRole('dialog', { name: 'Explore' });
  await expect(explorer).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(explorer).toHaveCount(0);
  await expect(explore).toBeFocused();

  const menu = bar.getByRole('button', { name: 'Session actions' });
  await menu.click();
  await expect(page.getByRole('menuitem', { name: 'Download Markdown' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(menu).toBeFocused();

  await menu.click();
  await page.getByRole('menuitem', { name: 'Share…' }).click();
  const dialog = page.getByRole('dialog', { name: 'Public share link' });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Create share link' })).toBeFocused();
  await expect(page.getByRole('menu')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(menu).toBeFocused();
});

for (const width of [390, 1280]) test(`conversation scrolls behind the action bar at ${width}px`, async ({ mockedPage: page }) => {
  await page.setViewportSize({ width, height: 850 });
  const sessionId = MOCK_SESSION.id;
  const messages = Array.from({ length: 20 }, (_, i) => ({
    id: `m${i}`, sessionId, timeCreated: i + 2000, data: { role: 'user', time: { created: i + 2000 } },
  }));
  await page.route(new RegExp(`/api/session/${sessionId}(\\?|$)`), route => route.fulfill({ json: {
    session: MOCK_SESSION, messages, totalMessages: messages.length,
    parts: messages.map(({ id }, i) => ({ id: `p${i}`, messageId: id, sessionId, data: { type: 'text', text: `Conversation line ${i + 1}` } })),
  } }));
  await page.goto(`/session/${sessionId}`);
  // The lazy details panel narrows the thread when it loads; measure after it.
  if (width > 640) await expect(page.getByRole('tab', { name: 'Session changes', selected: false })).toBeVisible();

  const bar = page.getByRole('group', { name: 'Conversation actions' });
  const viewport = page.getByTestId('conversation-viewport');
  const firstLine = viewport.getByText('Conversation line 1', { exact: true });
  await expect(firstLine).toBeAttached({ timeout: 15_000 });
  await expect.poll(() => viewport.evaluate(el => el.scrollTop)).toBeGreaterThan(100);
  const toolbar = (await bar.boundingBox())!;
  await viewport.hover();
  await page.mouse.wheel(0, -10000);
  await expect(page.getByTestId('scroll-to-bottom')).toBeVisible();
  await expect.poll(() => viewport.evaluate(el => el.scrollTop)).toBe(0);
  const opening = (await firstLine.boundingBox())!;
  expect(opening.y).toBeGreaterThanOrEqual(toolbar.y + toolbar.height);

  // Bring the opening line level with the buttons, then hit-test to its left.
  const y = toolbar.y + toolbar.height / 2;
  await viewport.evaluate((el, top) => { el.scrollTop = top; }, opening.y + opening.height / 2 - y);
  const x = opening.x + 12;
  await expect.poll(() => firstLine.evaluate((el, point) => el.contains(document.elementFromPoint(point.x, point.y)), { x, y })).toBe(true);
  expect((await bar.boundingBox())!.y).toBe(toolbar.y);
  await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  const backdrop = await bar.getByTestId('conversation-action-buttons').evaluate(el => {
    const style = getComputedStyle(el, '::before');
    return { content: style.content, mask: style.maskImage, composite: style.maskComposite };
  });
  expect(backdrop.content).toBe('""');
  expect(backdrop.mask).toMatch(/linear-gradient\((?:to right|90deg),.*linear-gradient\((?:to top|0deg),/);
  expect(backdrop.composite).toContain('intersect');
  for (const button of await bar.getByRole('button').all()) {
    expect(await button.evaluate(el => getComputedStyle(el).backgroundColor)).toMatch(/^rgb\(/);
  }
});

test('a project-backed draft can explore files before sending a prompt', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1280, height: 850 });
  await page.goto(`/session/new?dir=${encodeURIComponent(MOCK_SESSION.directory)}&draftId=explore-before-send`);
  const bar = page.getByRole('group', { name: 'Conversation actions' });
  await bar.getByRole('button', { name: 'Explore' }).click({ timeout: 5000 });
  await expect(page.getByRole('dialog', { name: 'Explore' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(bar.getByRole('button', { name: 'Share' })).toHaveCount(0);
  await expect(bar.getByRole('button', { name: 'Session actions' })).toHaveCount(0);
});

test('printing hides the action bar but preserves conversation content', async ({ mockedPage: page }) => {
  const text = 'Keep this conversation in the printed transcript.';
  const sessionId = MOCK_SESSION.id;
  await page.route(new RegExp(`/api/session/${sessionId}(\\?|$)`), route => route.fulfill({ json: {
    session: MOCK_SESSION,
    messages: [{ id: 'm', sessionId, timeCreated: 2000, data: { role: 'user', time: { created: 2000 } } }],
    parts: [{ id: 'p', messageId: 'm', sessionId, data: { type: 'text', text } }],
    totalMessages: 1,
  } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const bar = page.getByRole('group', { name: 'Conversation actions' });
  const thread = page.getByText(text, { exact: true });
  await expect(bar).toBeVisible();
  await expect(thread).toBeVisible();
  await page.emulateMedia({ media: 'print' });
  await expect(bar).toBeHidden();
  await expect(thread).toBeVisible();
});

test('session actions menu overrides collapse agent activity in the live thread', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1280, height: 850 });
  const sessionId = MOCK_SESSION.id;
  const assistant = (id: string, created: number, finish: string) => ({ id, sessionId, timeCreated: created, data: {
    role: 'assistant', finish, time: { created, completed: created + 90_000 },
  } });
  await page.route(new RegExp(`/api/session/${sessionId}(\\?|$)`), route => route.fulfill({ json: {
    session: MOCK_SESSION,
    messages: [
      { id: 'u1', sessionId, timeCreated: 1000, data: { role: 'user', time: { created: 1000 } } },
      assistant('a1', 2000, 'tool-calls'),
      assistant('a2', 100_000, 'stop'),
    ],
    parts: [
      { id: 'u1p', messageId: 'u1', sessionId, data: { type: 'text', text: 'Do the work' } },
      { id: 'a1t', messageId: 'a1', sessionId, data: { type: 'tool', tool: 'bash', callID: 'b1',
        state: { status: 'completed', input: { command: 'echo working' }, output: 'ok' } } },
      { id: 'a2t', messageId: 'a2', sessionId, data: { type: 'text', text: 'Final answer marker' } },
    ],
    totalMessages: 3,
  } }));
  await page.goto(`/session/${sessionId}`);
  const thread = page.getByTestId('conversation-viewport');
  const worked = thread.getByText(/^Worked for /);
  const menu = page.getByRole('button', { name: 'Session actions' });
  const toggle = page.getByRole('menuitemcheckbox', { name: 'Collapse agent activity' });
  await expect(thread.getByText('Final answer marker')).toBeVisible();
  await expect(worked).toHaveCount(0);

  await menu.click();
  await expect(toggle).toHaveAttribute('aria-checked', 'false');
  await toggle.click();
  await expect(worked).toBeVisible();

  // The override is saved for this browser and survives a reload.
  await page.reload();
  await expect(thread.getByText('Final answer marker')).toBeVisible();
  await expect(worked).toBeVisible();
  await menu.click();
  await expect(toggle).toHaveAttribute('aria-checked', 'true');
  await toggle.click();
  await expect(worked).toHaveCount(0);
});
