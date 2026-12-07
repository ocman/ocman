import { test, expect } from './fixtures';

test.use({ factoryBeta: true });

for (const size of [4, 80]) {
  test(`Factory epic and cross-epic targets (${size} epics)`, async ({ mockedPage: page }) => {
    const epics = Array.from({ length: size }, (_, i) => ({
      id: `epic-${i}`, goal: `Fixture epic ${i}`, status: i % 2 ? 'closed' : 'open', initialProject: '/repo', attempts: [],
    }));
    const issues = epics.map(({ id }, index) => Array.from({ length: 20 }, (_, i) => ({
      id: `${id}.${i}`, epicId: id, project: index === 0 ? '/repo' : '/other', kind: i === 19 ? 'delivery' : 'task',
      title: `Fixture issue ${i}`,
      status: i % 2 ? 'closed' : 'open', createdAt: 1_700_000_000_000 + i,
      description: 'Implementation notes, acceptance criteria, and links to supporting evidence. '.repeat(24),
    })));
    const tally = { requests: 0, bytes: 0 };
    const graphReads: string[] = [];
    await page.route('/api/factory/**', async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path.endsWith('/usage')) return route.fallback();
      const [, epicID] = path.match(/^\/api\/factory\/epics\/([^/]+)\/issues$/) ?? [];
      if (epicID || path === '/api/factory/graph-targets') graphReads.push(path);
      const payload = path === '/api/factory/epics' ? epics : path === '/api/factory/epics/epic-0' ? epics[0]
        : epicID ? issues[Number(epicID.slice(5))]
        : path === '/api/factory/graph-targets' ? issues.flat().map(({ description: _, ...target }) => target)
        : [];
      const body = JSON.stringify(payload);
      tally.requests++;
      tally.bytes += Buffer.byteLength(body);
      await route.fulfill({ contentType: 'application/json', body });
    });
    await page.clock.install();
    const start = performance.now();
    await page.goto('/factory/epics/epic-0', { waitUntil: 'commit' });
    await expect(page.getByRole('button', { name: 'Open issue epic-0.0' })).toBeVisible();
    const board = performance.now() - start;
    await page.getByRole('button', { name: 'Manage graph' }).click();
    await page.getByLabel('Graph action').selectOption('link');
    const targets = page.getByLabel('Dependency target');
    await expect(targets.locator(`option[value="epic-${size - 1}.0"]`)).toHaveCount(1);
    const ready = performance.now() - start;
    const initial = { ...tally };
    graphReads.length = 0;

    issues[size - 1][0].title = 'Refreshed title';
    await page.clock.fastForward(16_000);
    await expect(targets.locator(`option[value="epic-${size - 1}.0"]`)).toContainText('Refreshed title', { timeout: 20_000 });
    // The same fixture can measure the old build, before it had a catalog.
    if (process.env.FACTORY_FANOUT_BASELINE !== '1') {
      const expected = ['/api/factory/epics/epic-0/issues', '/api/factory/graph-targets'];
      await expect.poll(() => [...graphReads].sort()).toEqual(expected);
    }
    console.log(JSON.stringify({ size, boardMs: Math.round(board), targetMs: Math.round(ready), initial,
      refresh: { requests: tally.requests - initial.requests, bytes: tally.bytes - initial.bytes } }));
  });
}
