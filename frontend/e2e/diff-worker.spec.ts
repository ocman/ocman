import { test, expect, mockSessionWithLiveConnection } from './fixtures';

interface CorrelatedDiffCompletion {
  workerId: number;
  requestId: string;
  fileName: string;
  hasResult: boolean;
}

interface WorkerTrace {
  completions: CorrelatedDiffCompletion[];
}

test('diff rendering highlights code in a real @pierre/diffs Web Worker', async ({ mockedPage: page }) => {
  const session = mockSessionWithLiveConnection();
  const workerUrls: string[] = [];
  const pageErrors: string[] = [];
  page.on('worker', (worker) => workerUrls.push(worker.url()));
  page.on('pageerror', (err) => pageErrors.push(err.message));

  // Correlate each Worker diff request with its matching response by
  // (workerId, requestId) without altering Worker execution.
  await page.addInitScript(() => {
    const trace: WorkerTrace = { completions: [] };
    (window as unknown as { __diffWorkerTrace?: WorkerTrace }).__diffWorkerTrace = trace;
    let nextWorkerId = 1;
    const NativeWorker = window.Worker;
    class TracedWorker extends NativeWorker {
      private readonly workerId = nextWorkerId++;
      private readonly pending = new Map<string, string>();

      constructor(scriptURL: string | URL, options?: WorkerOptions) {
        super(scriptURL, options);
        this.addEventListener('message', (event: MessageEvent) => {
          const data = event.data as {
            type?: string;
            requestType?: string;
            id?: string;
            result?: unknown;
          } | null;
          if (data?.type === 'success' && data.requestType === 'diff' && data.id) {
            const fileName = this.pending.get(data.id);
            if (fileName) {
              this.pending.delete(data.id);
              trace.completions.push({
                workerId: this.workerId,
                requestId: data.id,
                fileName,
                hasResult: Boolean(data.result && typeof data.result === 'object'),
              });
            }
          }
        });
      }

      override postMessage(message: unknown, transfer?: Transferable[] | StructuredSerializeOptions): void {
        const req = message as { type?: string; id?: string; diff?: { name?: string } } | null;
        if (req?.type === 'diff' && req.id && req.diff?.name) {
          this.pending.set(req.id, req.diff.name);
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

  // 1. Real worker spawned and returned a correlated diff highlight result for helper.ts.
  await expect.poll(() => workerUrls.length, { timeout: 10_000 }).toBeGreaterThan(0);
  await expect.poll(async () => page.evaluate(() => {
    const trace = (window as unknown as { __diffWorkerTrace?: WorkerTrace }).__diffWorkerTrace;
    return trace?.completions.some((c) => c.fileName.endsWith('helper.ts') && c.hasResult) ?? false;
  }), { timeout: 10_000 }).toBe(true);

  // 2. The fixture's own <diffs-container> host renders the edit text with Shiki color tokens.
  await expect.poll(async () => page.evaluate(() => {
    const hosts = Array.from(document.querySelectorAll('diffs-container'));
    return hosts.some((host) => {
      const root = host.shadowRoot;
      if (!root) return false;
      const text = root.textContent ?? '';
      return text.includes('answer = 42') && Boolean(root.querySelector('span[style*="color"]'));
    });
  }), { timeout: 10_000 }).toBe(true);
  expect(pageErrors).toEqual([]);
});
