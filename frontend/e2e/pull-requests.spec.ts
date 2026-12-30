import { test, expect } from './fixtures';

const day = 86_400_000;
const passed = { state: 'success', failing: 0, total: 6, done: 6 };
const local = (id: string, title: string, watching = false) => ({ platform: 'opencode', sessionId: id, title, directory: '/Users/me/code/viewer', remoteId: 'local', watching, reachable: true });
const box = (id: string, title: string) => ({ ...local(id, title), platform: 'r-box:opencode', remoteId: 'box', remoteName: 'Workstation', directory: '/home/me/code/viewer' });
const row = (repo: string, number: number, title: string, age: number, pr: object, checks: object | undefined, sessions: object[], nextStep: string) => ({
  remote: { remote: 'origin', host: 'github.com', type: 'github', repo }, number, checks, sessions, nextStep,
  pr: { number, title, status: 'open', author: 'me', url: `https://github.com/${repo}/pull/${number}`, updatedAt: new Date(Date.now() - age).toISOString(), createdAt: '', labels: [], mergeable: true, headSha: 'abc', branch: 'topic', ...pr },
});
const pullRequests = [
  row('acme/viewer', 412, 'Keep the selected region when the image reloads', day / 12, {}, { state: 'failure', failing: 2, total: 6, done: 6 }, [local('s1', 'Region selection'), box('s2', 'Investigate the flaky region test'), local('s3', 'Review follow-up')], 'needs'),
  row('acme/api', 88, 'Stream large exports instead of buffering them', day / 4, { mergeable: false }, passed, [box('s4', 'Export memory use')], 'needs'),
  row('acme/viewer', 409, 'Add keyboard shortcuts for layer visibility', day / 3, {}, passed, [local('s5', 'Layer shortcuts', true)], 'ready'),
  row('acme/docs', 31, 'Explain how tokens are stored', day, {}, { state: 'pending', failing: 0, total: 4, done: 1 }, [local('s6', 'Token storage docs')], 'waiting'),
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

    await page.route('/api/session/s1/pull-request-checks*', (route) => route.fulfill({ json: { state: 'failure', checks: [{ name: 'build', state: 'success' }, { name: 'lint', state: 'failure' }, { name: 'e2e', state: 'failure' }] } }));
    const status = page.getByRole('button', { name: '2 checks failing. Show checks for acme/viewer#412' });
    const checks = page.getByRole('dialog', { name: 'Checks for acme/viewer#412' });
    if (name === 'desktop') await status.hover(); else await status.click();
    await expect(checks.getByRole('listitem')).toHaveText([/lint/, /e2e/, /build/]);
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/checks-${name}.png` });
    if (name === 'desktop') await page.mouse.move(5, height - 5); else await page.keyboard.press('Escape');
    await expect(checks).toBeHidden();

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

for (const [name, width, height] of [['desktop', 1360, 860], ['phone', 390, 844]] as const) {
  test(`starts a session that resolves conflicts on ${name}`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height });
    await page.route('/api/pull-requests*', (route) => route.fulfill({ json: { pullRequests, unavailableMachines: [], refreshing: false } }));
    const entry = (model: string) => ({ provider: 'acme', model, platform: 'opencode', isAvailable: true, reasoning: ['low', 'high'] });
    await page.route('/api/sessions/prepare', (route) => route.fulfill({ json: { platform: 'r-box:opencode', agents: [], commands: [], models: { hasProviders: true, models: [entry('fast'), entry('smart')] } } }));
    let sent: unknown;
    await page.route('/api/project/handle', (route) => {
      sent = route.request().postDataJSON();
      return route.fulfill({ json: { childSessionId: 'fix', mode: 'worktree', platform: 'r-box:opencode', remoteId: 'box' } });
    });
    await page.goto('/pull-requests');
    const actions = page.getByRole('button', { name: 'Actions for acme/api#88' });
    await actions.click({ timeout: 15_000 });
    await expect(page.getByRole('menuitem', { name: 'Fix failing checks' })).toBeDisabled();
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/menu-${name}.png` });
    await page.getByRole('menuitem', { name: 'Resolve conflicts' }).click();
    const dialog = page.getByRole('dialog', { name: 'Resolve conflicts' });
    await dialog.getByRole('combobox', { name: 'Model' }).click();
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/models-${name}.png` });
    await dialog.getByRole('option', { name: 'smart' }).click();
    await page.keyboard.press('Escape');
    await dialog.getByLabel('Additional instructions').fill('Keep both exporters.');
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/dialog-${name}.png` });
    await dialog.getByRole('button', { name: 'Start session' }).click();
    await expect(page.getByRole('link', { name: 'Open session' })).toHaveAttribute('href', '/session/fix?platform=r-box%3Aopencode');
    expect(sent).toMatchObject({ dir: '/home/me/code/viewer', remoteId: 'box', action: 'conflicts', model: 'acme/smart', intent: 'Keep both exporters.' });
    await expect(actions).toBeFocused();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/done-${name}.png` });
  });
}

for (const [name, width, height] of [['desktop', 1360, 860], ['phone', 390, 844]] as const) {
  test(`unlinks a pull request from all sessions on ${name}`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height });
    let rows = pullRequests;
    let sent: unknown;
    await page.route('/api/pull-requests*', (route) => route.fulfill({ json: { pullRequests: rows, unavailableMachines: [], refreshing: false } }));
    await page.route('/api/pull-requests/unlink', (route) => {
      sent = route.request().postDataJSON();
      rows = rows.filter(({ number }) => number !== 412);
      return route.fulfill({ json: { failedMachines: [] } });
    });
    await page.goto('/pull-requests');
    const button = page.getByRole('button', { name: 'Unlink acme/viewer#412' });
    await button.click({ timeout: 15_000 });
    const dialog = page.getByRole('dialog', { name: 'Unlink PR #412?' });
    await expect(dialog).toContainText('all 3 sessions');
    await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused();
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/unlink-${name}.png` });
    await dialog.getByRole('button', { name: 'Cancel' }).click();
    expect(sent).toBeUndefined();
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/rows-${name}.png` });
    await button.click();
    await dialog.getByRole('button', { name: 'Unlink PR' }).click();
    await expect(button).toHaveCount(0);
    expect(sent).toEqual({ remote: { host: 'github.com', type: 'github', repo: 'acme/viewer' }, number: 412 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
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
