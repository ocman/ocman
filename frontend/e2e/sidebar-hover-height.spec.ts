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
  await expect(preview).toHaveCSS('box-shadow', 'rgba(0, 0, 0, 0.25) 0px 2px 6px 0px, rgba(0, 0, 0, 0.45) 0px 8px 24px 0px');
  const sidebarBounds = (await sidebar.boundingBox())!;
  const cardBounds = (await preview.boundingBox())!;
  expect(cardBounds.x).toBeGreaterThanOrEqual(sidebarBounds.x + sidebarBounds.width);
  await preview.hover();
  await expect(preview).toBeVisible();
  await page.mouse.move(1000, 0);
  await expect(preview).toBeHidden();
});

test('session preview refreshes linked PRs and opens the forge page', async ({ mockedPage: page, browserName }) => {
  const url = 'https://code.example.com/team/repo/pulls/42';
  await page.context().route(url, route => route.fulfill({ body: 'Forge pull request' }));
  await page.route(`/api/session/${MOCK_SESSION.id}/pull-requests?*`, route => {
    const snapshot = new URL(route.request().url()).searchParams.has('snapshot');
    return route.fulfill({ json: { pullRequests: [{
      number: 42, pr: { title: 'Ship the fix', url, status: snapshot ? 'open' : 'merged' },
      remote: { host: 'code.example.com', repo: 'team/repo' },
    }] } });
  });
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const row = page.getByTestId('session-sidebar').getByRole('button', { name: /Fix the login bug/ });
  const preview = page.getByTestId('sidebar-session-preview');
  const pr = preview.getByRole('link', { name: '#42 Ship the fix' });
  // WebKit's default Tab behavior depends on the system keyboard navigation setting.
  if (browserName === 'chromium') {
    await row.focus();
    await expect(pr).toBeVisible();
    // Row actions can precede the PR link in the tab order.
    for (let i = 0; i < 4; i++) {
      await page.keyboard.press('Tab');
      if (await pr.evaluate(link => link === document.activeElement)) break;
    }
    await expect(pr).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(row).toBeFocused();
    await expect(preview).toBeHidden();
  }
  await row.hover();
  await expect(preview.getByRole('img', { name: 'PR status: Merged' })).toBeVisible();
  const [popup] = await Promise.all([page.waitForEvent('popup'), pr.click()]);
  await expect(popup).toHaveURL(url);
  await expect(page).toHaveURL(new RegExp(`/session/${MOCK_SESSION.id}`));
});

test('PR status keeps its space when the last-known question mark disappears', async ({ mockedPage: page }) => {
  let finishRefresh!: () => void;
  const refreshing = new Promise<void>(resolve => { finishRefresh = resolve; });
  let liveReads = 0;
  await page.route(`/api/session/${MOCK_SESSION_2.id}/pull-requests?*`, async route => {
    if (!new URL(route.request().url()).searchParams.has('snapshot') && ++liveReads > 1) await refreshing;
    await route.fulfill({ json: { pullRequests: [{
      number: 42, pr: { title: 'Ship the fix', url: 'https://code.example.com/team/repo/pulls/42', status: 'merged' },
      remote: { host: 'code.example.com', repo: 'team/repo' },
    }] } });
  });
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const row = page.getByTestId('session-sidebar').getByRole('button', { name: /Refactor auth module/ });
  await row.hover();
  const preview = page.getByTestId('sidebar-session-preview');
  const fresh = preview.getByRole('img', { name: 'PR status: Merged', exact: true });
  await expect(fresh).toBeVisible();
  await page.evaluate(async () => { await document.fonts.ready; });
  await page.keyboard.press('Escape');
  await page.mouse.move(1000, 0);
  await expect(preview).toBeHidden();
  await row.hover();
  const stale = preview.getByRole('img', { name: 'PR status: Merged, Last known', exact: true });
  await expect(stale).toHaveText('Merged?');
  const before = (await stale.boundingBox())!;

  finishRefresh();
  await expect(fresh).toHaveText('Merged');
  expect(await fresh.boundingBox()).toMatchObject({ x: before.x, width: before.width });
});

test('switches between open session previews without another dwell', async ({ mockedPage: page }) => {
  await page.route('/api/git/info*', route => route.fulfill({ json: {
    [MOCK_SESSION_2.directory]: { branch: 'main', dirty: true, ahead: 1, behind: 0 },
  } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const sidebar = page.getByTestId('session-sidebar');
  const first = sidebar.getByRole('button', { name: /Fix the login bug/ });
  const second = sidebar.getByRole('button', { name: /Refactor auth module/ });
  const secondTitle = second.getByText('Refactor auth module', { exact: true });
  const gitStatus = second.getByRole('img', { name: 'Uncommitted changes · 1 unpushed commit' });
  const preview = page.getByTestId('sidebar-session-preview');
  await expect(gitStatus).toBeVisible();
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

  await gitStatus.hover();
  await page.clock.runFor(300);
  await expect(page.getByRole('tooltip').filter({ hasText: 'Uncommitted changes' })).toBeVisible();
  await secondTitle.hover();
  await page.clock.runFor(350);
  await expect(preview).toBeHidden();

  await page.mouse.move(1000, 0);
  await second.hover();
  await page.clock.runFor(349);
  await expect(preview).toBeHidden();
  await page.clock.runFor(1);
  await expect(preview).toHaveText(/Refactor auth module/);

  await first.hover();
  await expect(preview).toHaveText(/Fix the login bug/);
  // Let the instantly opened card position itself before crossing the gap.
  await page.clock.runFor(32);
  await preview.hover();
  await expect(preview).toHaveText(/Fix the login bug/);
  await page.mouse.move(1000, 0, { steps: 4 });
  await expect(preview).toBeHidden();
  await first.hover();
  await expect(preview).toBeHidden();
  await page.clock.runFor(350);
  await expect(preview).toHaveText(/Fix the login bug/);
});
