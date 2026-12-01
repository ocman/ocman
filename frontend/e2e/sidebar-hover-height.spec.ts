import { test, expect, MOCK_SESSION, MOCK_SESSION_2 } from './fixtures';

test('child session keeps its height and following rows in place on hover and focus', async ({ mockedPage: page }) => {
  const child = { ...MOCK_SESSION_2, status: 'busy', parentId: MOCK_SESSION.id, sourceChild: true };
  const sibling = { ...child, id: 'sess-child-sibling', title: 'Following child' };
  await page.route('/api/sessions*', route => route.fulfill({ json: [MOCK_SESSION, child, sibling] }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const sidebar = page.getByTestId('session-sidebar');
  const row = sidebar.getByRole('button', { name: /Refactor auth module/ });
  const following = sidebar.getByRole('button', { name: /Following child/ });
  await expect(row).toBeVisible();
  await expect(following).toBeVisible();
  await page.mouse.move(1000, 0);
  const before = (await row.boundingBox())!;
  const followingBefore = (await following.boundingBox())!;
  await row.hover();
  await expect(row.getByRole('button', { name: 'Snooze conversation' })).toBeVisible();
  expect((await row.boundingBox())!.height).toBe(before.height);
  expect((await following.boundingBox())!.y).toBe(followingBefore.y);
  await page.mouse.move(1000, 0);
  await row.focus();
  await expect(row.getByRole('button', { name: 'Snooze conversation' })).toBeVisible();
  await row.getByRole('button', { name: 'Snooze conversation' }).focus();
  await expect(row.getByRole('button', { name: 'Snooze conversation' })).toBeFocused();
  expect((await row.boundingBox())!.height).toBe(before.height);
  expect((await following.boundingBox())!.y).toBe(followingBefore.y);
});

test('session preview sits beside the sidebar and stays open when hovered', async ({ mockedPage: page }) => {
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const sidebar = page.getByTestId('session-sidebar');
  const row = sidebar.getByRole('button', { name: /Refactor auth module/ });
  await row.hover();
  const preview = page.getByTestId('sidebar-session-preview');
  await expect(preview).toBeVisible();
  const sidebarBounds = (await sidebar.boundingBox())!;
  const cardBounds = (await preview.boundingBox())!;
  expect(cardBounds.x).toBeGreaterThanOrEqual(sidebarBounds.x + sidebarBounds.width);
  await preview.hover();
  await expect(preview).toBeVisible();
  await page.mouse.move(1000, 0);
  await expect(preview).toBeHidden();
});

test('switches between open session previews without another dwell', async ({ mockedPage: page }) => {
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const sidebar = page.getByTestId('session-sidebar');
  const first = sidebar.getByRole('button', { name: /Fix the login bug/ });
  const second = sidebar.getByRole('button', { name: /Refactor auth module/ });
  const preview = page.getByTestId('sidebar-session-preview');
  await expect(second).toBeVisible();
  await page.clock.install();
  await page.clock.pauseAt(new Date(Date.now() + 100));

  await first.hover();
  await page.clock.runFor(349);
  await expect(preview).toBeHidden();
  await page.clock.runFor(1);
  await expect(preview).toHaveText(/Fix the login bug/);
  await second.hover();
  await expect(preview).toHaveText(/Refactor auth module/, { timeout: 1000 });

  await page.keyboard.press('Escape');
  await expect(preview).toBeHidden();
  await second.hover({ position: { x: 24, y: 12 } });
  await page.clock.runFor(350);
  await expect(preview).toBeHidden();

  await page.mouse.move(1000, 0);
  await second.hover();
  await page.clock.runFor(349);
  await expect(preview).toBeHidden();
  await page.clock.runFor(1);
  await expect(preview).toHaveText(/Refactor auth module/);

  // Let the card position itself before testing its pointer grace area.
  await page.clock.runFor(32);
  await page.mouse.move(1000, 0, { steps: 4 });
  await expect(preview).toBeHidden();
  await first.hover();
  await expect(preview).toBeHidden();
  await page.clock.runFor(350);
  await expect(preview).toHaveText(/Fix the login bug/);
});
