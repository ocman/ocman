import { test, expect, MOCK_SESSION } from './fixtures';

const GIB = 1024 ** 3;

for (const [name, viewport] of [['desktop', { width: 1280, height: 800 }], ['phone', { width: 390, height: 844 }]] as const) {
  test(`a stalled first session list offers Retry on ${name}`, async ({ mockedPage: page }) => {
    await page.clock.install();
    await page.setViewportSize(viewport);
    await page.route('/api/machines', (route) => route.fulfill({ json: [
      { key: 'local', remoteId: 'local', name: 'laptop', local: true, online: true, stats: {
        timestamp: Date.now(), hostname: 'laptop', cpuPercent: 12, memoryUsed: 8 * GIB, memoryTotal: 32 * GIB,
      } },
    ] }));
    // The shared mock ends the stream at once, and every reconnect reads the list again.
    await page.route('/api/events', () => { /* Never connects. */ });
    let answer: 'stall' | 'fail' | 'serve' = 'stall';
    let reads = 0;
    await page.route(/\/api\/sessions\?.*view=sidebar/, async (route) => {
      reads++;
      if (answer === 'stall') return;
      if (answer === 'fail') return route.fulfill({ status: 502, json: { error: 'offline' } });
      return route.fulfill({ json: [MOCK_SESSION] });
    });
    const shot = async (state: string) => {
      if (process.env.SIDEBAR_FAILURE_SCREENSHOTS) await page.screenshot({ path: `${process.env.SIDEBAR_FAILURE_SCREENSHOTS}/${name}-${state}.png` });
    };

    await page.goto(`/session/${MOCK_SESSION.id}`);
    if (name === 'phone') {
      await page.getByRole('button', { name: 'Open session details' }).click();
      await page.getByRole('button', { name: 'Open session list' }).click();
    }
    const sidebar = page.getByTestId('session-sidebar');
    await expect(sidebar.getByLabel('Loading sessions')).toBeVisible();
    await expect.poll(() => reads).toBeGreaterThan(0);
    await page.clock.runFor(16_000);

    const failure = sidebar.getByRole('alert', { name: 'Could not load sessions' });
    await expect(failure).toBeVisible();
    await expect(sidebar.getByLabel('Loading sessions')).toHaveCount(0);
    await expect(sidebar.getByText('No sessions yet')).toHaveCount(0);
    await expect(sidebar.getByRole('region', { name: 'Machines' }).getByRole('button', { name: /laptop/ })).toBeVisible();
    const retry = failure.getByRole('button', { name: 'Retry' });
    await expect(retry).toBeEnabled();
    await shot('failed');

    const before = reads;
    await retry.click();
    await expect(retry).toBeDisabled();
    await expect.poll(() => reads).toBeGreaterThan(before);
    await shot('retrying');
    await page.clock.runFor(16_000);
    await expect(retry).toBeEnabled();

    answer = 'fail';
    await retry.click();
    await expect.poll(() => reads).toBeGreaterThan(before + 1);
    await expect(retry).toBeEnabled();

    answer = 'serve';
    await retry.click();
    await expect(sidebar.getByText(MOCK_SESSION.title)).toBeVisible();
    await expect(failure).toHaveCount(0);
    await shot('recovered');
  });
}
