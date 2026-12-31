import { test, expect, MOCK_SESSION, makeCapabilitiesWithPort } from './fixtures';
import type { PlatformConnection } from '../src/lib/platformConnections';

const personal: PlatformConnection = { id: 'cnx_personal', kind: 'opencode', name: 'OpenCode Personal', configuration: 'existing', directory: '/config/personal', enabled: true, isDefault: true, status: 'ready' };
const work: PlatformConnection = { ...personal, id: 'cnx_work', name: 'OpenCode Work', directory: '/config/work', configuration: 'isolated', isDefault: false };
const platform = { id: 'opencode', label: 'OpenCode', existingDirectory: personal.directory, supportsIsolation: true, isolationNote: 'Separate configuration' };

test('a failed disabled account remains removable beside healthy selectable accounts', async ({ mockedPage: page }) => {
  const broken: PlatformConnection = { ...work, id: 'cnx_broken', name: 'Broken account', enabled: false, status: 'error' };
  let connections = [personal, work, broken];
  const capabilities = makeCapabilitiesWithPort();
  capabilities.platforms = [personal, work].map(connection => ({ ...capabilities.platforms[0], id: connection.id, kind: connection.kind, displayName: connection.name }));
  await page.route('**/api/capabilities', route => route.fulfill({ json: capabilities }));
  await page.route('**/api/platform-connections**', route => {
    if (route.request().method() === 'DELETE') {
      expect(new URL(route.request().url()).pathname).toBe('/api/platform-connections/cnx_broken');
      connections = [personal, work];
      return route.fulfill({ status: 204 });
    }
    return route.fulfill({ json: { supported: true, onboardingComplete: true, platforms: [platform], connections } });
  });
  await page.route('**/api/sessions/resolve-targets', route => route.fulfill({ json: { candidates: [{ remoteId: 'local', remoteName: 'This machine', platform: personal.id, dir: MOCK_SESSION.directory }], remotes: [] } }));
  await page.goto(`/session/new?dir=${encodeURIComponent(MOCK_SESSION.directory)}&platform=${personal.id}`);
  await page.getByTitle('Model (click to change)', { exact: true }).click();
  await expect(page.getByRole('tab', { name: 'Broken account (Disabled · Check failed)', exact: true })).toBeDisabled();
  await expect(page.getByRole('tab', { name: work.name, exact: true })).toBeEnabled();
  await page.goto('/settings?tab=platforms');
  await expect(page.getByText('Disabled · Check failed', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: work.name, exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Remove Broken account', exact: true }).click();
  await page.getByRole('dialog', { name: 'Remove Broken account?' }).getByRole('button', { name: 'Remove connection', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Broken account', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: personal.name, exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: work.name, exact: true })).toBeVisible();
});

test('mounted Settings resumes the owner receipt after reload and retries without allocating a sibling', async ({ mockedPage: page }) => {
  const checks: Record<string, unknown>[] = [];
  const saves: Record<string, unknown>[] = [];
  let connections: PlatformConnection[] = [personal];
  await page.route('**/api/platform-connections**', async route => {
    const request = route.request();
    expect(new URL(request.url()).searchParams.get('remoteId')).toBe('local');
    if (new URL(request.url()).pathname.endsWith('/check')) {
      checks.push(request.postDataJSON());
      if (checks.length === 1) return route.fulfill({ status: 409, json: { reservationId: 'stp_work', error: 'Setup check failed. Retry with this reservation.' } });
      return route.fulfill({ json: { reservationId: 'stp_work', status: 'ready', directory: work.directory, checks: [] } });
    }
    if (request.method() === 'POST') {
      saves.push(request.postDataJSON());
      connections = [personal, work];
      return route.fulfill({ json: { saved: true } });
    }
    return route.fulfill({ json: { supported: true, onboardingComplete: true, platforms: [platform], connections } });
  });
  await page.goto('/settings?tab=platforms');
  await page.getByRole('button', { name: 'Add connection', exact: true }).click();
  let dialog = page.getByRole('dialog', { name: 'Add connection', exact: true });
  await dialog.getByRole('combobox', { name: 'Platform' }).click();
  await dialog.getByRole('option', { name: platform.label }).click();
  await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill(work.name);
  await dialog.getByRole('combobox', { name: 'Configuration', exact: true }).selectOption('isolated');
  await dialog.getByRole('button', { name: 'Check setup', exact: true }).click();
  await expect(dialog.getByText(/Your reservation is kept/)).toBeVisible();
  await page.reload();
  await page.getByRole('button', { name: 'Resume setup', exact: true }).click();
  dialog = page.getByRole('dialog', { name: 'Add connection', exact: true });
  await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(work.name);
  await dialog.getByRole('button', { name: 'Check setup', exact: true }).click();
  await expect(dialog.getByRole('status')).toHaveText('Ready');
  await dialog.getByRole('button', { name: 'Add connection', exact: true }).click();
  await expect(dialog).not.toBeVisible();
  await expect(page.getByRole('button', { name: work.name, exact: true })).toBeVisible();
  expect(checks).toHaveLength(2);
  expect(checks[0]).not.toHaveProperty('reservationId');
  expect(checks[1]).toMatchObject({ reservationId: 'stp_work', configuration: 'isolated', name: work.name });
  expect(saves).toEqual([{ reservationId: 'stp_work', name: work.name, enabled: true }]);
  await page.reload();
  await expect(page.getByRole('button', { name: work.name, exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Resume setup', exact: true })).toHaveCount(0);
});

test('mounted composer keeps the chosen same-kind connection through model changes and account unavailability', async ({ mockedPage: page }) => {
  let unavailable = false;
  const prepared: string[] = [];
  const capabilities = makeCapabilitiesWithPort();
  capabilities.platforms = [personal, work].map(connection => ({ ...capabilities.platforms[0], id: connection.id, kind: connection.kind, displayName: connection.name }));
  await page.route('**/api/capabilities', route => route.fulfill({ json: capabilities }));
  await page.route('**/api/platform-connections**', route => route.fulfill({ json: { supported: true, onboardingComplete: true, platforms: [platform], connections: [personal, { ...work, status: unavailable ? 'sign-in-required' : 'ready' }] } }));
  await page.route('**/api/sessions/resolve-targets', route => route.fulfill({ json: { candidates: [{ remoteId: 'local', remoteName: 'This machine', platform: personal.id, dir: MOCK_SESSION.directory }], remotes: [] } }));
  await page.route('**/api/git/info*', route => route.fulfill({ json: {} }));
  await page.route('**/api/worktree/list*', route => route.fulfill({ json: { worktrees: [] } }));
  await page.route('**/api/sessions/prepare', route => {
    const selected = route.request().postDataJSON().platform;
    prepared.push(selected);
    if (unavailable && selected === work.id) return route.fulfill({ status: 409, json: { error: 'Selected Work account requires sign-in' } });
    return route.fulfill({ json: { platform: selected, defaultAgent: 'build', defaultModel: 'test/alpha', agents: [{ name: 'build' }], commands: [], liveConnection: true, models: { hasProviders: true, models: ['alpha', 'beta'].map(model => ({ platform: 'opencode', provider: 'test', model, name: model, isAvailable: true })) } } });
  });
  await page.goto(`/session/new?dir=${encodeURIComponent(MOCK_SESSION.directory)}&platform=${personal.id}`);
  await page.getByTitle('Model (click to change)', { exact: true }).click();
  await expect(page.getByRole('tab', { name: personal.name, exact: true })).toHaveAttribute('aria-selected', 'true');
  await page.getByRole('tab', { name: work.name, exact: true }).click();
  await expect(page.getByRole('tab', { name: work.name, exact: true })).toHaveAttribute('aria-selected', 'true');
  // Browsing a tab leaves the draft on its account until a model is picked.
  expect(new URL(page.url()).searchParams.get('platform')).toBe(personal.id);
  await page.getByRole('option', { name: /beta/ }).click();
  await expect(page.getByRole('button', { name: 'beta', exact: true })).toBeVisible();
  await expect.poll(() => new URL(page.url()).searchParams.get('platform')).toBe(work.id);
  unavailable = true;
  await page.reload();
  await page.getByTitle('Model (click to change)', { exact: true }).click();
  await expect(page.getByRole('tab', { name: /Work.*Sign-in required/ })).toHaveAttribute('aria-selected', 'true');
  await expect(page.getByRole('tab', { name: /Work.*Sign-in required/ })).toBeDisabled();
  await expect(page.getByRole('tab', { name: personal.name, exact: true })).toBeEnabled();
  await expect(page.getByRole('alert').filter({ hasText: 'Selected Work account requires sign-in' }).first()).toBeVisible();
  expect(new URL(page.url()).searchParams.get('platform')).toBe(work.id);
  expect(prepared.at(-1)).toBe(work.id);
});
