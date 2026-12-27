import { test, expect } from './fixtures';
import type { PluginRegistration } from '../src/lib/plugins';

for (const phone of [false, true]) {
  test(`plugin installs from a repository on ${phone ? 'phone' : 'desktop'}`, async ({ mockedPage: page }, testInfo) => {
    await page.setViewportSize(phone ? { width: 390, height: 844 } : { width: 1280, height: 900 });
    const catalog: PluginRegistration[] = [];
    let status: object = { id: '', status: 'idle' };
    await page.route('/api/capabilities', (route) => route.fulfill({ json: {
      platforms: [], hosts: [{ remoteId: 'local', remoteName: 'This machine', pluginManagement: true, capabilities: {} }],
    } }));
    await page.route('/api/plugins?*', (route) => route.fulfill({ json: catalog }));
    await page.route('/api/plugins/discovery?*', (route) => route.fulfill({ json: [] }));
    await page.route('/api/plugins/updates?*', (route) => route.fulfill({ json: [] }));
    await page.route('/api/plugins/install/preview?*', (route) => {
      expect(route.request().postDataJSON()).toEqual({ source: 'example/notes' });
      return route.fulfill({ json: { plan: {
        source: 'https://github.com/example/notes.git', version: '0123456789ab', commit: '0123456789abcdef0123456789abcdef01234567', method: 'source',
        fallback: 'The repository has no GitHub release.', review: 'reviewed',
        manifest: { id: 'org.example.notes', name: 'Notes', description: 'Keep notes beside your sessions.', executable: 'ocman-plugin-notes', grants: ['ui.app'],
          build: { command: ['make', 'build'], output: 'ocman-plugin-notes' } },
      } } });
    });
    await page.route('/api/plugins/install?*', (route) => {
      if (route.request().method() === 'POST') {
        expect(route.request().postDataJSON()).toEqual({ source: 'https://github.com/example/notes.git', review: 'reviewed' });
        status = { id: 'one', status: 'running', phase: 'Building', log: 'pnpm build\ngo build -trimpath -o ocman-plugin-notes .' };
      }
      return route.fulfill({ json: status });
    });
    await page.goto('/settings?tab=plugins');
    await expect(page.getByText('No plugins discovered.')).toBeVisible();
    await page.getByRole('button', { name: 'Install plugin' }).click();
    const dialog = page.getByRole('dialog', { name: 'Install plugin' });
    await expect(dialog.getByLabel('Plugin repository')).toBeFocused();
    await dialog.getByLabel('Plugin repository').fill('example/notes');
    await page.keyboard.press('Enter');
    await expect(dialog.getByRole('note')).toContainText('built from source');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath('review.png') });
    await dialog.getByRole('button', { name: 'Build and install' }).click();
    await expect(dialog.getByRole('status')).toContainText('Building…');
    await expect(dialog.getByLabel('Build output')).toContainText('go build');
    await page.screenshot({ path: testInfo.outputPath('building.png') });
    await dialog.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Show progress' })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath('closed.png') });
    catalog.push({ ownerId: 'local', approval: 'a', checksum: 'c', enabled: false, removed: false, grants: [],
      description: { id: 'org.example.notes', name: 'Notes', version: '0.5.0', scope: 'owner', requestedGrants: ['ui.app'] },
      configuration: { values: {}, secrets: {} }, health: { status: 'disabled', restartCount: 0 } });
    status = { id: 'one', status: 'done', pluginId: 'org.example.notes', needsReview: true };
    await page.getByRole('button', { name: 'Review plugin' }).click();
    await expect(page.getByRole('dialog', { name: 'Notes', exact: true }).getByRole('button', { name: 'Uninstall' })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath('installed.png') });
  });
}
