import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import type { Page, Route } from '@playwright/test';
import { build } from 'vite';
import { ocmanPlugin } from '../../sdk/plugin-vite/index.js';
import { test, expect } from './fixtures';

// The real catalog example, built like `make install-plugin PLUGIN=catalog`.
// Its shared imports stay external, so it needs no install of its own.
const ui = fileURLToPath(new URL('../../examples/ocman-plugin-catalog/ui', import.meta.url));
let bundle = '';

test.beforeAll(async () => {
  const outDir = mkdtempSync(join(tmpdir(), 'ocman-catalog-ui-'));
  try {
    await build({ root: ui, logLevel: 'silent', configFile: false, plugins: [ocmanPlugin({ outDir })] });
    bundle = readFileSync(join(outDir, 'index.js'), 'utf8');
  } finally {
    rmSync(outDir, { recursive: true, force: true });
  }
});

const root = '/plugins/org.ocman.catalog';
const items = [
  { id: 'lamp', name: 'Desk lamp', category: 'Furniture', status: 'active', priority: 'low', owner: 'Facilities', notes: 'Warm white.' },
  { id: 'router', name: 'Office router', category: 'Network', status: 'active', priority: 'high', owner: 'IT', notes: 'Replace soon.' },
];

const fail = (route: Route, status: number, category: string) => route.fulfill({ status, json: { error: { category } } });

async function openCatalog(page: Page, path = '', override?: (route: Route, method: string, params: { id?: string; status?: string }) => Promise<void> | undefined) {
  await page.route('/api/plugins/pages?*', (route) => route.fulfill({ json: [] }));
  await page.route('/api/plugins/ui', (route) => route.fulfill({ json: [{
    pluginId: 'org.ocman.catalog', pluginLabel: 'Catalog', ownerId: 'local', sdk: '^1.5.0', hostSdk: '1.5.0', compatible: true,
    index: { url: '/api/plugins/ui/bundle?pluginId=org.ocman.catalog&expose=index&sha256=e2e', sha256: 'e2e' },
    actions: [{ id: 'reset', label: 'Restore sample catalog', placement: 'global' }],
  }] }));
  await page.route('/api/plugins/ui/bundle?*', (route) => route.fulfill({ contentType: 'text/javascript; charset=utf-8', body: bundle }));
  await page.route('/api/plugins/ui/call', (route) => {
    const { method, params } = route.request().postDataJSON();
    const handled = override?.(route, method, params);
    if (handled) return handled;
    if (method === 'items.list') return route.fulfill({ json: { items } });
    const item = items.find((i) => i.id === params.id);
    return item ? route.fulfill({ json: item }) : fail(route, 404, 'not_found');
  });
  await page.goto(`${root}${path}`);
}

test('keeps the filter in the URL through details, reload and Clear filter', async ({ mockedPage: page }) => {
  await openCatalog(page, '?ownerId=local');
  const table = page.getByRole('table', { name: 'Catalog items' });
  await expect(table.getByRole('link')).toHaveCount(2);
  await page.getByLabel('Filter items').fill('office');
  await expect(page).toHaveURL(`${root}?ownerId=local&q=office`);
  await expect(table.getByRole('link')).toHaveText(['Office router']);

  await table.getByRole('link', { name: 'Office router' }).click();
  await expect(page).toHaveURL(`${root}/items/router?ownerId=local&q=office`);
  await page.getByRole('link', { name: 'Back to items' }).click();
  await expect(page).toHaveURL(`${root}?ownerId=local&q=office`);
  await page.reload();
  await expect(page.getByLabel('Filter items')).toHaveValue('office');
  await expect(table.getByRole('link')).toHaveText(['Office router']);

  await page.getByLabel('Filter items').fill('nothing');
  await expect(page.getByRole('heading', { name: 'No matching items', level: 2 })).toBeVisible();
  await page.getByRole('button', { name: 'Clear filter' }).click();
  await expect(page).toHaveURL(`${root}?ownerId=local`);
  await expect(table.getByRole('link')).toHaveCount(2);
});

