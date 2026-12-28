import { test, expect, MOCK_SESSION } from './fixtures';
import type { PageDocument } from '../src/lib/pluginPages';

test('plugin model fields use platform catalogs without a project and save qualified references', async ({ mockedPage: page }) => {
  await page.context().route('**/api/**', (route) => route.abort());
  await page.route('/api/capabilities', (route) => route.fulfill({ json: {
    hosts: [{ remoteId: 'local', pluginManagement: true, capabilities: {} }],
    platforms: ['opencode', 'claudecode'].map((id) => ({ id, displayName: id, available: true, capabilities: { modelCatalog: true } })),
  } }));
  await page.route('/api/projects*', (route) => route.fulfill({ json: [] }));
  await page.route('/api/plugins/pages?*', (route) => route.fulfill({ json: [
    { ownerId: 'local', pluginId: 'be.nousefreak.pentest', page: { id: 'pentest', label: 'Pentest', scope: 'plugin' } },
  ] }));
  await page.route('/api/plugins/actions?*', (route) => route.fulfill({ json: [] }));
  await page.route('/api/plugins/model-catalog?*', (route) => {
    const query = new URL(route.request().url()).searchParams;
    expect(query.get('ownerId')).toBe('local');
    expect(query.has('directory')).toBe(false);
    return route.fulfill({ json: { models: [{ provider: 'anthropic', model: query.get('platform') === 'claudecode' ? 'sonnet' : 'other', isAvailable: true }] } });
  });
  let selected = '';
  await page.route('/api/plugins/pages/call', (route) => {
    const input = route.request().postDataJSON();
    expect(input.request.projectId).toBe('');
    expect(input.request.itemId).toBe('scan-config');
    if (input.method === 'save') selected = input.request.values.model;
    return route.fulfill({ json: { revision: 'r1', fields: [{ key: 'model', label: 'Review model', type: 'model' }], values: { model: selected }, tree: {} } });
  });
  await page.goto('/plugins/be.nousefreak.pentest/pentest?ownerId=local&itemId=scan-config');
  await page.getByRole('combobox', { name: 'Review model' }).click();
  await page.getByRole('option', { name: /sonnet.*claudecode/ }).click();
  await page.getByRole('button', { name: 'Save configuration' }).click();
  await expect(page.getByText('Saved.', { exact: true })).toBeVisible();
  expect(selected).toBe('claudecode:anthropic/sonnet');
});

test('plugin model menu opens into available space without widening the window', async ({ mockedPage: page }) => {
  await page.context().route('**/api/**', (route) => route.abort());
  await page.route('/api/capabilities', (route) => route.fulfill({ json: {
    hosts: [{ remoteId: 'local', pluginManagement: true, capabilities: {} }],
    platforms: [{ id: 'opencode', displayName: 'OpenCode', available: true, capabilities: { modelCatalog: true } }],
  } }));
  await page.route('/api/projects*', (route) => route.fulfill({ json: [] }));
  await page.route('/api/plugins/pages?*', (route) => route.fulfill({ json: [
    { ownerId: 'local', pluginId: 'be.nousefreak.pentest', page: { id: 'pentest', label: 'Pentest', scope: 'plugin' } },
  ] }));
  await page.route('/api/plugins/actions?*', (route) => route.fulfill({ json: [] }));
  await page.route('/api/plugins/model-catalog?*', (route) => route.fulfill({ json: { models: [
    { provider: 'example', model: `long-${'model-name-'.repeat(20)}`, isAvailable: true },
  ] } }));
  await page.route('/api/plugins/pages/call', (route) => route.fulfill({ json: {
    revision: 'r1', fields: [{ key: 'items', label: 'Items', type: 'list', fields: [
      { key: 'name', label: 'Name', type: 'text' }, { key: 'model', label: 'Model', type: 'model' },
    ] }], values: { items: [{ name: 'First', model: '' }] }, tree: {},
  } }));
  await page.setViewportSize({ width: 900, height: 800 });
  await page.goto('/plugins/be.nousefreak.pentest/pentest?ownerId=local&itemId=scan-config');
  const picker = page.getByRole('combobox', { name: 'Items 1: Model' });
  await expect(picker).toBeVisible();
  await picker.click();
  await expect(page.getByRole('listbox')).toBeVisible();
  const geometry = await page.evaluate(() => {
    const anchor = document.querySelector<HTMLElement>('[role="combobox"][aria-label="Items 1: Model"]')!;
    const menu = document.querySelector<HTMLElement>('.oc-search-select-menu')!;
    const field = anchor.getBoundingClientRect();
    const popup = menu.getBoundingClientRect();
    return { fieldLeft: field.left, menuLeft: popup.left, menuRight: popup.right, scrollWidth: document.documentElement.scrollWidth, viewportWidth: window.innerWidth };
  });
  expect(geometry.scrollWidth).toBeLessThanOrEqual(geometry.viewportWidth);
  expect(geometry.menuRight).toBeLessThanOrEqual(geometry.viewportWidth - 8);
  expect(geometry.menuLeft).toBeLessThan(geometry.fieldLeft);

  const menuFits = () => page.evaluate(() => {
    const popup = document.querySelector<HTMLElement>('.oc-search-select-menu')!.getBoundingClientRect();
    const left = window.visualViewport!.offsetLeft;
    return popup.left >= left + 7.5 && popup.right <= left + window.visualViewport!.width - 7.5;
  });
  // The open menu follows a window resize.
  await page.setViewportSize({ width: 700, height: 800 });
  await expect(page.getByRole('listbox')).toBeVisible();
  await expect.poll(menuFits).toBe(true);

  // Pinch zoom shrinks only the visual viewport, here below the field's own width.
  await page.evaluate(() => {
    const zoomed = Object.assign(new EventTarget(), { offsetLeft: 60, offsetTop: 0, width: 160, height: 400, scale: 4 });
    Object.defineProperty(window, 'visualViewport', { configurable: true, value: zoomed });
    window.dispatchEvent(new Event('resize'));
  });
  await expect(page.getByRole('listbox')).toBeVisible();
  await expect.poll(menuFits).toBe(true);
});

