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
