import { readFile } from 'node:fs/promises';
import { test, expect } from './fixtures';

test('a failed instance health chunk offers page refresh while sibling settings stay available', async ({mockedPage:page}) => {
  const chunk = /\/InstanceHealth(?:-[\w-]+\.js|\.tsx)(?:\?.*)?$/;
  await page.route(chunk, route=>route.abort());
  await page.goto('/settings?tab=system');
  const disclosure=page.getByText(/Instance health · storage/);
  await disclosure.click();
  const refresh=page.getByRole('button',{name:'Refresh page'});
  await expect(refresh).toBeVisible();
  await expect(page.getByText('Backend connection')).toBeVisible();
  await page.unroute(chunk);
  await Promise.all([page.waitForEvent('load'),refresh.click()]);
  await disclosure.click();
  await expect(page.getByText('All-time inventory')).toBeVisible();
});

test('exports every filtered request, including rows beyond the first page', async ({ mockedPage: page }) => {
  await page.route('/api/metric-logs*', (route) => {
    const params = new URL(route.request().url()).searchParams;
    const all = params.get('limit') === '-1' && params.get('search') === 'atlas' && params.get('machineId') === 'lab';
    return route.fulfill({
      json: {
        total: 23,
        requests: Array.from({ length: all ? 23 : 20 }, (_, i) => ({
          id: `req-${i}`,
          model: 'atlas',
          sessionId: 's',
          timeCreated: 1700000000000,
          effectiveCost: 1,
        })),
      },
    });
  });
  await page.goto('/analytics/logs?log=request&search=atlas&machineId=lab');
  const pending = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Export all CSV' }).click();
  const file = await pending;
  expect(await readFile(await file.path(), 'utf8')).toContain('req-22');
});

test('instance diagnostics live under application health', async ({ mockedPage: page }, info) => {
  await page.route('/api/analytics/overview*', (route) =>
    route.fulfill({
      json: {
        inventoryScope: 'local',
        totalSessions: 15,
        subagentSessions: 2,
        totalProjects: 3,
        totalRoutines: 1,
        routineRunsByStatus: { done: 4 },
      },
    }),
  );
  await page.route('/api/analytics/database-sizes*', (route) =>
    route.fulfill({
      json: [1, 2, 3].map((i) => ({
        database: 'state',
        label: 'State',
        sampledAt: Date.UTC(2026, 1, i),
        sizeBytes: i * 1048576,
      })),
    }),
  );
  await page.route('/api/analytics/ui-usage*', (route) => route.fulfill({ json: [] }));
  await page.goto('/settings?tab=system');
  await page.getByText(/Instance health · storage/).click();
  const heading = page.getByText('Database Size (log scale)');
  await expect(heading).toBeVisible();
  await heading.scrollIntoViewIfNeeded();
  if (process.env.ANALYTICS_CAPTURE) await page.screenshot({ path: info.outputPath('health.png') });
});

test('analytics dropdowns retain the native indicator in forced colors', async ({ mockedPage: page }) => {
  await page.emulateMedia({ forcedColors: 'active' });
  await page.goto('/analytics/models');
  await expect(page.getByRole('combobox', { name: 'Group by' })).toHaveCSS('appearance', 'auto');
});

