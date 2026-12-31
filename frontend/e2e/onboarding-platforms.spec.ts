import { test, expect } from './fixtures';

const labels = [
  ['opencode', 'OpenCode'], ['claudecode', 'Claude Code'], ['codex', 'Codex'], ['antigravity', 'Antigravity'], ['grok', 'Grok'],
  ['six', 'A Long Platform Name'], ['seven', 'Seven'], ['eight', 'Eight'], ['nine', 'Nine'], ['ten', 'Ten'], ['eleven', 'Eleven'],
];

const desktopRows: [count: number, rows: number[]][] = [[5, [5]], [6, [3, 3]], [7, [4, 3]], [8, [4, 4]], [11, [4, 4, 3]]];
const phoneRows: [count: number, rows: number[]][] = [[5, [2, 2, 1]], [8, [2, 2, 2, 2]]];

for (const { name, width, height, layouts } of [
  { name: 'desktop', width: 1200, height: 800, layouts: desktopRows },
  { name: 'narrow desktop', width: 720, height: 800, layouts: desktopRows },
  { name: 'phone', width: 390, height: 844, layouts: phoneRows },
  { name: 'small phone', width: 320, height: 700, layouts: phoneRows },
]) {
  for (const [count, rows] of layouts) {
    test(`${count} first connection choices fit on a ${name}`, async ({ mockedPage: page }) => {
      const platforms = labels.slice(0, count).map(([id, label]) => ({ id, label, existingDirectory: `/config/${id}`, supportsIsolation: true, isolationNote: 'Separate configuration' }));
      await page.setViewportSize({ width, height });
      await page.route('**/api/platform-connections**', route => route.fulfill({
        json: new URL(route.request().url()).pathname.endsWith('/onboarding')
          ? { required: true }
          : { supported: true, onboardingComplete: false, platforms, connections: [] },
      }));
      await page.goto('/');
      await page.getByRole('button', { name: 'Set up a platform', exact: true }).click();

      const dialog = page.getByRole('dialog');
      await expect(dialog.getByRole('heading', { name: 'Add your first connection', exact: true })).toBeVisible();
      const perRow = new Map<number, number>();
      for (const { label } of platforms) {
        const button = dialog.getByRole('button', { name: label, exact: true });
        await expect(button).toBeVisible();
        // Offsets ignore scrolling, which small screens may need.
        const box = await button.evaluate((element: HTMLElement) => ({ top: element.offsetTop, fits: element.scrollWidth <= element.clientWidth && element.scrollHeight <= element.clientHeight, left: element.getBoundingClientRect().left, right: element.getBoundingClientRect().right }));
        perRow.set(box.top, (perRow.get(box.top) ?? 0) + 1);
        expect(box.fits).toBe(true);
        expect(box.left).toBeGreaterThanOrEqual(0);
        expect(box.right).toBeLessThanOrEqual(width);
      }
      expect([...perRow].sort(([a], [b]) => a - b).map(([, size]) => size)).toEqual(rows);
      expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
    });
  }
}

for (const { width, height } of [{ width: 1200, height: 800 }, { width: 390, height: 844 }, { width: 320, height: 480 }]) {
  test(`first-time setup fills a ${width}x${height} window on every step`, async ({ mockedPage: page }) => {
    const connection = { id: 'cnx_personal', kind: 'opencode', name: 'OpenCode', configuration: 'existing', directory: '/config/opencode', enabled: true, isDefault: true, status: 'ready' };
    const platforms = [{ id: 'opencode', label: 'OpenCode', existingDirectory: connection.directory, supportsIsolation: true, isolationNote: 'Separate configuration' }];
    await page.setViewportSize({ width, height });
    await page.route('**/api/platform-connections**', route => {
      if (!new URL(route.request().url()).pathname.endsWith('/onboarding')) return route.fulfill({ json: { supported: true, onboardingComplete: false, platforms, connections: [connection] } });
      return route.fulfill({ json: { required: true } });
    });
    const expectFilled = async (name: string) => {
      const dialog = page.getByRole('dialog', { name, exact: true });
      await expect(dialog).toBeVisible();
      expect(await dialog.boundingBox()).toEqual({ x: 0, y: 0, width, height });
      expect(await dialog.evaluate(element => [getComputedStyle(element).borderTopWidth, element.scrollWidth <= element.clientWidth])).toEqual(['0px', true]);
    };
    await page.goto('/');
    await expectFilled('Welcome to Ocman');
    await page.getByRole('button', { name: 'Set up a platform', exact: true }).click();
    await expect(page.getByText('OpenCode is ready.', { exact: true })).toBeVisible();
    await expectFilled('Set up platform connections');
    await page.getByRole('button', { name: /tour/i }).click();
    await expectFilled('Quick tour');
    // The tour controls stay reachable on a short window.
    await page.getByRole('button', { name: 'Next', exact: true }).click();
    await expect(page.getByText('Quick tour · 2 of 3', { exact: true })).toBeVisible();
  });
}
