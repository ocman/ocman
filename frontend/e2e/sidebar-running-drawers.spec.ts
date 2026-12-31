import { test, expect, MOCK_SESSION } from './fixtures';


test('same-ID owner navigation highlights and opens the selected category only', async ({ mockedPage: page }) => {
  const local = { ...MOCK_SESSION, title: 'Local Factory work', factoryAttemptId: 'attempt', status: 'busy' };
  const remote = { ...MOCK_SESSION, platform: 'r-box:opencode', remoteId: 'box', title: 'Remote routine work', routineId: 'routine', status: 'busy' };
  await page.route('/api/sessions*', route => route.fulfill({ json: [local, remote] }));
  await page.route(new RegExp(`/api/session/${local.id}(\\?|$)`), route => route.fulfill({ json: {
    session: new URL(route.request().url()).searchParams.get('platform') === remote.platform ? remote : local,
    messages: [], parts: [], totalMessages: 0,
  } }));
  await page.goto(`/session/${local.id}?platform=${encodeURIComponent(remote.platform)}`);
  const sidebar = page.getByTestId('session-sidebar');
  const factory = sidebar.getByRole('button', { name: 'Factory 1', exact: true });
  const routines = sidebar.getByRole('button', { name: 'Routines 1', exact: true });
  await expect(routines).toHaveAttribute('aria-current', 'true');
  await expect(routines).toHaveAttribute('aria-expanded', 'true');
  await expect(factory).not.toHaveAttribute('aria-current', 'true');
  await expect(factory).toHaveAttribute('aria-expanded', 'false');
  await routines.click();
  await factory.click();
  await sidebar.getByText(local.title).click();
  await expect(factory).toHaveAttribute('aria-current', 'true');
  await expect(routines).not.toHaveAttribute('aria-current', 'true');
  await expect(routines).toHaveAttribute('aria-expanded', 'false');
  await routines.click();
  await sidebar.getByText(remote.title).click();
  await expect(routines).toHaveAttribute('aria-current', 'true');
  await expect(factory).not.toHaveAttribute('aria-current', 'true');
  await expect(sidebar.locator('[data-session-key][aria-selected="true"]')).toHaveCount(1);
});

for (const [label, origin] of [
  ['Routines', { routineId: 'run' }],
  ['Factory', { factoryAttemptId: 'attempt' }],
  ['Plugins', { origin: 'plugin' }],
] as const) {
  test(`selected and pinned ${label} sessions stay in their highlighted category`, async ({ mockedPage: page }) => {
    const selected = { ...MOCK_SESSION, ...origin, title: 'Selected automated work', backgroundTaskCount: 1 };
    const pinned = { ...MOCK_SESSION, id: 'pinned-child', parentId: selected.id, title: 'Pinned automated child', pinned: true, status: 'busy' };
    await page.route('/api/sessions*', route => route.fulfill({ json: [selected, pinned] }));
    await page.goto(`/session/${selected.id}`);
    const sidebar = page.getByTestId('session-sidebar');
    const toggle = sidebar.getByRole('button', { name: `${label} 2`, exact: true });
    await expect(toggle).toHaveAttribute('aria-current', 'true');
    await expect(toggle).toHaveAttribute('aria-expanded', 'true');
    const category = sidebar.getByRole('region', { name: `${label} 2`, exact: true });
    await expect(category.getByText(selected.title)).toBeVisible();
    await expect(category.getByText(pinned.title)).toBeVisible();
    await expect(category.locator('[aria-selected="true"]')).toHaveCount(1);
    await expect(sidebar.getByText(selected.title)).toHaveCount(1);
    await expect(sidebar.getByText(pinned.title)).toHaveCount(1);
    await toggle.click();
    await expect(toggle).toHaveAttribute('aria-current', 'true');
    await expect(sidebar.getByText(selected.title)).toHaveCount(0);
    await expect(sidebar.getByText(pinned.title)).toHaveCount(0);
  });
}

const rows = [
  { ...MOCK_SESSION, status: 'done', seen: true, title: 'Sidebar filter redesign' },
  { ...MOCK_SESSION, id: 'archive', status: 'busy', archived: true, title: 'Deploy hotfix' },
  { ...MOCK_SESSION, id: 'archive-child', parentId: 'archive', status: 'busy', archived: true, title: 'Rebuild search index' },
  { ...MOCK_SESSION, id: 'routine', status: 'busy', routineId: 'nightly', title: 'Nightly checks' },
  { ...MOCK_SESSION, id: 'plugin', status: 'busy', origin: 'plugin', title: 'Review pull request' },
  { ...MOCK_SESSION, id: 'done', status: 'done', archived: true, title: 'Finished archive' },
  { ...MOCK_SESSION, id: 'snoozed', status: 'done', archived: true, snoozedUntil: 9999999999999, title: 'Resume tomorrow' },
];

