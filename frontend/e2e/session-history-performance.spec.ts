import { test, expect, installDefaultRoutes, MOCK_SESSION } from './fixtures';

const currentId = 'ocm_00000000-1234-4123-a123-000000000000';
const target = 'Update dashboard accessibility #1';
test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, serviceWorkers: 'block' });

function describeOwnerHistory(owners: number) {
  const base = process.env[`SESSION_HISTORY_${owners}`];
  test.use({ baseURL: base });
  for (const view of ['list', 'sidebar']) {
    test(`mobile large history ${view}`, async ({ page, context, browserName }) => {
      test.skip(!base || browserName !== 'chromium', 'Needs the opt-in isolated history fixture and Chromium CDP');
      await installDefaultRoutes(page);
      await page.route(/\/api\/sessions\?/, route => new URL(route.request().url()).searchParams.get('view') === 'sidebar' ? route.continue() : route.fallback());
      await page.route(new RegExp(`/api/session/${currentId}(\\?|$)`), route => route.fulfill({ json: {
        session: { ...MOCK_SESSION, id: currentId, title: 'Investigate upload retries #0' }, messages: [], parts: [], totalMessages: 0,
      } }));
      const cdp = await context.newCDPSession(page);
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: 4 });
      await page.addInitScript(() => {
        let started = false;
        const observer = new MutationObserver(() => {
          if (started || ![...document.querySelectorAll('a, [data-session-key]')].some(element =>
            element.textContent?.includes('Update dashboard accessibility #1') && element.getBoundingClientRect().height > 0)) return;
          started = true;
          observer.disconnect();
          requestAnimationFrame(() => requestAnimationFrame(() => performance.mark('usable-session-list')));
        });
        observer.observe(document, { childList: true, attributes: true, subtree: true });
      });
      const response = page.waitForResponse(response => {
        const url = new URL(response.url());
        return url.pathname === '/api/sessions' && url.searchParams.get('view') === 'sidebar';
      });
      await page.goto(`${base}${view === 'list' ? '/sessions?t=0' : `/session/${currentId}`}`);
      if (view === 'sidebar') {
        await page.getByRole('button', { name: 'Open session details' }).click();
        await page.getByRole('button', { name: 'Open session list', exact: true }).click();
      }
      await expect(page.getByText(target, { exact: true }).first()).toBeVisible({ timeout: 15_000 });
      await page.waitForFunction(() => performance.getEntriesByName('usable-session-list').length > 0);
      const result = await page.evaluate(() => {
        const entry = performance.getEntriesByType('resource').find((entry): entry is PerformanceResourceTiming => {
          const url = new URL(entry.name);
          return url.pathname === '/api/sessions' && url.searchParams.get('view') === 'sidebar';
        });
        if (!entry || !entry.encodedBodySize) throw new Error('No measured list response');
        const usable = performance.getEntriesByName('usable-session-list')[0].startTime;
        return { usableMs: Math.round(usable - entry.startTime), networkMs: Math.round(entry.duration), bodyBytes: entry.encodedBodySize };
      });
      const rows = await (await response).json() as { remoteId: string }[];
      expect([...new Set(rows.map(row => row.remoteId))].sort()).toEqual([
        'local', ...Array.from({ length: owners - 1 }, (_, index) => `machine-${index + 1}`),
      ]);
      console.log(JSON.stringify({ owners, view, ...result }));
    });
  }
}

for (const owners of [1, 4]) {
  test.describe(`${owners} owners`, () => describeOwnerHistory(owners));
}
