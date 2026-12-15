import { expect, test } from '@playwright/test';

test('remote machine diagrams keep their source if Mermaid fails to load', async ({ page }) => {
  const errors: string[] = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.route('**/js/mermaid*.js', route => route.abort());
  await page.goto('/docs/features/multi-remote/');
  expect(errors).toEqual([]);
  await expect(page.locator('pre.mermaid')).toHaveText([/sequenceDiagram/, /flowchart LR/]);
});

test('remote machine diagrams render without uncaught errors', async ({ page }, info) => {
  test.skip(info.project.use.javaScriptEnabled === false, 'Mermaid renders in the browser.');
  const errors: string[] = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.goto('/docs/features/multi-remote/');
  expect(errors).toEqual([]);
  await expect(page.locator('pre.mermaid > svg')).toHaveCount(2);
  const first = page.locator('pre.mermaid > svg').first();
  const original = await first.getAttribute('id');
  await page.evaluate(() => document.documentElement.classList.toggle('dark'));
  await expect.poll(() => first.getAttribute('id')).not.toBe(original);
  await expect(page.locator('pre.mermaid > svg')).toHaveCount(2);
  expect(errors).toEqual([]);
});