test('automated sessions stay in their drawers', async ({ mockedPage: page }) => {
  const automated = [
    rows[3], rows[4],
    { ...MOCK_SESSION, id: 'factory', status: 'busy', factoryAttemptId: 'attempt', title: 'Factory implementation' },
  ];
  await page.route('/api/sessions*', route => route.fulfill({ json: [rows[0], ...automated] }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const sidebar = page.getByTestId('session-sidebar');
  await expect(sidebar.getByText(rows[0].title)).toBeVisible();
  const drawers = sidebar.getByRole('group', { name: 'Session drawers' });
  for (const [index, label] of ['Routines', 'Plugins', 'Factory'].entries()) {
    const title = automated[index].title;
    await expect(sidebar.getByText(title)).toHaveCount(0);
    await drawers.getByRole('button', { name: `${label} 1`, exact: true }).click();
    await expect(drawers.getByText(title)).toBeVisible();
    await expect(sidebar.getByText(title)).toHaveCount(1);
  }
});

test('muted drawers share search, open independently and keep rows unindented', async ({ mockedPage: page }, testInfo) => {
  await page.route('/api/sessions*', route => route.fulfill({ json: rows }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const sidebar = page.getByTestId('session-sidebar');
  const drawers = sidebar.getByRole('group', { name: 'Session drawers' });
  const archive = drawers.getByRole('button', { name: 'Background 2', exact: true });
  const routines = drawers.getByRole('button', { name: 'Routines 1', exact: true });
  const plugins = drawers.getByRole('button', { name: 'Plugins 1', exact: true });
  const snoozed = drawers.getByRole('button', { name: 'Snoozed 1', exact: true });
  await expect(archive).toHaveAttribute('aria-expanded', 'false');
  await expect(drawers.getByText('Deploy hotfix')).not.toBeVisible();
  await expect(archive).toHaveCSS('color', 'rgb(108, 112, 134)');
  await sidebar.screenshot({ path: testInfo.outputPath('drawers-closed.png') });
  await archive.focus();
  await page.keyboard.press('Enter');
  await routines.click();
  await plugins.click();
  await expect(drawers.getByText('Deploy hotfix')).toBeVisible();
  await expect(drawers.getByText('Nightly checks')).toBeVisible();
  const first = await drawers.getByRole('button').filter({ hasText: 'Deploy hotfix' }).boundingBox();
  const child = await drawers.getByRole('button').filter({ hasText: 'Rebuild search index' }).boundingBox();
  expect(first?.x).toBe(child?.x);
  await sidebar.screenshot({ path: testInfo.outputPath('drawers-open.png') });
  await snoozed.click();
  await expect(drawers.getByText('Resume tomorrow')).toBeVisible();
  await sidebar.getByRole('searchbox', { name: 'Search sessions' }).fill('Deploy hotfix');
  await expect(archive).toHaveCount(0);
  await expect(drawers.getByRole('button', { name: 'Background 1', exact: true })).toHaveAttribute('aria-expanded', 'true');
  await expect(routines).toHaveCount(0);
  await expect(plugins).toHaveCount(0);
  await expect(snoozed).toHaveCount(0);
  await expect(drawers.getByText('Deploy hotfix')).toBeVisible();
  await sidebar.getByRole('searchbox', { name: 'Search sessions' }).fill('no matching sessions');
  await expect(drawers).toHaveCount(0);
  await sidebar.getByRole('searchbox', { name: 'Search sessions' }).fill('');
  await drawers.getByRole('button').filter({ hasText: 'Deploy hotfix' }).click();
  await expect(page).toHaveURL(/\/session\/archive$/);
});


test('a drawer title stays in place while its sessions scroll', async ({ mockedPage: page }) => {
  const background = Array.from({ length: 20 }, (_, index) => ({
    ...MOCK_SESSION, id: `background-${index}`, status: 'busy', archived: true, title: `Background work ${index}`,
  }));
  await page.route('/api/sessions*', route => route.fulfill({ json: [rows[0], ...background] }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const drawers = page.getByTestId('session-sidebar').getByRole('group', { name: 'Session drawers' });
  const toggle = drawers.getByRole('button', { name: 'Background 20', exact: true });
  await toggle.click();
  await expect(drawers.getByText('Background work 0', { exact: true })).toBeVisible();
  await drawers.evaluate(element => { element.scrollTop = 300; });
  await expect.poll(() => drawers.evaluate(element => element.scrollTop)).toBe(300);
  const top = (await drawers.boundingBox())!.y;
  expect(Math.abs((await toggle.boundingBox())!.y - top)).toBeLessThanOrEqual(1);
  // Rows must neither cover the title nor show through it, also on hover.
  await toggle.hover();
  await expect(toggle).toHaveCSS('background-color', /^(rgb\(|color\(srgb [\d.]+ [\d.]+ [\d.]+\))/);
  await toggle.click();
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
});

test('a row focused from the keyboard is not hidden behind the drawer title', async ({ mockedPage: page }) => {
  const background = Array.from({ length: 20 }, (_, index) => ({
    ...MOCK_SESSION, id: `background-${index}`, status: 'busy', archived: true, title: `Background work ${index}`,
  }));
  await page.route('/api/sessions*', route => route.fulfill({ json: [rows[0], ...background] }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const drawers = page.getByTestId('session-sidebar').getByRole('group', { name: 'Session drawers' });
  const toggle = drawers.getByRole('button', { name: 'Background 20', exact: true });
  await toggle.click();
  const items = drawers.locator('[data-session-key]');
  await expect(items).toHaveCount(20);
  await items.nth(10).focus();
  // Put the focused row at the top, so the previous one is out of view.
  await items.nth(10).evaluate(element => {
    const scroller = element.closest('[role="group"]')!;
    scroller.scrollTop += element.getBoundingClientRect().top - scroller.getBoundingClientRect().top - 30;
  });
  await page.keyboard.press('Shift+Tab');
  await expect(items.nth(9)).toBeFocused();
  const title = (await toggle.boundingBox())!;
  await expect.poll(async () => (await items.nth(9).boundingBox())!.y).toBeGreaterThanOrEqual(title.y + title.height - 1);
});