test('enabled plugin workspace appears in navigation and saves private target settings', async ({ mockedPage: page }, testInfo) => {
  // Never send an unmocked API request to a developer's running backend.
  await page.context().route('**/api/**', (route) => route.abort());
  await page.route('/api/capabilities', (route) => route.fulfill({ json: {
    hosts: [{ remoteId: 'local', remoteName: 'This machine', pluginManagement: true, capabilities: {} }], platforms: [],
  } }));
  await page.route('/api/plugins/pages?*', (route) => route.fulfill({ json: [{ ownerId: 'local', pluginId: 'be.nousefreak.pentest', page: { id: 'pentest', label: 'Pentest' } }] }));
  await page.route('/api/projects*', (route) => route.fulfill({ json: [
    { directory: MOCK_SESSION.directory }, { directory: '/home/user/projects/api' },
  ] }));
  await page.route('/api/sessions?*', (route) => {
    const directory = new URL(route.request().url()).searchParams.get('dir') || MOCK_SESSION.directory;
    return route.fulfill({ json: [{ ...MOCK_SESSION, directory, projectId: directory === MOCK_SESSION.directory ? 'project-a' : 'project-api' }] });
  });
  await page.route('/api/plugins/actions?*', (route) => route.fulfill({ json: [{ ownerId: 'local', pluginId: 'be.nousefreak.pentest', scope: 'owner', action: { id: 'start-pentest', label: 'Start pentest run', placement: 'project' } }] }));
  let doc: PageDocument = {
    configured: false, revision: 'r1', fields: [{ key: 'selected_target', label: 'Target to scan', type: 'select', optionsFrom: 'targets' },
      { key: 'targets', label: 'Targets', type: 'list', fields: [
        { key: 'name', label: 'Target name', type: 'text' }, { key: 'base_url', label: 'Base URL', type: 'text' },
        { key: 'projects', label: 'Code projects', type: 'projects' },
        { key: 'credentials', label: 'Credentials', type: 'list', fields: [{ key: 'user', label: 'Username', type: 'text' }, { key: 'pass', label: 'Password', type: 'secret' }] },
      ] }], values: { selected_target: '', targets: [] }, tree: { available: true, nodes: [{ id: 'run-1', title: 'Staging scan', status: 'closed' }] },
  };
  let saved = 0;
  await page.route('/api/plugins/pages/call', (route) => {
    const input = route.request().postDataJSON();
    expect(input.ownerId).toBe('local');
    if (input.request.projectId === 'project-api') return route.fulfill({ json: { ...doc, configured: false, values: {}, tree: {} } });
    expect(input.request.projectId).toBe('project-a');
    if (input.method === 'save') {
      expect(input.request.revision).toBe('r1');
      expect(input.request.values.targets[0].credentials[0].pass).toBe('write-only');
      expect(input.request.values.targets[0].projects).toBe(`${MOCK_SESSION.directory}\n/home/user/projects/api`);
      doc = { ...doc, configured: true, revision: 'r2', values: { ...input.request.values, targets: [{ ...input.request.values.targets[0], credentials: [{ ref: '0:0', user: 'alice', pass: '' }] }, input.request.values.targets[1]] } };
      saved++;
    }
    return route.fulfill({ json: doc });
  });
  await page.goto('/sessions');
  await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link', { name: 'Pentest' }).click();
  const workspaceHeading = page.getByTestId('page-content').getByRole('heading', { name: 'Pentest', exact: true });
  await expect(workspaceHeading).toBeVisible();
  await expect(page.getByTestId('header-breadcrumb')).toHaveText('Pentest');
  await expect(page.getByText(/No saved configurations/)).toBeVisible();
  await page.getByRole('button', { name: 'New configuration', exact: true }).click();
  await page.getByRole('combobox', { name: 'Configuration project', exact: true }).click();
  await page.getByRole('option', { name: 'projects/myapp', exact: true }).click();
  await page.getByRole('button', { name: 'Add Targets', exact: true }).click();
  await page.getByLabel('Targets 1: Target name', { exact: true }).fill('staging');
  await page.getByLabel('Target to scan', { exact: true }).selectOption('staging');
  await page.getByLabel('Targets 1: Base URL', { exact: true }).fill('https://example.com');
  await page.getByRole('combobox', { name: 'Targets 1: Code projects', exact: true }).click();
  await page.getByRole('option', { name: 'projects/myapp', exact: true }).click();
  await page.getByRole('combobox', { name: 'Targets 1: Code projects', exact: true }).click();
  await page.getByRole('option', { name: 'projects/api', exact: true }).click();
  await page.getByRole('button', { name: 'Add Credentials', exact: true }).click();
  await page.getByLabel('Targets 1: Credentials 1: Username', { exact: true }).fill('alice');
  await page.getByLabel('Targets 1: Credentials 1: Password', { exact: true }).fill('write-only');
  await page.getByRole('button', { name: 'Add Targets', exact: true }).click();
  await page.getByLabel('Targets 2: Target name', { exact: true }).fill('production');
  await page.getByLabel('Targets 2: Base URL', { exact: true }).fill('https://production.example.com');
  await expect(page.getByRole('button', { name: 'Start pentest run' })).toBeDisabled();
  await page.getByRole('button', { name: 'Save configuration' }).click();
  await expect(page.getByText('Saved.', { exact: true })).toBeVisible();
  await expect(page.getByLabel('Targets 1: Credentials 1: Password', { exact: true })).toHaveValue('');
  await expect(page.getByRole('button', { name: 'Start pentest run' })).toBeEnabled();
  await expect(page.getByText('Staging scan', { exact: true })).toBeVisible();
  expect(saved).toBe(1);
  await page.setViewportSize({ width: 1440, height: 1100 });
  await workspaceHeading.scrollIntoViewIfNeeded();
  const editorScreenshot = testInfo.outputPath('configuration-editor.png');
  await page.screenshot({ path: editorScreenshot, fullPage: true });
  await testInfo.attach('configuration-editor', { path: editorScreenshot, contentType: 'image/png' });
  await page.getByRole('button', { name: 'Back to configurations', exact: true }).click();
  await expect(page.getByRole('button', { name: /Open configuration for projects\/myapp/ })).toBeVisible();
  const listScreenshot = testInfo.outputPath('saved-configurations.png');
  await page.screenshot({ path: listScreenshot, fullPage: true });
  await testInfo.attach('saved-configurations', { path: listScreenshot, contentType: 'image/png' });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('navigation', { name: 'Phone navigation' }).getByRole('link', { name: 'Sessions', exact: true }).click();
  await expect(page).toHaveURL(/\/sessions$/);
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('navigation', { name: 'More destinations' }).getByRole('link', { name: 'Pentest' }).click();
  await expect(page).toHaveURL(/\/plugins\/be.nousefreak.pentest\/pentest\?ownerId=local$/);
  await expect(page.getByRole('dialog', { name: 'More destinations' })).toHaveCount(0);
  await page.goBack();
  await expect(page).toHaveURL(/\/sessions$/);
  await expect(page.getByRole('dialog', { name: 'More destinations' })).toHaveCount(0);
  await page.goForward();
  await expect(page).toHaveURL(/\/plugins\/be.nousefreak.pentest\/pentest\?ownerId=local$/);
  await expect(workspaceHeading).toBeVisible();
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('navigation', { name: 'More destinations' }).getByRole('link', { name: 'Pentest' })).toBeVisible();
  await page.getByRole('button', { name: 'Close more destinations' }).click();
  await expect(workspaceHeading).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  await page.route('/api/plugins/pages?*', (route) => route.fulfill({ json: [] }));
  await page.reload();
  await expect(page.getByText(/Plugin unavailable/)).toBeVisible();
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('navigation', { name: 'More destinations' }).getByRole('link', { name: 'Pentest' })).toHaveCount(0);
});
