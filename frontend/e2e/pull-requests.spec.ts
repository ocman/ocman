import { test, expect } from './fixtures';

const day = 86_400_000;
const passed = { state: 'success', failed: [], total: 6, done: 6 };
const local = (id: string, title: string, watching = false) => ({ platform: 'opencode', sessionId: id, title, directory: '/Users/me/code/viewer', remoteId: 'local', watching, reachable: true });
const box = (id: string, title: string) => ({ ...local(id, title), platform: 'r-box:opencode', remoteId: 'box', remoteName: 'Workstation', directory: '/home/me/code/viewer' });
const row = (repo: string, number: number, title: string, age: number, pr: object, checks: object | undefined, sessions: object[], nextStep: string) => ({
  remote: { remote: 'origin', host: 'github.com', type: 'github', repo }, number, checks, sessions, nextStep,
  pr: { number, title, status: 'open', author: 'me', url: `https://github.com/${repo}/pull/${number}`, updatedAt: new Date(Date.now() - age).toISOString(), createdAt: '', labels: [], mergeable: true, headSha: 'abc', branch: 'topic', ...pr },
});
const pullRequests = [
  row('acme/viewer', 412, 'Keep the selected region when the image reloads', day / 12, {}, { state: 'failure', failed: ['e2e', 'lint'], total: 6, done: 6 }, [local('s1', 'Region selection'), box('s2', 'Investigate the flaky region test'), local('s3', 'Review follow-up')], 'needs'),
  row('acme/api', 88, 'Stream large exports instead of buffering them', day / 4, { mergeable: false }, passed, [box('s4', 'Export memory use')], 'needs'),
  row('acme/viewer', 409, 'Add keyboard shortcuts for layer visibility', day / 3, {}, passed, [local('s5', 'Layer shortcuts', true)], 'ready'),
  row('acme/docs', 31, 'Explain how tokens are stored', day, {}, { state: 'pending', failed: [], total: 4, done: 1 }, [local('s6', 'Token storage docs')], 'waiting'),
  row('acme/api', 85, 'Try a smaller connection pool', 2 * day, { status: 'draft' }, passed, [local('s7', 'Connection pool experiment'), local('s8', 'Pool benchmarks')], 'waiting'),
  row('acme/viewer', 351, 'Replace the color picker', 40 * day, {}, passed, [local('s9', 'Color picker')], 'stale'),
];

for (const [name, width, height] of [['desktop', 1360, 860], ['phone', 390, 844]] as const) {
  test(`finds the sessions of a shared pull request on ${name}`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height });
    await page.route('/api/pull-requests*', (route) => route.fulfill({ json: { pullRequests, unavailableMachines: [], refreshing: false } }));
    const host = { remoteId: 'local', remoteName: 'This machine', capabilities: {} };
    await page.route('/api/capabilities', (route) => route.fulfill({ json: { hosts: [host, { ...host, remoteId: 'box', remoteName: 'Workstation' }], platforms: [] } }));
    await page.goto('/pull-requests');
    await expect(page.getByRole('region', { name: 'Ready to merge' }).getByRole('button', { name: 'Merge acme/viewer#409' })).toBeVisible({ timeout: 15_000 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);

    expect((await page.getByLabel('Search pull requests').boundingBox())!.width).toBeGreaterThan(200);

    const trigger = page.getByRole('button', { name: '3 sessions for acme/viewer#412' });
    const dialog = page.getByRole('dialog', { name: 'Sessions for acme/viewer#412' });
    if (name === 'desktop') {
      await trigger.hover();
      await expect(dialog).toBeVisible();
      await page.mouse.move(5, height - 5);
      await expect(dialog).toBeHidden();
      await trigger.focus();
      await page.keyboard.press('Enter');
    } else await trigger.click();
    await expect(dialog.getByRole('link')).toHaveCount(3);
    await expect(dialog.getByRole('link', { name: 'Investigate the flaky region test' })).toContainText('Workstation');
    const bounds = (await dialog.boundingBox())!;
    expect(bounds.x).toBeGreaterThanOrEqual(0);
    expect(bounds.x + bounds.width).toBeLessThanOrEqual(width);
    if (process.env.SHOTS) {
      await page.evaluate(() => document.fonts.ready);
      await page.screenshot({ path: `${process.env.SHOTS}/page-${name}.png` });
    }
    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
    await expect(trigger).toBeFocused();
    await trigger.click();
    await dialog.getByRole('link', { name: 'Investigate the flaky region test' }).click();
    await expect(page).toHaveURL(/\/session\/s2\?platform=r-box/);
  });
}

test('hides pull requests from a browser without local access', async ({ mockedPage: page }) => {
  await page.route('/api/capabilities', (route) => route.fulfill({ json: { localAccess: false, hosts: [], platforms: [] } }));
  await page.goto('/pull-requests');
  await expect(page.getByText('Pull requests need local access')).toBeVisible({ timeout: 15_000 });
  const navigation = page.getByRole('navigation', { name: 'Main navigation' });
  await expect(navigation.getByRole('link', { name: 'Routines' })).toBeVisible();
  await expect(navigation.getByRole('link', { name: 'Pull requests' })).toHaveCount(0);
});
