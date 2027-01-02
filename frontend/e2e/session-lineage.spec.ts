import { test, expect, MOCK_SESSION, MOCK_SESSION_2 } from './fixtures';

test('shows the session family, expands branches and navigates to a sibling', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const parent = { ...MOCK_SESSION_2, title: 'Implement authentication', status: 'done' };
  const current = { ...MOCK_SESSION, title: 'Build login flow', parentId: parent.id, status: 'waiting' };
  const research = { ...parent, id: 'research', title: 'Research providers', parentId: parent.id, timeCreated: current.timeCreated - 1 };
  const docs = { ...parent, id: 'docs', title: 'Update documentation', parentId: parent.id, timeCreated: current.timeCreated + 1 };
  const regression = { ...parent, id: 'regression', title: 'Write regression tests', parentId: current.id };
  const review = { ...parent, id: 'review', title: 'Review implementation', creator: { platform: current.platform, sessionId: current.id, createdAt: current.timeCreated }, status: 'waiting' };
  const rows = [parent, current, research, docs, regression, review];

  await page.route('/api/sessions*', route => route.fulfill({ json: rows.filter(row => row.id !== regression.id) }));
  await page.route(/\/api\/session\/[^/?]+(?:\?.*)?$/, route => {
    const id = new URL(route.request().url()).pathname.split('/').at(-1);
    return route.fulfill({ json: { session: rows.find(row => row.id === id), sessionTree: [parent, current, regression], messages: [], parts: [], totalMessages: 0 } });
  });

  await page.goto(`/session/${current.id}`);
  await page.getByRole('tab', { name: 'Lineage', exact: true }).click();
  const pane = page.getByRole('region', { name: 'Session lineage' });
  await expect(pane.getByRole('link', { name: /Build login flow/ })).toHaveAttribute('aria-current', 'page');
  await expect(pane.getByRole('link', { name: /Write regression tests/ })).toBeVisible();
  await expect(pane.getByRole('link', { name: /Review implementation/ })).toBeVisible();

  if (process.env.LINEAGE_SCREENSHOT) {
    await page.screenshot({ path: process.env.LINEAGE_SCREENSHOT, animations: 'disabled' });
  }

  await pane.getByRole('button', { name: 'Collapse Build login flow' }).click();
  await expect(pane.getByRole('link', { name: /Write regression tests/ })).toHaveCount(0);
  await pane.getByRole('button', { name: 'Expand Build login flow' }).click();
  await expect(pane.getByRole('link', { name: /Write regression tests/ })).toBeVisible();
  await pane.getByRole('link', { name: /Research providers/ }).click();
  await expect(page).toHaveURL(/\/session\/research$/);
  await expect(pane.getByRole('link', { name: /Research providers/ })).toHaveAttribute('aria-current', 'page');
});

test('colors PR references like their status icon', async ({ mockedPage: page }) => {
  const remote = { remote: 'origin', host: 'forge.example', type: 'forgejo', repo: 'acme/app' };
  const statuses = ['open', 'draft', 'merged', 'closed'];
  await page.route(`/api/session/${MOCK_SESSION.id}/pull-requests*`, route => route.fulfill({ json: {
    pullRequests: statuses.map((status, index) => ({
      platform: 'opencode', sessionId: MOCK_SESSION.id, remoteId: 'local', directory: MOCK_SESSION.directory, remote, number: index + 1, watching: false,
      pr: { number: index + 1, title: `PR ${status}`, status, url: `https://forge.example/acme/app/pulls/${index + 1}`, author: 'dev', branch: 'fix', baseBranch: 'main', createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z' },
    })),
  } }));

  await page.goto(`/session/${MOCK_SESSION.id}`);
  await page.getByRole('tab', { name: 'Lineage', exact: true }).click();
  const pane = page.getByRole('region', { name: 'Session lineage' });
  const colors: string[] = [];
  for (const [index, status] of statuses.entries()) {
    const link = pane.getByRole('link', { name: new RegExp(`#${index + 1}$`) });
    const icon = link.getByRole('img', { name: `PR status: ${status}`, exact: false });
    await expect(icon).toBeVisible();
    // Active PRs stay neutral until the forge confirms their head.
    await expect(icon).not.toHaveAttribute('data-pr-tone', 'unverified');
    const color = await icon.evaluate(element => getComputedStyle(element).color);
    await expect(link).toHaveCSS('color', color);
    colors.push(color);
  }
  const [open, draft, merged, closed] = colors;
  expect(draft).toBe(open);
  expect(new Set([open, merged, closed]).size).toBe(3);
});