test('filters loaded rows without reloading them', async ({ mockedPage: page }) => {
  let lists = 0;
  await openCatalog(page, '', (route, method) => {
    if (method !== 'items.list') return undefined;
    // Only the first list ever answers, so another request would show skeletons.
    return ++lists === 1 ? undefined : new Promise(() => {});
  });
  const table = page.getByRole('table', { name: 'Catalog items' });
  await expect(table.getByRole('link')).toHaveCount(2);
  await page.getByLabel('Filter items').fill('it');
  await expect(table.getByRole('link')).toHaveText(['Desk lamp', 'Office router']);
  await page.getByLabel('Filter items').fill('network');
  await expect(table.getByRole('link')).toHaveText(['Office router']);
});

test('opens an item from anywhere in its row, but not while selecting text', async ({ mockedPage: page }) => {
  await openCatalog(page);
  const cell = page.getByRole('cell', { name: 'Network' });
  // Drag across the text, which ends in a click on the same row.
  const box = (await cell.boundingBox())!;
  await page.mouse.move(box.x + 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width - 2, box.y + box.height / 2, { steps: 5 });
  await page.mouse.up();
  expect(await page.evaluate(() => getSelection()?.toString())).toContain('Network');
  await expect(page).toHaveURL(root);
  await page.evaluate(() => getSelection()?.removeAllRanges());
  await cell.click();
  await expect(page).toHaveURL(`${root}/items/router`);
});

test('tells a missing item from one that could not be loaded', async ({ mockedPage: page }) => {
  let healthy = false;
  await openCatalog(page, '/items/router', (route, method) => method === 'items.get' && !healthy ? fail(route, 503, 'unavailable') : undefined);
  await expect(page.getByRole('heading', { name: 'Item unavailable', level: 2 })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Item not found', level: 2 })).toHaveCount(0);
  healthy = true;
  await page.getByRole('button', { name: 'Retry' }).click();
  await expect(page.getByRole('rowheader', { name: 'Owner' })).toBeVisible();

  await page.goto(`${root}/items/missing`);
  await expect(page.getByRole('heading', { name: 'Item not found', level: 2 })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Retry' })).toHaveCount(0);

  await page.goto(`${root}/unknown/page?ownerId=local&q=office`);
  await expect(page.getByRole('heading', { name: 'Page not found', level: 2 })).toBeVisible();
  await page.getByRole('link', { name: 'Back to items' }).click();
  await expect(page).toHaveURL(`${root}?ownerId=local&q=office`);
});

test('keeps a loaded item visible when its refresh fails', async ({ mockedPage: page }) => {
  let refreshFails = false;
  await openCatalog(page, '/items/router', (route, method) => {
    if (method === 'items.setStatus') refreshFails = true;
    return method === 'items.get' && refreshFails ? fail(route, 503, 'unavailable') : undefined;
  });
  await page.getByRole('button', { name: 'Mark draft' }).click();
  await expect(page.getByRole('alert')).toContainText('Could not refresh this item.');
  await expect(page.getByRole('rowheader', { name: 'Owner' })).toBeVisible();
  refreshFails = false;
  await page.getByRole('button', { name: 'Retry' }).click();
  await expect(page.getByRole('alert')).toHaveCount(0);
});

test('offers Retry beside a failed status change', async ({ mockedPage: page }) => {
  const changes: (string | undefined)[] = [];
  await openCatalog(page, '/items/router', (route, method, params) => {
    if (method !== 'items.setStatus') return undefined;
    changes.push(params.status);
    return changes.length === 1 ? fail(route, 503, 'unavailable') : undefined;
  });
  await page.getByRole('button', { name: 'Mark retired' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Retire item' }).click();
  const alert = page.getByRole('alert');
  await expect(alert).toContainText('Could not change the status.');
  await alert.getByRole('button', { name: 'Retry' }).click();
  await expect(alert).toHaveCount(0);
  expect(changes).toEqual(['retired', 'retired']);
});

test('stacks rows on a phone without horizontal scrolling', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openCatalog(page);
  const table = page.getByRole('table', { name: 'Catalog items' });
  await expect(table.getByRole('link', { name: 'Office router' })).toBeVisible();
  const overflow = await table.evaluate((el) => el.parentElement!.scrollWidth - el.parentElement!.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
  const name = (await table.getByRole('link', { name: 'Office router' }).boundingBox())!;
  const category = (await table.getByText('Network').boundingBox())!;
  expect(category.y).toBeGreaterThanOrEqual(name.y + name.height);
});
