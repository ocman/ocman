import { test, expect } from './fixtures';

const platforms = [
  ['opencode', 'OpenCode'], ['claudecode', 'Claude Code'], ['codex', 'Codex'], ['antigravity', 'Antigravity'], ['grok', 'Grok'],
].map(([id, label]) => ({ id, label, existingDirectory: `/config/${id}`, supportsIsolation: true, isolationNote: 'Separate configuration' }));

for (const { name, width, height, rows } of [
  { name: 'desktop', width: 1200, height: 800, rows: 1 },
  { name: 'narrow desktop', width: 720, height: 800, rows: 1 },
  { name: 'phone', width: 390, height: 844, rows: 3 },
  { name: 'small phone', width: 320, height: 700, rows: 3 },
]) {
  test(`first connection choices fit on a ${name}`, async ({ mockedPage: page }) => {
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
    const tops = new Set<number>();
    for (const { label } of platforms) {
      const button = dialog.getByRole('button', { name: label, exact: true });
      await expect(button).toBeVisible();
      const box = (await button.boundingBox())!;
      tops.add(Math.round(box.y));
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(width);
      expect(await button.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
    }
    expect(tops.size).toBe(rows);
    expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true);
  });
}
