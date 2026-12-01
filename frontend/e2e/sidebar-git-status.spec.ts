import { test, expect, MOCK_SESSION, MOCK_SESSION_2 } from './fixtures';

test('Git status indicators align at the end of sidebar rows', async ({ mockedPage: page }) => {
  const second = { ...MOCK_SESSION_2, directory: '/home/user/projects/another-app' };
  await page.route('/api/sessions*', route => route.fulfill({ json: [MOCK_SESSION, second] }));
  await page.route('/api/git/info*', route => route.fulfill({ json: {
    [MOCK_SESSION.directory]: { branch: 'main', dirty: true, ahead: 0, behind: 0 },
    [second.directory]: { branch: 'feature/a-longer-branch-name', dirty: true, ahead: 1, behind: 2 },
  } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);

  const sidebar = page.getByTestId('session-sidebar');
  const firstRow = sidebar.getByRole('button', { name: /Fix the login bug/ });
  const secondRow = sidebar.getByRole('button', { name: /Refactor auth module/ });
  const firstStatus = firstRow.getByRole('img', { name: 'Uncommitted changes' });
  const secondStatus = secondRow.getByRole('img', { name: 'Uncommitted changes · 1 unpushed commit' });
  const behind = secondRow.getByTitle('2 commits behind upstream (not yet pulled)');
  await expect(firstStatus).toBeVisible();
  await expect(secondStatus).toBeVisible();
  const firstBox = (await firstStatus.boundingBox())!;
  const secondBox = (await secondStatus.boundingBox())!;
  const behindBox = (await behind.boundingBox())!;
  expect(firstBox.x + firstBox.width).toBeCloseTo(secondBox.x + secondBox.width);
  expect(behindBox.x + behindBox.width).toBeLessThan(secondBox.x);
});

test('a session preview does not replace the Git hint after a sustained hover', async ({ mockedPage: page }) => {
  await page.route('/api/git/info*', route => route.fulfill({ json: {
    [MOCK_SESSION.directory]: { branch: 'main', dirty: true, ahead: 1, behind: 0 },
  } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const row = page.getByTestId('session-sidebar').getByRole('button', { name: /Fix the login bug/ });
  const gitStatus = row.getByRole('img', { name: 'Uncommitted changes · 1 unpushed commit' });
  await expect(gitStatus).toBeVisible();
  await page.clock.install();
  const hint = page.getByRole('tooltip').filter({ hasText: 'Uncommitted changes · 1 unpushed commit' });

  await gitStatus.hover();
  await expect(hint).toBeVisible();
  await page.clock.runFor(450);
  await expect(hint).toBeVisible();
  await expect(page.getByTestId('sidebar-session-preview')).toBeHidden();
});
