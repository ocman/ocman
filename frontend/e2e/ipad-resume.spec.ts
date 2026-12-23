import type { BrowserContext } from '@playwright/test';
import { test, expect, MOCK_SESSION, mockSessionWithLiveConnection } from './fixtures';

type Rows = Record<string, Record<string, unknown>>;

/**
 * WebKit bug 315804: in an installed PWA with push enabled, a transaction held
 * by a suspended page keeps later readwrite transactions pending for minutes.
 * A second page that never finishes its transaction reproduces that.
 */
async function holdDraftDatabase(context: BrowserContext, baseURL: string, seed: Rows = {}) {
  const holder = await context.newPage();
  await holder.goto(`${baseURL}/robots.txt`);
  await holder.evaluate((rows) => new Promise<void>((resolve, reject) => {
    const stores = ['texts', 'drafts', 'starts'];
    const open = indexedDB.open('ocman.drafts.v1', 1);
    open.onerror = () => reject(open.error);
    open.onupgradeneeded = () => { for (const store of stores) open.result.createObjectStore(store); };
    open.onsuccess = () => {
      const tx = open.result.transaction(stores, 'readwrite');
      for (const [store, entries] of Object.entries(rows)) for (const [key, value] of Object.entries(entries)) tx.objectStore(store).put(value, key);
      const spin = () => {
        if ((window as { released?: boolean }).released) return;
        tx.objectStore('texts').count().onsuccess = spin;
      };
      spin();
      resolve();
    };
  }), seed);
  return {
    release: () => holder.evaluate(() => { (window as { released?: boolean }).released = true; }),
    read: (store: string, key: string) => holder.evaluate(([name, id]) => new Promise<unknown>((resolve, reject) => {
      const open = indexedDB.open('ocman.drafts.v1', 1);
      open.onerror = () => reject(open.error);
      open.onsuccess = () => {
        const get = open.result.transaction(name).objectStore(name).get(id);
        get.onsuccess = () => { open.result.close(); resolve(get.result); };
        get.onerror = () => reject(get.error);
      };
    }), [store, key]),
  };
}

test('the app renders while the draft database hangs', async ({ mockedPage: page, context, baseURL }) => {
  await holdDraftDatabase(context, baseURL!);
  await page.goto('/sessions');
  await expect(page.getByTestId('page-content')).toBeVisible();
});

test('a saved draft keeps its settings when the database answers late', async ({ mockedPage: page, context, baseURL }) => {
  const saved = { draftId: 'saved', directory: MOCK_SESSION.directory, remoteId: 'local', platform: 'opencode',
    model: 'anthropic/saved-model', target: 'current', permissionMode: 'plan', createdAt: 1 };
  const database = await holdDraftDatabase(context, baseURL!, { drafts: { saved }, texts: { saved: { text: 'Saved prompt', revision: 2 } } });
  await page.goto(`/session/new?dir=${encodeURIComponent(MOCK_SESSION.directory)}&remoteId=local&platform=opencode&draftId=saved`);
  await expect(page.getByText('Loading saved drafts…')).toBeVisible();
  await database.release();
  await expect(page.getByTestId('conversation-composer').getByRole('textbox')).toHaveValue('Saved prompt');
  // A write started on mount is ordered before this read.
  expect(await database.read('drafts', 'saved')).toMatchObject({ model: saved.model, target: saved.target, permissionMode: saved.permissionMode });
});

test('text typed after a late database survives leaving the session', async ({ mockedPage: page, context, baseURL }) => {
  // A discarded earlier draft leaves a nonzero revision that rejects older saves.
  const database = await holdDraftDatabase(context, baseURL!, { texts: { [MOCK_SESSION.id]: { text: '', revision: 3 } } });
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => route.fulfill({ json: {
    session: mockSessionWithLiveConnection(), messages: [], parts: [], totalMessages: 0 } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  await expect(page.getByText('Loading saved drafts…')).toBeVisible();
  await expect(page.locator('textarea')).toHaveCount(0);
  await database.release();
  const input = page.locator('textarea').first();
  await input.fill('First edit');
  await page.getByRole('link', { name: 'Inbox' }).first().click();
  await expect(input).toHaveCount(0);
  await expect.poll(() => database.read('texts', MOCK_SESSION.id)).toEqual({ text: 'First edit', revision: 3 });
});

// iPadOS reloads a backgrounded web app, often before its network is back. The
// boot screen in index.html is plain HTML and CSS because no script may arrive.
// Its icon must stay inline and large: WebKit does not paint a page with only a
// few words until its scripts have loaded.
test('a reload shows progress, then a way out, before any script runs', async ({ page }) => {
  // The built entry, or the dev server's.
  await page.route(/\/assets\/.*\.js$|\/src\/main\.tsx/, () => { /* A resumed iPad waits on a dead network. */ });
  await page.goto('/sessions', { waitUntil: 'commit' });
  await expect(page.getByText('Loading ocman…')).toBeVisible();
  // Present in the DOM is not painted.
  await expect.poll(() => page.evaluate(() => performance.getEntriesByType('paint').length)).toBeGreaterThan(0);
  const reload = page.getByRole('link', { name: 'Reload' });
  await expect(reload).toBeHidden();
  await expect(reload).toBeVisible({ timeout: 12_000 });
  await expect(reload).toHaveAttribute('href', '');
});
