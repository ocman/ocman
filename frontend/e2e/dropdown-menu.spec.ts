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

  const trigger = bar.getByRole('button', { name: 'Share', exact: true });
  await trigger.click();
  const dialog = page.getByRole('dialog', { name: 'Public share link' });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Create share link' })).toBeFocused();
  await expect(page.getByRole('menu')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(trigger).toBeFocused();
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
