import { gzipSync } from 'node:zlib';
import { test, expect, MOCK_SESSION, mockSessionWithLiveConnection } from './fixtures';

const latestReply = 'The login regression is fixed.';
// Current ceilings prevent backsliding while the 300 KB target is still open.
// Thread: +2 KB for in-conversation platform switching after deferring its picker data.
const ceilings = { home: 380_000, thread: 702_000 };
test.use({ serviceWorkers: 'block' });

for (const view of ['home', 'thread'] as const) {
  test(`cold mobile ${view} stays within its transfer budget`, async ({ mockedPage: page }, testInfo) => {
    test.skip(process.env.E2E_USE_DEV_SERVER === '1', 'Measures the production build');
    await page.setViewportSize({ width: 390, height: 844 });
    // Measure a cold load with a healthy hub connection. The shared empty
    // /api/events response ends immediately and can trigger several rounds of
    // reconnect reconciliation before networkidle on a loaded runner.
    await page.addInitScript(() => {
      const NativeEventSource = window.EventSource;
      class HubEventSource extends EventTarget {
        readyState = NativeEventSource.CONNECTING;
        onopen: ((event: Event) => void) | null = null;

        constructor(url: string | URL, options?: EventSourceInit) {
          super();
          if (new URL(url, location.href).pathname !== '/api/events') {
            return new NativeEventSource(url, options) as unknown as HubEventSource;
          }
          queueMicrotask(() => {
            if (this.readyState !== NativeEventSource.CONNECTING) return;
            this.readyState = NativeEventSource.OPEN;
            const event = new Event('open');
            this.dispatchEvent(event);
            this.onopen?.(event);
          });
        }

        close() { this.readyState = NativeEventSource.CLOSED; }
      }
      window.EventSource = HubEventSource as unknown as typeof EventSource;
    });
    await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), route => {
      return route.fulfill({ json: {
        session: mockSessionWithLiveConnection(),
        messages: [{ id: 'm1', sessionId: MOCK_SESSION.id, data: { role: 'assistant', finish: 'end_turn' }, timeCreated: 1 }],
        parts: [{ id: 'p1', messageId: 'm1', sessionId: MOCK_SESSION.id, data: { type: 'text', text: latestReply } }],
        totalMessages: 1,
      } });
    });
    const responses = new Map<string, Promise<number>>();
    page.on('response', response => {
      const request = response.request();
      const url = new URL(response.url());
      if (url.protocol !== 'http:' && url.protocol !== 'https:') return;
      const type = response.headers()['content-type'] ?? '';
      if (type.includes('text/event-stream') || request.method() !== 'GET' || !response.ok()) return;
      const key = `${responses.size} ${url.pathname}${url.search}`;
      responses.set(key, response.body().then(body => {
        // Model the supported Caddy setup: it compresses build assets, not
        // authenticated API responses. Vite preview doesn't run Caddy.
        const compressed = url.pathname.startsWith('/assets/') && /text\/|javascript|json|svg\+xml/.test(type);
        return compressed ? gzipSync(body).length : body.length;
      }));
    });
    await page.goto(view === 'thread' ? `/session/${MOCK_SESSION.id}` : '/');
    await expect(view === 'thread' ? page.getByText(latestReply) : page.getByRole('link', { name: /Fix the login bug/ })).toBeVisible();
    if (view === 'thread') await expect(page.getByTestId('conversation-composer').getByRole('textbox')).toBeEnabled();
    await page.waitForLoadState('networkidle');
    const breakdown = await Promise.all([...responses].map(async ([url, bytes]) => ({ url, bytes: await bytes })));
    breakdown.sort((a, b) => b.bytes - a.bytes);
    const total = breakdown.reduce((sum, item) => sum + item.bytes, 0);
    await testInfo.attach('startup transfer', { body: JSON.stringify({ total, breakdown }, null, 2), contentType: 'application/json' });
    const budget = process.env.OCMAN_CHECK_300KB === '1' ? 300_000 : ceilings[view];
    expect(total, JSON.stringify(breakdown.slice(0, 10))).toBeLessThanOrEqual(budget);
  });
}
