import { createCipheriv } from 'node:crypto';
import { test, expect } from '@playwright/test';

for (const width of [390, 768, 1440]) {
  test(`relay header keeps actions above the conversation at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    const id = 'header-layout';
    const key = Buffer.alloc(32, 1);
    const cipher = createCipheriv('aes-256-gcm', key, Buffer.alloc(12));
    cipher.setAAD(Buffer.concat([Buffer.from(id), Buffer.alloc(8)]));
    const payload = JSON.stringify({
      session: { id: 's1', title: 'Remove deprecated GitHub action and clean up the remaining references' },
      messages: [], parts: [], readOnly: true,
    });
    const data = Buffer.concat([cipher.update(payload), cipher.final(), cipher.getAuthTag()]).toString('base64');
    await page.route(`**/s/${id}?*`, route => route.fulfill({ json: { chunks: [{ seq: 0, data }], last: 0 } }));
    await page.goto(`/v/${id}#k=${key.toString('base64url')}`);
    const header = page.getByRole('banner');
    const print = header.getByRole('button', { name: 'Print / Save as PDF' });
    const fork = header.getByRole('link', { name: 'Fork in local ocman' });
    await expect(print).toBeVisible();
    const headerBox = (await header.boundingBox())!;
    const mainBox = (await page.getByRole('main').boundingBox())!;
    for (const control of [print, fork, header.getByLabel('Collapse tool outputs')]) {
      const box = (await control.boundingBox())!;
      expect(box.y + box.height).toBeLessThanOrEqual(headerBox.y + headerBox.height);
      expect(box.y + box.height).toBeLessThanOrEqual(mainBox.y);
      expect(box.x + box.width).toBeLessThanOrEqual(width);
      await control.click({ trial: true });
    }
    await expect(print).toHaveClass(/oc-button/);
    await expect(fork).toHaveClass(/oc-button/);
    await expect(print).toHaveCSS('border-radius', '0px');
    await expect(fork).toHaveCSS('border-radius', '0px');
    await expect(header.getByRole('heading')).toHaveCSS('white-space', 'normal');
  });
}

test('expanded print shows tool output hidden by the shared conversation view', async ({ page }) => {
  const id = 'hidden-tools-print';
  const key = Buffer.alloc(32, 2);
  const cipher = createCipheriv('aes-256-gcm', key, Buffer.alloc(12));
  cipher.setAAD(Buffer.concat([Buffer.from(id), Buffer.alloc(8)]));
  const output = 'A result included in the expanded printout';
  const payload = JSON.stringify({
    session: { id: 's1', title: 'Print with hidden tools' },
    view: { showToolDetails: false, compactToolCalls: true, collapseAgentActivity: false },
    messages: [{ id: 'a1', sessionId: 's1', timeCreated: 1000, data: {
      role: 'assistant', finish: 'stop', time: { created: 1000, completed: 4000 },
    } }],
    parts: [{ id: 'p1', messageId: 'a1', sessionId: 's1', data: {
      type: 'tool', tool: 'bash', callID: 'bash-1',
      state: { status: 'completed', input: { command: 'echo result', description: 'Run script' }, output },
    } }],
    readOnly: true,
  });
  const data = Buffer.concat([cipher.update(payload), cipher.final(), cipher.getAuthTag()]).toString('base64');
  await page.route(`**/s/${id}?*`, route => route.fulfill({ json: { chunks: [{ seq: 0, data }], last: 0 } }));
  await page.goto(`/v/${id}#k=${key.toString('base64url')}`);

  const row = page.getByRole('button', { name: /Bash: Run script/, includeHidden: true });
  const result = page.getByTestId('shell-output-block');
  const collapse = page.getByLabel('Collapse tool outputs');
  await expect(row).toBeAttached();
  await expect(row).toBeHidden();
  await expect(collapse).toBeChecked();
  await page.emulateMedia({ media: 'print' });
  await expect(row).toBeHidden();
  await expect(result).toBeHidden();

  await page.emulateMedia({ media: 'screen' });
  await collapse.uncheck();
  await expect(row).toBeHidden();
  await page.emulateMedia({ media: 'print' });
  await expect(row).toBeVisible();
  await expect(result).toBeVisible();
  await expect(result).toContainText(output);
  await page.emulateMedia({ media: 'screen' });
  await expect(row).toBeHidden();
});

test('native print snapshot includes tool output the reader chose to expand', async ({ page }) => {
  const id = 'hidden-tools-native-print';
  const key = Buffer.alloc(32, 3);
  const cipher = createCipheriv('aes-256-gcm', key, Buffer.alloc(12));
  cipher.setAAD(Buffer.concat([Buffer.from(id), Buffer.alloc(8)]));
  const output = 'Output captured by the native print snapshot';
  const payload = JSON.stringify({
    session: { id: 's1', title: 'Native print with hidden tools' },
    view: { showToolDetails: false, compactToolCalls: true },
    messages: [{ id: 'a1', sessionId: 's1', timeCreated: 1000, data: {
      role: 'assistant', finish: 'stop', time: { created: 1000, completed: 4000 },
    } }],
    parts: [{ id: 'p1', messageId: 'a1', sessionId: 's1', data: {
      type: 'tool', tool: 'bash', callID: 'bash-1',
      state: { status: 'completed', input: { command: 'echo result', description: 'Run script' }, output },
    } }],
    readOnly: true,
  });
  const data = Buffer.concat([cipher.update(payload), cipher.final(), cipher.getAuthTag()]).toString('base64');
  await page.route(`**/s/${id}?*`, route => route.fulfill({ json: { chunks: [{ seq: 0, data }], last: 0 } }));
  await page.goto(`/v/${id}#k=${key.toString('base64url')}`);
  await expect(page.getByRole('button', { name: /Bash: Run script/, includeHidden: true })).toBeHidden();
  await page.getByLabel('Collapse tool outputs').uncheck();

  // Browsers capture the print snapshot right after beforeprint; nothing may wait for a later render.
  const snapshot = await page.evaluate(() => {
    window.dispatchEvent(new Event('beforeprint'));
    const row = document.querySelector('.oc-tool-compact');
    const block = document.querySelector('[data-testid="shell-output-block"]');
    const captured = {
      rowShown: !!row && getComputedStyle(row).display !== 'none',
      output: block?.textContent ?? '',
    };
    window.dispatchEvent(new Event('afterprint'));
    return captured;
  });
  expect(snapshot.rowShown).toBe(true);
  expect(snapshot.output).toContain(output);
});
