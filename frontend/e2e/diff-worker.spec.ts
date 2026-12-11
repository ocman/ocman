import { test, expect, mockSessionWithLiveConnection } from './fixtures';

interface WorkerTrace {
  requestedDiffFiles: string[];
  completedDiffIds: string[];
}

test('diff rendering highlights code in a real @pierre/diffs Web Worker', async ({ mockedPage: page }) => {
  const session = mockSessionWithLiveConnection();
  const workerUrls: string[] = [];
  const pageErrors: string[] = [];
  page.on('worker', (worker) => workerUrls.push(worker.url()));
  page.on('pageerror', (err) => pageErrors.push(err.message));

  // Observe real Worker postMessage requests and completed diff responses
  // without altering Worker execution.
  await page.addInitScript(() => {
    const trace: WorkerTrace = { requestedDiffFiles: [], completedDiffIds: [] };
    (window as unknown as { __diffWorkerTrace?: WorkerTrace }).__diffWorkerTrace = trace;
    const NativeWorker = window.Worker;
    class TracedWorker extends NativeWorker {
      constructor(scriptURL: string | URL, options?: WorkerOptions) {
        super(scriptURL, options);
        this.addEventListener('message', (event: MessageEvent) => {
          const data = event.data as { type?: string; requestType?: string; id?: string } | null;
          if (data?.type === 'success' && data.requestType === 'diff' && data.id) {
            trace.completedDiffIds.push(data.id);
          }
        });
      }

      override postMessage(message: unknown, transfer?: Transferable[] | StructuredSerializeOptions): void {
        const req = message as { type?: string; diff?: { name?: string } } | null;
        if (req?.type === 'diff' && req.diff?.name) {
          trace.requestedDiffFiles.push(req.diff.name);
        }
        if (Array.isArray(transfer)) {
          super.postMessage(message, transfer);
        } else {
          super.postMessage(message, transfer);
        }
      }
    }
    window.Worker = TracedWorker as typeof Worker;
  });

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

  // Verify the real diff worker handled the helper.ts diff request, returned a
  // successful diff highlight response, and rendered colored Shiki tokens.
  await expect.poll(() => workerUrls.length, { timeout: 10_000 }).toBeGreaterThan(0);
  await expect.poll(async () => page.evaluate(() => {
    const trace = (window as unknown as { __diffWorkerTrace?: WorkerTrace }).__diffWorkerTrace;
    return {
      requestedHelper: trace?.requestedDiffFiles.some((name) => name.endsWith('helper.ts')) ?? false,
      completedCount: trace?.completedDiffIds.length ?? 0,
    };
  }), { timeout: 10_000 }).toEqual({ requestedHelper: true, completedCount: expect.any(Number) });
  await expect.poll(async () => page.evaluate(() => {
    const trace = (window as unknown as { __diffWorkerTrace?: WorkerTrace }).__diffWorkerTrace;
    return trace?.completedDiffIds.length ?? 0;
  }), { timeout: 10_000 }).toBeGreaterThan(0);
  await expect(page.getByTestId('conversation-viewport').getByText('answer = 42', { exact: false }).first()).toBeVisible();
  await expect.poll(async () => page.evaluate(() => {
    const hosts = Array.from(document.querySelectorAll('diffs-container'));
    return hosts.some((host) => Boolean(host.shadowRoot?.querySelector('span[style*="color"]')));
  }), { timeout: 10_000 }).toBe(true);
  expect(pageErrors).toEqual([]);
});
