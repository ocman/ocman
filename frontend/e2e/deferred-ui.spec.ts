import { createRequire } from 'node:module';
import { readFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import type { Page } from '@playwright/test';
import { test, expect, MOCK_SESSION, mockSessionWithLiveConnection } from './fixtures';

const require = createRequire(import.meta.url);
test.use({ serviceWorkers: 'block' });
test.skip(process.env.E2E_USE_DEV_SERVER === '1', 'Tests production chunks and font subsets');

test('a direct thread downloads its code without opening the session before auth', async ({ mockedPage: page }) => {
  let release!: () => void;
  const authGate = new Promise<void>(resolve => { release = resolve; });
  await page.route('/api/auth/me', async route => {
    await authGate;
    await route.fulfill({ json: { authenticated: true, authRequired: false } });
  });
  const detail = new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`);
  await page.route(detail, route => route.fulfill({ json: {
    session: mockSessionWithLiveConnection(), messages: [], parts: [], totalMessages: 0,
  } }));
  const requested: string[] = [];
  page.on('request', request => { if (detail.test(request.url())) requested.push(request.url()); });
  try {
    const code = page.waitForResponse(/\/assets\/session-detail-[^/]+\.js$/);
    await page.goto(`/session/${MOCK_SESSION.id}`, { waitUntil: 'commit' });
    expect((await code).ok()).toBe(true);
    await expect(page.getByText('Checking authentication…')).toBeVisible();
    expect(requested).toEqual([]);
  } finally { release(); }
  await expect(page.getByTestId('conversation-composer').getByRole('textbox')).toBeEditable();
  expect(requested).not.toHaveLength(0);
});

async function openMobileThread(page: Page) {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), route => route.fulfill({ json: {
    session: mockSessionWithLiveConnection(), messages: [], parts: [], totalMessages: 0,
  } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const composer = page.getByTestId('conversation-composer').getByRole('textbox');
  await composer.fill('Draft stays in my composer');
  return composer;
}

for (const { name, ui } of [
  { name: 'open sidebars', ui: { sidebarWidth: 300, changesSidebarWidth: 420, changesSidebarOpenTabs: ['session'] } },
  { name: 'a collapsed details panel', ui: { sidebarWidth: 300, changesSidebarWidth: 420, changesSidebarOpenTabs: [] } },
]) {
  test(`late sidebar code does not move the conversation with ${name}`, async ({ mockedPage: page }) => {
    await page.addInitScript(state => localStorage.setItem('ocman:ui', JSON.stringify({ state, version: 9 })), ui);
    let release!: () => void;
    const gate = new Promise<void>(resolve => { release = resolve; });
    await page.route(/\/assets\/(RightPanel|SessionSidebar)-[^/]+\.js$/, async route => {
      await gate;
      await route.continue();
    });
    try {
      await page.goto(`/session/${MOCK_SESSION.id}`);
      const conversation = page.getByTestId('conversation-viewport');
      await expect(conversation).toBeVisible();
      await expect(page.getByRole('status').filter({ hasText: 'Loading sessions…' })).toBeVisible();
      const before = (await conversation.boundingBox())!;
      release();
      await expect(page.getByTestId('session-sidebar')).toBeVisible();
      await expect(page.getByRole('tablist', { name: 'Changes views' })).toBeVisible();
      const after = (await conversation.boundingBox())!;
      expect({ x: after.x, width: after.width }).toEqual({ x: before.x, width: before.width });
    } finally { release(); }
  });
}

test('a failed details import does not take down the thread', async ({ mockedPage: page }) => {
  await page.route(/\/assets\/RightPanel-[^/]+\.js$/, route => route.abort());
  const composer = await openMobileThread(page);
  await page.getByRole('button', { name: 'Open session details' }).click();
  await expect(page.getByRole('heading', { name: "Couldn't load this view" })).toBeVisible();
  await expect(page.getByTestId('session-layout')).toBeVisible();
  await page.getByRole('button', { name: 'Close session details' }).click();
  await expect(composer).toHaveValue('Draft stays in my composer');
});

test('a failed palette import is dismissible without moving the composer', async ({ mockedPage: page }) => {
  await page.route(/\/assets\/CommandPalette-[^/]+\.js$/, route => route.abort());
  const composer = await openMobileThread(page);
  const before = await composer.boundingBox();
  await composer.press('Alt+Space');
  const failure = page.getByRole('dialog', { name: 'Command palette unavailable' });
  await expect(failure).toBeVisible();
  expect(await composer.boundingBox()).toEqual(before);
  await failure.getByRole('button', { name: 'Close command palette' }).click();
  await expect(failure).toHaveCount(0);
  await expect(composer).toHaveValue('Draft stays in my composer');
  await expect(composer).toBeFocused();
});

test('a slow palette import hands focus from the loading dialog to search', async ({ mockedPage: page }) => {
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  await page.route(/\/assets\/CommandPalette-[^/]+\.js$/, async route => {
    await gate;
    await route.continue();
  });
  try {
    await page.goto('/sessions');
    await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toBeVisible();
    const opener = page.getByRole('button', { name: 'Collapse navigation' });
    await opener.focus();
    await page.keyboard.press('Alt+Space');
    await expect(page.getByRole('button', { name: 'Close command palette' })).toBeFocused();
    release();
    const input = page.getByRole('combobox', { name: 'Search commands and sessions' });
    await expect(input).toBeFocused();
    await page.keyboard.press('Escape');
    await expect(input).toHaveCount(0);
    await expect(opener).toBeFocused();
  } finally { release(); }
});

test('closing a failed phone sidebar restores the whole composer', async ({ mockedPage: page }) => {
  await page.route(/\/assets\/SessionSidebar-[^/]+\.js$/, route => route.abort());
  const composer = await openMobileThread(page);
  const before = await composer.boundingBox();
  await page.getByRole('button', { name: 'Open session details' }).click();
  await page.getByRole('button', { name: 'Open session list' }).click();
  const failure = page.getByRole('heading', { name: "Couldn't load this view" });
  await expect(failure).toBeVisible();
  await page.goBack();
  await expect(failure).toBeHidden();
  await expect.poll(async () => (await composer.boundingBox())?.width).toBe(before?.width);
  await expect(composer).toHaveValue('Draft stays in my composer');
});

test('plugin navigation remains usable when its icon module fails', async ({ mockedPage: page }) => {
  await page.route('/api/capabilities', route => route.fulfill({ json: {
    hosts: [{ remoteId: 'local', pluginManagement: true, capabilities: {} }], platforms: [],
  } }));
  await page.route('/api/plugins/pages?*', route => route.fulfill({ json: [{
    ownerId: 'local', pluginId: 'org.example.catalog', icon: { bootstrap: 'journal-text' }, page: { id: 'catalog', label: 'Catalog' },
  }] }));
  await page.route(/\/assets\/PluginNavIcon-[^/]+\.js$/, route => route.abort());
  const handled = page.waitForEvent('console', message => message.text().includes('ErrorBoundary[plugin-navigation-icon]'));
  await page.goto('/sessions');
  await handled;
  const link = page.getByRole('link', { name: /Catalog/ });
  await expect(link.locator('i')).toHaveClass('bi bi-puzzle');
  await link.click();
  await expect(page).toHaveURL(/\/plugins\/org\.example\.catalog/);
});

test('startup and on-demand font slices retain their Bootstrap glyphs', async ({ mockedPage: page }) => {
  const css = require.resolve('bootstrap-icons/font/bootstrap-icons.css');
  const reference = await readFile(join(dirname(css), 'fonts', 'bootstrap-icons.woff2'));
  await page.route('**/reference-bootstrap.woff2', route => route.fulfill({ contentType: 'font/woff2', body: reference }));
  await page.goto('/sessions');
  await expect(page.getByRole('link', { name: /Fix the login bug/ })).toBeVisible();
  for (const [icon, subset] of [['inbox', /\/bootstrap-icons-0-/], ['journal-text', /\/bootstrap-icons-[1-9]\d*-/]] as const) {
    const result = await page.evaluate(async (name) => {
      const face = await new FontFace('bootstrap-reference', 'url(/reference-bootstrap.woff2)').load();
      document.fonts.add(face);
      const el = document.createElement('i');
      el.className = `bi bi-${name}`;
      document.body.append(el);
      const glyph = getComputedStyle(el, '::before').content.slice(1, -1);
      const canvas = document.createElement('canvas');
      canvas.width = canvas.height = 64;
      const ctx = canvas.getContext('2d')!;
      function draw(family: string) {
        ctx.clearRect(0, 0, 64, 64);
        ctx.font = `48px ${family}`;
        ctx.fillText(glyph, 2, 52);
        return canvas.toDataURL();
      }
      const faces = await document.fonts.load('48px bootstrap-icons', glyph);
      const sameGlyph = draw('bootstrap-icons') === draw('bootstrap-reference');
      el.remove();
      return { glyph, faces: faces.length, sameGlyph, fonts: performance.getEntriesByType('resource').map(e => e.name) };
    }, icon);
    expect(result.glyph).toHaveLength(1);
    expect(result.faces).toBe(1);
    expect(result.sameGlyph).toBe(true);
    expect(result.fonts).toEqual(expect.arrayContaining([expect.stringMatching(subset)]));
  }
});