test('keyboard users can scroll the yearly activity grid on phones', async ({ mockedPage: page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const days = Array.from({ length: 365 }, (_, i) => ({
    date: new Date(Date.UTC(2026, 0, i + 1)).toISOString().slice(0, 10),
    sessions: 1, messages: 2, userMessages: 1,
  }));
  await page.route('/api/activity*', route => route.fulfill({ json: days }));
  await page.route('/api/analytics/agent-run-hours*', route => route.fulfill({ json: [] }));
  await page.route('/api/analytics/session-concurrency*', route => route.fulfill({ json: { series: [] } }));
  await page.goto('/analytics/activity');
  const grid = page.getByRole('region', { name: 'Activity over the last 12 months' });
  await expect(grid).toHaveAttribute('tabindex', '0');
  await grid.focus();
  await page.keyboard.press('ArrowRight');
  await expect(grid).toBeFocused();
  await expect.poll(() => grid.evaluate(el => el.scrollLeft)).toBeGreaterThan(0);
});

for (const width of [1440, 390]) {
  test(`Analytics day to originating session at ${width}px`, async ({ mockedPage: page }, info) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 980 });
    await page.clock.setFixedTime(new Date('2026-09-10T12:00:00Z'));
    await page.route('/api/metrics/performance*', (route) => {
      const params = new URL(route.request().url()).searchParams;
      const start = Date.parse(params.get('from')!);
      let cost = 0;
      const points = Array.from({ length: 1 + (Date.parse(params.get('to')!) - start) / 86400000 }, (_, i) => {
        const label = new Date(start + i * 86400000).toISOString().slice(0, 10);
        const count = label === '2026-09-07' ? 90 : 10 + ((i * 7) % 17);
        cost += count * 0.1;
        return {
          label,
          count,
          inputTokens: count * 500,
          outputTokens: count * 200,
          p95DurationMs: 5000,
          cumulativeEffectiveCost: cost,
        };
      });
      const breakdown = points.flatMap((p) =>
        ['acme/atlas', 'acme/echo'].map((name, i) => ({
          name,
          date: p.label,
          requests: i ? 5 : p.count - 5,
          tokens: (i ? 5 : p.count - 5) * 700,
          effective: i ? 0.5 : (p.count - 5) * 0.1,
          reported: i ? 0.5 : 0,
          savings: 0.02,
        })),
      );
      return route.fulfill({
        json: {
          summary: {
            totalEffectiveCost: cost,
            requests: Math.round(cost * 10),
            totalTokens: Math.round(cost * 7000),
            p95DurationMs: 5000,
          },
          series: points,
          breakdown,
          availableAgents: ['build'],
          availableModels: ['acme/atlas', 'acme/echo'],
        },
      });
    });
    await page.route('/api/metric-logs*', (route) =>
      route.fulfill({
        json: {
          total: 1,
          requests: [
            {
              id: 'req-1',
              sessionId: 'session-1',
              timeCreated: Date.UTC(2026, 8, 7, 10),
              agent: 'build',
              model: 'acme/atlas',
              cost: 0,
              calcCost: 0.1,
              effectiveCost: 0.1,
              inputTokens: 500,
              outputTokens: 200,
              cacheReadTokens: 100,
              cacheWriteTokens: 0,
              stopReason: 'end_turn',
              durationMs: 5000,
              tokensPerSecond: 40,
            },
          ],
        },
      }),
    );
    async function check(view: string) {
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      await expect
        .poll(() =>
          page.evaluate(() =>
            Array.from(document.querySelectorAll('.analytics-view *'))
              .filter((el) => getComputedStyle(el).borderRadius !== '0px')
              .map((el) => el.className),
          ),
        )
        .toEqual([]);
      if (process.env.ANALYTICS_CAPTURE)
        await page.screenshot({ path: info.outputPath(`${view}-${width}.png`), animations: 'disabled' });
    }
    const scopes: string[] = [];
    page.on('request', (req) => {
      const u = new URL(req.url());
      if (['/api/metrics/performance', '/api/metric-logs'].includes(u.pathname))
        scopes.push(`${u.pathname}:${u.searchParams.get('machineId')}:${u.searchParams.get('dir')}`);
    });
    await page.goto('/analytics/overview?days=7&machineId=lab&dir=%2Frepo&scope=demo');
    await expect(page.getByText('Largest cost changes · by model')).toBeVisible();
    await check('overview');
    await page.getByLabel('Inspect day').selectOption('2026-09-07');
    const model = page.getByRole('link', { name: 'acme/atlas', exact: true });
    await expect(model).toBeVisible();
    await check('models');
    if (width === 390) {
      const cells = page.getByRole('row').filter({ has: model }).getByRole('cell');
      const positions = () => cells.evaluateAll(row => row.map(cell => cell.getBoundingClientRect().left));
      const [modelX, costX] = await positions();
      await page.getByRole('table').evaluate(table => { table.parentElement!.scrollLeft = 100; });
      const [pinnedX, scrolledX] = await positions();
      expect(scrolledX).toBeLessThan(costX - 50);
      expect(pinnedX).toBeCloseTo(modelX, 0);
    }
    await model.click();
    await page.getByRole('button', { name: 'acme/atlas', exact: true }).click();
    await page.reload();
    const open = page.getByRole('link', { name: /Open originating session/ });
    await expect(open).toHaveAttribute('href', '/session/session-1');
    await expect(page.getByText('Estimated', { exact: true }).first()).toBeVisible();
    await check('logs');
    expect([...new Set(scopes)]).toEqual(['/api/metrics/performance:lab:/repo', '/api/metric-logs:lab:/repo']);
    const params = new URL(page.url()).searchParams;
    for (const [key, value] of Object.entries({
      machineId: 'lab',
      dir: '/repo',
      scope: 'demo',
      from: '2026-09-07',
      to: '2026-09-07',
      model: 'acme/atlas',
      request: 'req-1',
    }))
      expect(params.get(key)).toBe(value);
    await open.click();
    await expect(page).toHaveURL(/\/session\/session-1/);
    await page.goBack();
    await expect(open).toBeVisible();
    await page.goBack();
    await expect(open).toHaveCount(0);
    await page.goBack();
    await expect(model).toBeVisible();
  });
}
