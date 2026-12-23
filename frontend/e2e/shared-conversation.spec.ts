import { createCipheriv } from 'node:crypto';
import type { Page } from '@playwright/test';
import { test, expect } from './fixtures';

const toolOutput = 'Output captured by the native print snapshot';

async function mockSharedToolConversation(page: Page, id: string) {
  const key = Buffer.alloc(32, 3);
  const cipher = createCipheriv('aes-256-gcm', key, Buffer.alloc(12));
  cipher.setAAD(Buffer.concat([Buffer.from(id), Buffer.alloc(8)]));
  const payload = JSON.stringify({
    session: { id: 's1', title: 'Native print with hidden tools' },
    view: { showToolDetails: false, compactToolCalls: true },
    messages: [{ id: 'a1', sessionId: 's1', timeCreated: 1000, data: {
      role: 'assistant', finish: 'stop', time: { created: 1000, completed: 4000 },
    } }],
    parts: [{ id: 'p1', messageId: 'a1', sessionId: 's1', data: {
      type: 'tool', tool: 'bash', callID: 'bash-1',
      state: { status: 'completed', input: { command: 'echo result', description: 'Run script' }, output: toolOutput },
    } }],
    readOnly: true,
  });
  const data = Buffer.concat([cipher.update(payload), cipher.final(), cipher.getAuthTag()]).toString('base64');
  await page.route(`**/s/${id}?*`, route => route.fulfill({ json: { chunks: [{ seq: 0, data }], last: 0 } }));
  return `/v/${id}#k=${key.toString('base64url')}`;
}

test('keyboard focus shows an offset ring on the shared conversation checkbox', async ({ page }) => {
  await page.goto(await mockSharedToolConversation(page, 'checkbox-focus'));
  const checkbox = page.getByRole('checkbox', { name: 'Collapse tool outputs' });
  await page.getByRole('link', { name: 'Fork in local ocman' }).press('Shift+Tab');
  await expect(checkbox).toBeFocused();
  await expect(checkbox).toHaveCSS('outline-style', 'solid');
  await expect(checkbox).toHaveCSS('outline-color', 'rgb(137, 180, 250)');
  await expect(checkbox).toHaveCSS('outline-offset', '2px');
});

test('keyboard focus accents the Project dropdown when forking a shared conversation', async ({ mockedPage: page, baseURL }) => {
  const share = await mockSharedToolConversation(page, 'fork-project-focus');
  await page.goto(`/import-share?url=${encodeURIComponent(new URL(share, baseURL).href)}`);
  const project = page.getByRole('combobox', { name: 'Project' });
  await page.getByRole('button', { name: 'Create local fork' }).press('Shift+Tab');
  await expect(project).toBeFocused();
  await expect(project).toHaveCSS('border-bottom-color', 'rgb(137, 180, 250)');
  await project.press('Tab');
  await expect(project).not.toHaveCSS('border-bottom-color', 'rgb(137, 180, 250)');
});

test('native print snapshot includes tool output the reader chose to expand', async ({ page }) => {
  await page.goto(await mockSharedToolConversation(page, 'hidden-tools-native-print'));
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
  expect(snapshot.output).toContain(toolOutput);
});

const viewCases = [
  { name: 'shows what the sharer showed', shared: true },
  { name: 'hides what the sharer hid', shared: false },
];
for (const { name, shared } of viewCases) {
  test(`relay view ${name} despite opposite local settings`, async ({ page }) => {
    // The recipient's saved preferences are the opposite of the sharer's.
    await page.addInitScript((local) => localStorage.setItem('ocman:ui', JSON.stringify({
      state: { showReasoning: local, showMessageMetadata: local, collapseAgentActivity: !local, changesSidebarOpenTabs: [] },
      version: 8,
    })), !shared);
    const id = `view-${shared}`;
    const key = Buffer.alloc(32, shared ? 5 : 6);
    const cipher = createCipheriv('aes-256-gcm', key, Buffer.alloc(12));
    cipher.setAAD(Buffer.concat([Buffer.from(id), Buffer.alloc(8)]));
    const assistant = (id: string, created: number, finish: string) => ({ id, sessionId: 's1', timeCreated: created, data: {
      role: 'assistant', finish, modelID: 'test-model', providerID: 'test', time: { created, completed: created + 90_000 },
    } });
    const payload = JSON.stringify({
      session: { id: 's1', title: 'Shared view settings' },
      view: { showReasoning: shared, showMessageMetadata: shared, collapseAgentActivity: !shared },
      messages: [
        { id: 'u1', sessionId: 's1', timeCreated: 1000, data: { role: 'user', time: { created: 1000 } } },
        assistant('a1', 2000, 'tool-calls'),
        assistant('a2', 100_000, 'stop'),
      ],
      parts: [
        { id: 'u1p', messageId: 'u1', sessionId: 's1', data: { type: 'text', text: 'Do the work' } },
        { id: 'a1r', messageId: 'a1', sessionId: 's1', data: { type: 'reasoning', text: 'Shared reasoning marker' } },
        { id: 'a1t', messageId: 'a1', sessionId: 's1', data: { type: 'tool', tool: 'bash', callID: 'b1',
          state: { status: 'completed', input: { command: 'echo working' }, output: 'ok' } } },
        { id: 'a2t', messageId: 'a2', sessionId: 's1', data: { type: 'text', text: 'Final answer marker' } },
      ],
      readOnly: true,
    });
    const data = Buffer.concat([cipher.update(payload), cipher.final(), cipher.getAuthTag()]).toString('base64');
    await page.route(`**/s/${id}?*`, route => route.fulfill({ json: { chunks: [{ seq: 0, data }], last: 0 } }));
    await page.goto(`/v/${id}#k=${key.toString('base64url')}`);
    const thread = page.getByRole('main');
    await expect(thread.getByText('Final answer marker')).toBeVisible();

    const worked = thread.getByText(/^Worked for /);
    const command = thread.getByText('echo working');
    const reasoning = thread.getByText('Shared reasoning marker');
    const metadata = thread.locator('.oc-msg-meta');
    await expect(worked).toBeVisible();
    await expect(command).toBeHidden();
    await worked.click();
    await expect(command).toBeVisible();
    if (shared) {
      await expect(reasoning).toBeAttached();
      await expect(metadata.first()).toBeVisible();
    } else {
      await expect(reasoning).toHaveCount(0);
      await expect(metadata).toHaveCount(0);
    }
  });
}
