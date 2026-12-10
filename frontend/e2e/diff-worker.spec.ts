import { test, expect, mockSessionWithLiveConnection } from './fixtures';

test('diff rendering highlights code in a real @pierre/diffs Web Worker', async ({ mockedPage: page }) => {
  const session = mockSessionWithLiveConnection();
  const workerUrls: string[] = [];
  const pageErrors: string[] = [];
  page.on('worker', (worker) => workerUrls.push(worker.url()));
  page.on('pageerror', (err) => pageErrors.push(err.message));

  await page.route(`**/api/session/${session.id}*`, (route) => route.fulfill({
    json: {
      session,
      messages: [
        { id: 'm1', sessionId: session.id, timeCreated: 1000, data: { role: 'user' } },
        { id: 'm2', sessionId: session.id, timeCreated: 2000, data: { role: 'assistant', time: { completed: 3000 } } },
      ],
      parts: [
        { id: 'p1', messageId: 'm1', sessionId: session.id, data: { type: 'text', text: 'Update helper.ts' } },
        {
          id: 'p2',
          messageId: 'm2',
          sessionId: session.id,
          data: {
            type: 'tool',
            tool: 'edit',
            callID: 'c1',
            state: {
              status: 'completed',
              input: {
                filePath: `${session.directory}/src/helper.ts`,
                oldString: 'export const answer = 41;',
                newString: 'export const answer = 42;',
              },
              output: 'Updated src/helper.ts',
              metadata: {
                filediff: {
                  file: `${session.directory}/src/helper.ts`,
                  before: 'export const answer = 41;\n',
                  after: 'export const answer = 42;\n',
                },
              },
            },
          },
        },
      ],
      totalMessages: 2,
      defaultAgent: 'build',
      defaultModel: 'anthropic/claude-3-5-sonnet-20241022',
    },
  }));

  await page.goto(`/session/${session.id}`);
  const editButton = page.getByTestId('conversation-viewport').getByRole('button', { name: /helper\.ts/i });
  await expect(editButton).toBeVisible();
  if (await editButton.getAttribute('aria-expanded') !== 'true') {
    await editButton.click();
  }

  // Verify the real diff worker is spawned and Shiki highlights tokens inside
  // @pierre/diffs' shadow DOM without any page errors.
  await expect.poll(() => workerUrls.length, { timeout: 10_000 }).toBeGreaterThan(0);
  await expect(page.getByTestId('conversation-viewport').getByText('answer = 42', { exact: false }).first()).toBeVisible();
  await expect.poll(async () => page.evaluate(() => {
    const hosts = Array.from(document.querySelectorAll('diffs-container'));
    return hosts.some((host) => Boolean(host.shadowRoot?.querySelector('span[style*="color"]')));
  }), { timeout: 10_000 }).toBe(true);
  expect(pageErrors).toEqual([]);
});
