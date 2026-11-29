/**
 * e2e: Session detail page
 *
 * Covers:
 *  - Page renders with session title in the header breadcrumb
 *  - Sidebar shows "Recent sessions" heading
 *  - Other sessions from the mock list appear in the sidebar
 *  - Loading spinner shown while session data loads
 *  - Error banner shown when session fetch fails + Retry button
 *  - Navigating directly to a session URL works (deep-link)
 *  - Header logo links to / (redirects to the latest session)
 *  - "New session" action is available in the actions menu
 *  - Session actions exclude tmux and VS Code controls
 *  - Archive button is present on sidebar session items
 *  - Sidebar item for the active session has aria-selected
 */

import { test, expect, MOCK_SESSION, MOCK_SESSION_2, mockSessionWithLiveConnection } from './fixtures';

const SESSION_URL = `/session/${MOCK_SESSION.id}`;

for (const width of [1280, 390]) {
  test(`composer notice row truncates and bottom-aligns at ${width}px`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height: 720 });
    let notice: Record<string, unknown> | undefined = undefined;
    await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) =>
      route.fulfill({ json: {
        session: { ...MOCK_SESSION, notice },
        ...buildSyntheticHistoricalThread(MOCK_SESSION.id),
      } }),
    );
    await page.goto(SESSION_URL);
    const composer = page.getByTestId('conversation-composer');
    const notices = composer.getByRole('region', { name: 'Conversation status' });
    await expect(composer.getByRole('textbox')).toBeVisible();
    const reservedHeight = (await notices.boundingBox())!.height;
    expect(reservedHeight).toBeGreaterThan(0);
    expect(reservedHeight).toBeLessThanOrEqual(24);
    expect(await composer.evaluate(el => getComputedStyle(el, '::before').content)).toBe('none');
    notice = { kind: 'error', message: 'Provider unavailable.', retryAt: 0, attempt: 0 };
    await page.reload();
    await expect(composer.getByRole('textbox')).toBeVisible();
    await expect(notices.getByTestId('rate-limit-banner')).toBeAttached();
    expect(await composer.evaluate(el => getComputedStyle(el, '::before').backgroundImage))
      .toContain('linear-gradient');
    expect(await composer.evaluate(el => {
      const fade = getComputedStyle(el, '::before');
      return parseFloat(fade.top) + parseFloat(fade.height);
    })).toBe(0);
    const singleLineHeight = (await notices.boundingBox())!.height;
    expect(singleLineHeight).toBeLessThanOrEqual(24);
    await notices.evaluate(el => { el.style.minHeight = '80px'; });
    const noticeBox = (await notices.boundingBox())!;
    const bannerBox = (await notices.getByTestId('rate-limit-banner').boundingBox())!;
    expect(bannerBox.y + bannerBox.height).toBeCloseTo(noticeBox.y + noticeBox.height, 0);
    await notices.evaluate(el => { el.style.minHeight = ''; });
    notice = { kind: 'error', message: 'Provider unavailable.\nPlease retry.\nCheck your connection.', retryAt: 0, attempt: 0 };
    await page.reload();
    await expect(notices.getByTestId('rate-limit-banner')).toBeAttached();
    expect((await notices.boundingBox())!.height).toBe(singleLineHeight);
    await expect(notices.getByTestId('rate-limit-banner').locator('span[title]').first())
      .toHaveAttribute('title', 'Error — Provider unavailable.\nPlease retry.\nCheck your connection.');
    notice = { kind: 'rate_limit', message: 'Provider quota exceeded. '.repeat(30), retryAt: 0, attempt: 2 };
    await page.reload();
    await expect(notices.getByTestId('rate-limit-banner')).toBeAttached();
    expect((await notices.boundingBox())!.height).toBeLessThanOrEqual(width <= 640 ? 52 : 32);
    const text = notices.getByTestId('rate-limit-banner').locator('span[title]').first();
    expect(await text.evaluate(el => el.scrollWidth > el.clientWidth)).toBe(true);
    await expect(text).toHaveCSS('text-overflow', 'ellipsis');
    expect(await notices.evaluate(el => el.scrollHeight)).toBe(await notices.evaluate(el => el.clientHeight));
    await expect(notices.getByRole('button', { name: 'Change model' })).toBeAttached();
  });

  test(`conversation scrolls beneath notices and clears them at ${width}px`, async ({ mockedPage: page }) => {
    await page.setViewportSize({ width, height: 720 });
    const historical = buildSyntheticHistoricalThread(MOCK_SESSION.id);
    await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) =>
      route.fulfill({
        json: {
          session: MOCK_SESSION,
          ...historical,
          totalMessages: historical.messages.length,
        },
      }),
    );
    await page.goto(SESSION_URL);
    const viewport = page.getByTestId('conversation-viewport');
    const composer = page.getByTestId('conversation-composer');
    const notices = composer.getByRole('region', { name: 'Conversation status' });
    await expect(composer.getByRole('textbox')).toBeVisible();
    await expect.poll(() => viewport.evaluate(el => el.scrollHeight > el.clientHeight)).toBe(true);
    const initialComposer = (await composer.boundingBox())!;
    const backdrop = await composer.evaluate(el => {
      const solid = getComputedStyle(el);
      const fade = getComputedStyle(el, '::before');
      return {
        background: solid.backgroundColor,
        backgroundImage: solid.backgroundImage,
        fadeImage: fade.backgroundImage,
      };
    });
    expect(backdrop.background).not.toBe('rgba(0, 0, 0, 0)');
    expect(backdrop.backgroundImage).toBe('none');
    expect(backdrop.fadeImage).toBe('none');
    for (const position of [0, 0.5, 1]) {
      await viewport.evaluate((el, fraction) => {
        el.scrollTop = fraction * (el.scrollHeight - el.clientHeight);
      }, position);
      const scrollBox = (await viewport.boundingBox())!;
      const composerBox = (await composer.boundingBox())!;
      const noticeBox = (await notices.boundingBox())!;
      expect(scrollBox.y + scrollBox.height).toBeGreaterThan(noticeBox.y);
      expect(scrollBox.y + scrollBox.height).toBeCloseTo(noticeBox.y + noticeBox.height, 0);
      expect(composerBox.y).toBe(initialComposer.y);
      expect(composerBox.y + composerBox.height).toBeLessThanOrEqual(page.viewportSize()!.height);
    }
    const noticeTop = (await notices.boundingBox())!.y;
    await expect.poll(() => viewport.getByText('Historical assistant summary 28.', { exact: true })
      .evaluate(el => el.closest('[data-message-id]')!.getBoundingClientRect().bottom))
      .toBeLessThanOrEqual(noticeTop + 1); // Allow fractional scroll-height rounding.
  });
}

function buildSyntheticHistoricalThread(sessionId: string) {
  const messages: Array<Record<string, unknown>> = [];
  const parts: Array<Record<string, unknown>> = [];
  let ts = Date.now() - 60 * 60 * 1000;

  const addMessage = (message: Record<string, unknown>) => {
    messages.push(message);
  };
  const addPart = (part: Record<string, unknown>) => {
    parts.push(part);
  };

  const paragraphs = [
    'Investigating project layout and tracing navigation updates through the session detail page.',
    'Reviewing recent message and part mutations to understand why stale work survives route changes.',
    'Checking tool execution paths, status propagation, and sidebar synchronization behavior.',
  ];

  for (let i = 0; i < 28; i++) {
    const userId = `hist-user-${i}`;
    const asstId = `hist-asst-${i}`;
    const createdUser = ts;
    const createdAsst = ts + 2_000;

    addMessage({
      id: userId,
      sessionId,
      timeCreated: createdUser,
      timeUpdated: createdUser,
      data: {
        role: 'user',
        time: { created: createdUser },
      },
    });
    addPart({
      id: `part-${userId}`,
      sessionId,
      messageId: userId,
      timeCreated: createdUser,
      timeUpdated: createdUser,
      data: {
        type: 'text',
        text: `Historical user prompt ${i + 1}: please inspect the navigation behavior and summarize what you find.`,
      },
    });

    addMessage({
      id: asstId,
      sessionId,
      timeCreated: createdAsst,
      timeUpdated: createdAsst + 10_000,
      data: {
        role: 'assistant',
        finish: i % 3 === 0 ? 'stop' : 'tool-calls',
        time: { created: createdAsst, completed: createdAsst + 10_000 },
      },
    });
    addPart({
      id: `part-${asstId}-step-start`,
      sessionId,
      messageId: asstId,
      timeCreated: createdAsst,
      timeUpdated: createdAsst,
      data: { type: 'step-start', snapshot: `snapshot-${i}` },
    });
    addPart({
      id: `part-${asstId}-reasoning`,
      sessionId,
      messageId: asstId,
      timeCreated: createdAsst + 100,
      timeUpdated: createdAsst + 100,
      data: {
        type: 'reasoning',
        text: `**Reasoning block ${i + 1}**\n\n${paragraphs[i % paragraphs.length]}\n\n- compare route id\n- compare session object\n- verify stale work is ignored`,
      },
    });
    addPart({
      id: `part-${asstId}-tool`,
      sessionId,
      messageId: asstId,
      timeCreated: createdAsst + 300,
      timeUpdated: createdAsst + 1_000,
      data: {
        type: 'tool',
        tool: 'bash',
        callID: `call-${i}`,
        state: {
          status: 'completed',
          input: { command: `echo historical-run-${i} && printf '%s\\n' one two three` },
          metadata: {
            output: Array.from({ length: 10 }, (_, n) => `historical tool ${i} line ${n + 1}`).join('\n'),
            description: 'Synthetic historical completed tool call',
          },
        },
      },
    });
    addPart({
      id: `part-${asstId}-text`,
      sessionId,
      messageId: asstId,
      timeCreated: createdAsst + 1_500,
      timeUpdated: createdAsst + 2_000,
      data: {
        type: 'text',
        text: [
          `Historical assistant summary ${i + 1}.`,
          '',
          '```ts',
          'function summarizeNavigationIssue(currentId: string, targetId: string) {',
          '  return `${currentId} -> ${targetId}`',
          '}',
          '```',
        ].join('\n'),
      },
    });
    addPart({
      id: `part-${asstId}-step-finish`,
      sessionId,
      messageId: asstId,
      timeCreated: createdAsst + 2_500,
      timeUpdated: createdAsst + 2_500,
      data: {
        type: 'step-finish',
        reason: i % 3 === 0 ? 'stop' : 'tool-calls',
        snapshot: `snapshot-${i}`,
      },
    });

    ts += 30_000;
  }

  return { messages, parts };
}

// ---------------------------------------------------------------------------
// Navigation priority while streaming
// ---------------------------------------------------------------------------

/**
 * Install a browser-side EventSource stub that emits a slow assistant
 * text stream for `streamSessionId` forever (until close()). This is
 * intentionally not backed by a static HTTP SSE body: we need a live
 * stream that keeps producing deltas *while* the user clicks away, so
 * the test can expose the current bug where navigation waits for the
 * working session to reach a quieter/block boundary. The stub speaks the
 * conversation stream protocol (`oce` envelopes after a `stream.hello`)
 * and also emits periodic tool `part.upserted` and `message.upserted`
 * frames so every content path of the reducer stays hot.
 */
async function installSlowStreamingEventSource(
  page: import('@playwright/test').Page,
  streamSessionId: string,
) {
  await page.addInitScript(({ streamSessionId }) => {
    class StreamingEventSource {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;

      url: string;
      readyState = StreamingEventSource.CONNECTING;
      onopen: ((evt: Event) => void) | null = null;
      onerror: ((evt: Event) => void) | null = null;
      onmessage: ((evt: MessageEvent) => void) | null = null;
      listeners: Record<string, Array<(evt: Event) => void>> = {};
      private timer: number | null = null;
      private seq = 0;
      private msgId = `msg-${streamSessionId}`;
      private partId = `part-${streamSessionId}`;
      private toolPartId = `tool-${streamSessionId}`;

      constructor(url: string) {
        this.url = url;
        // Only the active session's /stream endpoint streams; any
        // other EventSource usage still opens cleanly but stays idle.
        queueMicrotask(() => {
          if (this.readyState === StreamingEventSource.CLOSED) return;
          this.readyState = StreamingEventSource.OPEN;
          this.onopen?.(new Event('open'));

          if (!url.includes(`/api/session/${streamSessionId}/stream`)) return;

          const toolPart = (status: string, output: string) => ({
            id: this.toolPartId,
            messageId: this.msgId,
            sessionId: streamSessionId,
            data: {
              type: 'tool',
              tool: 'bash',
              callID: `call-${streamSessionId}`,
              state: {
                status,
                input: { command: 'printf "streaming tool\\n"' },
                metadata: { output, description: 'Synthetic active tool call' },
              },
            },
          });
          const created = Date.now();
          this.emit({ type: 'stream.hello', protocol: 1, resumed: false, revision: 0 });
          // The hub reports busy on the first running part of a turn.
          this.emit({ type: 'session.status', status: 'busy', notice: null });
          this.emit({
            type: 'message.upserted',
            message: { id: this.msgId, sessionId: streamSessionId, timeCreated: created, data: { role: 'assistant', time: { created } } },
          });
          this.emit({
            type: 'part.upserted',
            part: { id: this.partId, messageId: this.msgId, sessionId: streamSessionId, data: { type: 'text', text: '' } },
            final: false,
          });
          this.emit({ type: 'part.upserted', part: toolPart('running', 'streaming tool boot'), final: false });

          let i = 0;
          let offset = 0;
          const codeLine = 'const veryLongVariableName = 1234567890; // streamed code\n';
          this.timer = window.setInterval(() => {
            if (this.readyState === StreamingEventSource.CLOSED) return;
            i += 1;
            // Large-ish markdown/code deltas to exercise the real
            // text-part rendering path rather than a tiny token.
            const text = i === 1
              ? 'Streaming response start\n\n```ts\n'
              : `${codeLine}${codeLine}${codeLine}// chunk-${i}\n`;
            this.emit({ type: 'part.delta', messageId: this.msgId, partId: this.partId, field: 'text', offset, text, partType: 'text' });
            offset += text.length;

            if (i % 2 === 0) {
              const status = i % 6 === 0 ? 'completed' : 'running';
              const output = Array.from({ length: 8 }, (_, n) => `tool chunk ${i}.${n + 1}`).join('\n');
              this.emit({ type: 'part.upserted', part: toolPart(status, output), final: status === 'completed' });
            }

            // Every few chunks restate the message with fresh token
            // accounting, as the hub does on each step.
            if (i % 3 === 0) {
              this.emit({
                type: 'message.upserted',
                message: {
                  id: this.msgId,
                  sessionId: streamSessionId,
                  timeCreated: created,
                  data: { role: 'assistant', tokens: { output: i * 10 }, time: { created } },
                },
              });
            }
          }, 40);
        });
      }

      addEventListener(name: string, cb: (evt: Event) => void) {
        (this.listeners[name] ||= []).push(cb);
      }

      close() {
        this.readyState = StreamingEventSource.CLOSED;
        if (this.timer !== null) window.clearInterval(this.timer);
      }

      private emit(event: Record<string, unknown>) {
        const seq = this.seq++;
        const data = JSON.stringify({ v: 1, epoch: 'e2e', seq, sessionId: streamSessionId, platform: 'opencode', at: Date.now(), durability: 'live', event });
        for (const cb of this.listeners.oce || []) cb(new MessageEvent('oce', { data, lastEventId: `e2e:${seq}` }));
      }
    }

    Object.defineProperty(window, 'EventSource', {
      configurable: true,
      writable: true,
      value: StreamingEventSource,
    });
  }, { streamSessionId });
}

async function setupStreamingSessionPage(page: import('@playwright/test').Page) {
  const liveSession = mockSessionWithLiveConnection({
    ...MOCK_SESSION,
    status: 'busy',
    liveConnection: true,
  });
  const historical = buildSyntheticHistoricalThread(MOCK_SESSION.id);

  await installSlowStreamingEventSource(page, MOCK_SESSION.id);

  await page.route('/api/sessions*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([liveSession, MOCK_SESSION_2]),
    }),
  );

  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), async (route) => {
    // Add a little latency so any reconciliation overlaps while the
    // user clicks away.
    await new Promise((resolve) => setTimeout(resolve, 150));
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: liveSession,
        messages: historical.messages,
        parts: historical.parts,
        totalMessages: historical.messages.length,
        defaultAgent: 'build',
        defaultModel: 'anthropic/claude-3-5-sonnet-20241022',
      }),
    });
  });

  // Explicitly mock session 2 with no delay so navigation to it
  // resolves immediately and the 500 ms header assertions are reliable.
  await page.route(new RegExp(`/api/session/${MOCK_SESSION_2.id}(\\?|$)`), (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: MOCK_SESSION_2,
        messages: [],
        parts: [],
        totalMessages: 0,
        defaultAgent: '',
        defaultModel: '',
      }),
    }),
  );

  await page.goto(SESSION_URL);
  await expect(page.getByTestId('session-layout')).toBeVisible();
  // Prove the stream is actively appending while we prepare to
  // navigate away.
  await expect(page.locator('.oc-msg-assistant').filter({ hasText: 'Streaming response start' })).toHaveCount(1, { timeout: 5_000 });
  // Let a few delta/update cycles land so the page is genuinely hot.
  await page.waitForTimeout(400);
}

// ---------------------------------------------------------------------------
// Basic render
// ---------------------------------------------------------------------------

test('session detail page renders without crashing', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  await expect(page.getByTestId('session-layout')).toBeVisible();
});

test('shows loading skeleton while session data is loading', async ({ mockedPage: page }) => {
  let resolveSession!: () => void;
  const sessionReadyP = new Promise<void>((resolve) => { resolveSession = resolve; });

  // Use a regex so the route matches the session URL with query parameters
  // (e.g. ?limit=30&offset=0) that the frontend appends. A plain string
  // pattern only matches the exact path and misses the actual request.
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}`), async (route) => {
    const url = route.request().url();
    if (url.includes('/agents') || url.includes('/commands') || url.includes('/models') ||
        url.includes('/permissions') || url.includes('/questions') || url.includes('/stream')) {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) });
      return;
    }
    await sessionReadyP;
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: MOCK_SESSION,
        messages: [],
        parts: [],
        totalMessages: 0,
        defaultAgent: '',
        defaultModel: '',
      }),
    });
  });

  // Use waitUntil:'commit' so the navigation resolves as soon as the
  // response headers arrive, giving the expect a chance to observe the
  // loading spinner before the delayed session response resolves.
  await page.goto(SESSION_URL, { waitUntil: 'commit' });
  await expect(page.getByTestId('thread-skeleton')).toBeVisible({ timeout: 5_000 });
  resolveSession();
});

test('shows error banner when session fetch fails', async ({ mockedPage: page }) => {
  // Override the session detail fetch to return 500. We use a regex to match
  // the base session URL with any query string but exclude sub-paths like /agents.
  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`),
    (route) => route.fulfill({ status: 500, body: 'Internal Server Error' }),
  );

  await page.goto(SESSION_URL);
  await expect(page.getByTestId('error-banner')).toBeVisible({ timeout: 5_000 });
  await expect(page.getByRole('button', { name: 'Retry' })).toBeVisible();
});

// ---------------------------------------------------------------------------
// Header breadcrumb
// ---------------------------------------------------------------------------

test('session title appears in header breadcrumb', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  await expect(page.getByRole('banner')).toContainText(MOCK_SESSION.title, { timeout: 5_000 });
});

test('sidebar logo collapses the main navigation', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  await page.getByRole('button', { name: 'Collapse navigation' }).click();
  await expect(page.getByRole('button', { name: 'Expand navigation' })).toBeVisible();
});

// ---------------------------------------------------------------------------
// Sidebar
// ---------------------------------------------------------------------------

test('sidebar shows "Sessions" heading', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  await expect(page.getByRole('searchbox', { name: 'Search sessions' })).toBeVisible();
});

test('sidebar shows both mock sessions', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  await expect(page.getByRole('button', { name: /Fix the login bug/ })).toBeVisible({ timeout: 5_000 });
  await expect(page.getByRole('button', { name: /Refactor auth module/ })).toBeVisible({ timeout: 5_000 });
});

test('Option+N and Option+Shift+N open and focus the project picker', async ({ mockedPage: page }) => {
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) =>
    route.fulfill({
      json: {
        session: mockSessionWithLiveConnection(),
        messages: [],
        parts: [],
        totalMessages: 0,
      },
    }),
  );
  await page.goto(SESSION_URL);
  const composer = page.getByTestId('conversation-composer').getByRole('textbox');
  await composer.focus();

  await page.keyboard.press('Alt+n');

  const picker = page.getByPlaceholder('Select a project to start a session...');
  await expect(picker).toBeVisible();
  await expect(picker).toBeFocused();
  await expect(picker).toHaveValue('');

  await page.keyboard.press('Escape');
  await expect(picker).toBeHidden();
  await composer.focus();
  await page.keyboard.press('Alt+Shift+n');
  await expect(picker).toBeVisible();
  await expect(picker).toBeFocused();
});

test('pinned and recent rows align after upgrading from grouped mode', async ({ mockedPage: page }) => {
  await page.addInitScript(() => {
    localStorage.setItem('ocman:ui', JSON.stringify({ version: 7, state: { sidebarView: 'projects' } }));
  });
  await page.route('/api/sessions*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([{ ...MOCK_SESSION, pinned: true, pinnedAt: Date.now() }, MOCK_SESSION_2]),
    }),
  );

  await page.goto(SESSION_URL);
  const sidebar = page.getByTestId('session-sidebar');
  await expect(sidebar.getByRole('button', { name: /Group sessions by project|Show flat session list/ })).toHaveCount(0);
  await expect(sidebar.getByTestId('flat-pinned-divider')).toBeVisible();
  const pinnedStatus = page.getByRole('button', { name: /Fix the login bug/ }).getByLabel(/^Session status:/);
  const recentStatus = page.getByRole('button', { name: /Refactor auth module/ }).getByLabel(/^Session status:/);
  await expect(pinnedStatus).toBeVisible({ timeout: 5_000 });
  await expect(recentStatus).toBeVisible({ timeout: 5_000 });

  const [pinnedBox, recentBox] = await Promise.all([pinnedStatus.boundingBox(), recentStatus.boundingBox()]);
  expect(pinnedBox?.x).toBe(recentBox?.x);
});

test('active session sidebar item is aria-selected', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  const activeItem = page.locator('[aria-selected="true"]', { hasText: 'Fix the login bug' });
  await expect(activeItem).toBeVisible({ timeout: 5_000 });
});

test('clicking a sidebar session navigates to that session', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  await page.getByRole('button', { name: /Refactor auth module/ }).click();
  await expect(page).toHaveURL(`/session/${MOCK_SESSION_2.id}`);
});

test('sidebar archive button appears when hovering a session item', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  // The meta column shows the relative time until hover swaps it for
  // the pin + archive buttons.
  const row = page.getByTestId('session-sidebar').getByRole('button', { name: /Refactor auth module/ });
  await expect(row).toBeVisible({ timeout: 5_000 });
  await row.hover();
  const archiveBtns = page.getByRole('button', { name: 'Archive session' });
  await expect(archiveBtns.first()).toBeVisible({ timeout: 5_000 });
});

// ---------------------------------------------------------------------------
// Session action buttons
// ---------------------------------------------------------------------------

test('"New session" action is available in the session actions menu', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  await page.getByLabel('Session actions').click();
  await expect(page.getByRole('menuitem', { name: 'New session' })).toBeVisible({ timeout: 5_000 });
});

test('session actions exclude tmux and VS Code controls', async ({ mockedPage: page }) => {
  await page.goto(SESSION_URL);
  await page.getByLabel('Session actions').click();
  await expect(page.getByRole('menuitem', { name: 'New session' })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: /Open in VS Code|Switch tmux/ })).toHaveCount(0);
});

// ---------------------------------------------------------------------------
// Deep-link navigation
// ---------------------------------------------------------------------------

test('navigating directly to a session URL loads the correct session', async ({
  mockedPage: page,
}) => {
  await page.goto(`/session/${MOCK_SESSION_2.id}`);
  await expect(page.getByTestId('session-layout')).toBeVisible();
  await expect(page.getByRole('banner')).toContainText(MOCK_SESSION_2.title, { timeout: 5_000 });
});

test('unknown session ID shows an error', async ({ mockedPage: page }) => {
  // Override the session detail fetch for the unknown ID to return 404.
  await page.route(
    new RegExp('/api/session/nonexistent-id(\\?|$)'),
    (route) => route.fulfill({ status: 404, body: 'Not Found' }),
  );

  await page.goto('/session/nonexistent-id');
  await expect(page.getByTestId('error-banner')).toBeVisible({ timeout: 5_000 });
});

test('navigating to another session during text streaming shows the target session immediately', async ({ mockedPage: page }) => {
  await setupStreamingSessionPage(page);

  await expect(page.locator('.oc-msg-assistant').filter({ hasText: 'chunk-' })).toHaveCount(1, { timeout: 5_000 });

  await page.getByRole('button', { name: /Refactor auth module/ }).click();

  // URL change is synchronous (flushSync); content update needs a
  // fetch round-trip that can take longer on slow CI runners — give the
  // banner title generous headroom so it doesn't flake under load.
  await expect(page).toHaveURL(`/session/${MOCK_SESSION_2.id}`, { timeout: 2_000 });
  await expect(page.getByRole('banner')).toContainText(MOCK_SESSION_2.title, { timeout: 10_000 });
  await expect(page.locator('.oc-msg-assistant').filter({ hasText: 'Streaming response start' })).toHaveCount(0, { timeout: 2_000 });
});

test('navigating to another session during an active tool phase shows the target session immediately', async ({ mockedPage: page }) => {
  await setupStreamingSessionPage(page);

  await expect(page.getByText('Synthetic active tool call')).toBeVisible({ timeout: 5_000 });

  await page.getByRole('button', { name: /Refactor auth module/ }).click();

  await expect(page).toHaveURL(`/session/${MOCK_SESSION_2.id}`, { timeout: 2_000 });
  await expect(page.getByRole('banner')).toContainText(MOCK_SESSION_2.title, { timeout: 10_000 });
  await expect(page.getByText('Synthetic active tool call')).toHaveCount(0, { timeout: 2_000 });
});

test('using main navigation while the current session is streaming redirects immediately', async ({ mockedPage: page }) => {
  await setupStreamingSessionPage(page);

  await page.getByRole('link', { name: 'Sessions' }).click();
  await expect(page).toHaveURL('/sessions', { timeout: 2_000 });
});

// ---------------------------------------------------------------------------
// Regression: streaming counter (live SSE deltas during a turn)
// ---------------------------------------------------------------------------
//
// Reproducer for the user-reported regression "tool/text blocks don't
// show until refresh". A counter stream sends `part.delta` events at
// 1-second intervals carrying the text "1", "2", ..., "5". Each number
// must be visible in the DOM *while the stream is still running* —
// never after a refresh, never only after the final event.
//
// This is the most surgical streaming test we have: minimal payload,
// no tool parts, just deltas accruing on a single text part. If text
// deltas don't render live, every other streaming surface (tool output,
// edit diffs, etc.) breaks the same way.
test('streaming counter renders each number live as deltas arrive', async ({ mockedPage: page }) => {
  const streamSessionId = MOCK_SESSION.id;
  const liveSession = mockSessionWithLiveConnection({
    ...MOCK_SESSION,
    status: 'busy',
    liveConnection: true,
  });

  // Install a fake EventSource that emits one delta per second for
  // the numbers 1..5. The delta accumulates onto a single text part
  // already announced by `part.upserted`. After the last number, emit
  // the idle edge and `turn.ended` so the session transitions out of
  // busy — but the test asserts each number appears *before* idle lands.
  await page.addInitScript(({ streamSessionId }) => {
    class CounterEventSource {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;

      url: string;
      readyState = CounterEventSource.CONNECTING;
      onopen: ((evt: Event) => void) | null = null;
      onerror: ((evt: Event) => void) | null = null;
      onmessage: ((evt: MessageEvent) => void) | null = null;
      listeners: Record<string, Array<(evt: Event) => void>> = {};
      private intervalId: number | null = null;
      private seq = 0;
      private msgId = `msg-counter-${streamSessionId}`;
      private partId = `part-counter-${streamSessionId}`;

      constructor(url: string) {
        this.url = url;
        queueMicrotask(() => {
          if (this.readyState === CounterEventSource.CLOSED) return;
          this.readyState = CounterEventSource.OPEN;
          this.onopen?.(new Event('open'));

          if (!url.includes(`/api/session/${streamSessionId}/stream`)) return;

          // Seed an assistant message with one empty text part.
          const created = Date.now();
          this.emit({ type: 'stream.hello', protocol: 1, resumed: false, revision: 0 });
          this.emit({ type: 'session.status', status: 'busy', notice: null });
          this.emit({
            type: 'message.upserted',
            message: { id: this.msgId, sessionId: streamSessionId, timeCreated: created, data: { role: 'assistant', time: { created } } },
          });
          this.emit({
            type: 'part.upserted',
            part: { id: this.partId, messageId: this.msgId, sessionId: streamSessionId, data: { type: 'text', text: '' } },
            final: false,
          });

          // Stream the counter: one delta per second carrying the
          // next number. The user must see each number appear in
          // real time, not at the end.
          let i = 0;
          let offset = 0;
          const COUNT_TO = 5;
          // Use a short interval so the e2e doesn't take a full
          // 5 seconds. The contract we're testing is "delta lands
          // → DOM shows" regardless of cadence; 100ms is plenty
          // to expose the bug.
          const INTERVAL_MS = 100;
          this.intervalId = window.setInterval(() => {
            if (this.readyState === CounterEventSource.CLOSED) return;
            i += 1;
            // Each delta appends one number + space so the
            // accumulated text is "1 2 3 4 5 ".
            const text = `${i} `;
            this.emit({ type: 'part.delta', messageId: this.msgId, partId: this.partId, field: 'text', offset, text, partType: 'text' });
            offset += text.length;
            if (i >= COUNT_TO) {
              window.clearInterval(this.intervalId!);
              this.intervalId = null;
              // End the turn so the test exercises the end-of-turn
              // reconcile too. Before the reconcile-mode fix, this
              // refetch was a wholesale replace — when the mocked API
              // response returned empty messages/parts (server hadn't
              // caught up with the stream), it wiped the streamed
              // numbers from the DOM. The reconcile mode keeps
              // in-memory state alive when the server's response
              // doesn't yet include it.
              this.emit({ type: 'session.status', status: 'done', provisional: true, notice: null });
              this.emit({ type: 'turn.ended', outcome: 'done', endedAt: Date.now(), latestMessageId: this.msgId });
              this.emit({ type: 'session.status', status: 'done', notice: null });
            }
          }, INTERVAL_MS);
        });
      }

      addEventListener(name: string, cb: (evt: Event) => void) {
        (this.listeners[name] ||= []).push(cb);
      }

      close() {
        this.readyState = CounterEventSource.CLOSED;
        if (this.intervalId !== null) window.clearInterval(this.intervalId);
      }

      private emit(event: Record<string, unknown>) {
        const seq = this.seq++;
        const data = JSON.stringify({ v: 1, epoch: 'e2e', seq, sessionId: streamSessionId, platform: 'opencode', at: Date.now(), durability: 'live', event });
        for (const cb of this.listeners.oce || []) cb(new MessageEvent('oce', { data, lastEventId: `e2e:${seq}` }));
      }
    }

    Object.defineProperty(window, 'EventSource', {
      configurable: true,
      writable: true,
      value: CounterEventSource,
    });
  }, { streamSessionId });

  await page.route('/api/sessions*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([liveSession, MOCK_SESSION_2]),
    }),
  );

  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: liveSession,
        messages: [],
        parts: [],
        totalMessages: 0,
        defaultAgent: 'build',
        defaultModel: 'anthropic/claude-3-5-sonnet-20241022',
      }),
    });
  });

  await page.goto(SESSION_URL);
  await expect(page.getByTestId('session-layout')).toBeVisible();

  // Each number must appear *while* the stream is still running.
  // The whole stream takes ~500ms (5 numbers × 100ms), so we give
  // each assertion 3s of headroom while the rest of the stream
  // continues to land.
  const assistantBubble = page.locator('.oc-msg-assistant');
  for (let n = 1; n <= 5; n++) {
    await expect(assistantBubble).toContainText(String(n), { timeout: 3_000 });
  }

  // Once all 5 numbers have streamed, the full accumulated text
  // should be visible. We check that no number was dropped.
  await expect(assistantBubble).toContainText('1 2 3 4 5');
});

test('a running command opens before output and streams inline until completion', async ({ mockedPage: page }) => {
  const streamSessionId = MOCK_SESSION.id;
  const liveSession = mockSessionWithLiveConnection({
    ...MOCK_SESSION,
    status: 'busy',
    liveConnection: true,
  });

  await page.addInitScript(({ streamSessionId }) => {
    class LongToolEventSource {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;

      url: string;
      readyState = LongToolEventSource.CONNECTING;
      onopen: ((evt: Event) => void) | null = null;
      onerror: ((evt: Event) => void) | null = null;
      onmessage: ((evt: MessageEvent) => void) | null = null;
      listeners: Record<string, Array<(evt: MessageEvent) => void>> = {};
      private advance?: () => void;
      private seq = 0;

      constructor(url: string) {
        this.url = url;
        queueMicrotask(() => {
          if (this.readyState === LongToolEventSource.CLOSED) return;
          this.readyState = LongToolEventSource.OPEN;
          this.onopen?.(new Event('open'));
          if (!url.includes(`/api/session/${streamSessionId}/stream`)) return;

          const messageId = `msg-long-tool-${streamSessionId}`;
          const partId = `part-long-tool-${streamSessionId}`;
          const command = 'for i in 1 2 3 4 5; do echo tool-second-$i; sleep 1; done';
          const toolPart = (status: string, output: string) => ({
            id: partId,
            messageId,
            sessionId: streamSessionId,
            data: { type: 'tool', tool: 'bash', state: { status, input: { command }, output } },
          });

          // If the app drops this running upsert, no tool block is
          // visible until the completed upsert at the end of the command.
          this.emit({ type: 'stream.hello', protocol: 1, resumed: false, revision: 0 });
          this.emit({ type: 'session.status', status: 'busy', notice: null });
          this.emit({ type: 'part.upserted', part: toolPart('running', ''), final: false });

          let output = '';
          let step = 0;
          this.advance = () => {
            step += 1;
            if (step < 3) {
              const text = Array.from({ length: 30 }, (_, i) => `chunk-${step} line-${i + 1}\n`).join('');
              this.emit({ type: 'part.delta', messageId, partId, field: 'tool.output', offset: output.length, text, partType: 'tool' });
              output += text;
              return;
            }
            this.emit({
              type: 'part.upserted',
              part: toolPart('completed', `${output}command finished\n`),
              final: true,
            });
            this.emit({ type: 'session.status', status: 'done', provisional: true, notice: null });
            this.emit({ type: 'turn.ended', outcome: 'done', endedAt: Date.now() });
          };
          window.addEventListener('test:advance-tool-output', this.advance);
        });
      }

      addEventListener(name: string, cb: (evt: MessageEvent) => void) {
        (this.listeners[name] ||= []).push(cb);
      }

      close() {
        this.readyState = LongToolEventSource.CLOSED;
        if (this.advance) window.removeEventListener('test:advance-tool-output', this.advance);
      }

      private emit(event: Record<string, unknown>) {
        const seq = this.seq++;
        const data = JSON.stringify({ v: 1, epoch: 'e2e', seq, sessionId: streamSessionId, platform: 'opencode', at: Date.now(), durability: 'live', event });
        for (const cb of this.listeners.oce || []) cb(new MessageEvent('oce', { data, lastEventId: `e2e:${seq}` }));
      }
    }

    Object.defineProperty(window, 'EventSource', {
      configurable: true,
      writable: true,
      value: LongToolEventSource,
    });
  }, { streamSessionId });

  await page.route('/api/sessions*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([liveSession, MOCK_SESSION_2]),
    }),
  );

  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: liveSession,
        messages: [],
        parts: [],
        totalMessages: 0,
        defaultAgent: 'build',
        defaultModel: 'anthropic/claude-3-5-sonnet-20241022',
      }),
    }),
  );

  await page.goto(SESSION_URL);
  await expect(page.getByTestId('session-layout')).toBeVisible();

  await page.getByRole('button', { name: 'Show live output' }).click();
  const output = page.getByRole('region', { name: 'Live command output' });
  await expect(output).toHaveText('Waiting for output…');
  const advance = () => page.evaluate(() => window.dispatchEvent(new Event('test:advance-tool-output')));
  await advance();
  await expect(output).toContainText('chunk-1 line-30');
  await expect.poll(() => output.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);

  // Scrolling up to read earlier lines opts out of following the live tail.
  await output.evaluate((el) => { el.scrollTop = 0; el.dispatchEvent(new Event('scroll')); });
  await advance();
  await expect(output).toContainText('chunk-2 line-30');
  expect(await output.evaluate((el) => el.scrollTop)).toBe(0);

  await advance();
  await expect(output).toHaveCount(0);
  await expect(page.getByTestId('shell-output-block')).toContainText('command finished');
});

test('rapid session switching always shows the correct session thread', async ({ mockedPage: page }) => {
  // Regression: reconcileLoad replaced state wholesale when incoming.sessionId
  // didn't match state.sessionId. A stale doFetch for session A could resolve
  // while the view showed session B, pushing A's session+messages into the
  // reducer. The cache mirror then wrote A's data into B's cache entry. On the
  // next visit to B, getCachedSession(B) returned A's messages, corrupting the
  // thread permanently.
  //
  // Fix: reconcileLoad must return `state` unchanged (drop the incoming data)
  // when session IDs don't match instead of replacing wholesale.
  const SESSION_A = MOCK_SESSION.id;
  const SESSION_B = MOCK_SESSION_2.id;

  const msgA = {
    id: 'rapid-msg-a',
    sessionId: SESSION_A,
    timeCreated: Date.now() - 1000,
    timeUpdated: Date.now() - 1000,
    data: { role: 'assistant', finish: 'end_turn' },
  };
  const partA = {
    id: 'rapid-part-a',
    messageId: msgA.id,
    sessionId: SESSION_A,
    timeCreated: Date.now() - 1000,
    timeUpdated: Date.now() - 1000,
    data: { type: 'text', text: 'Message unique to session A' },
  };

  const sessionA = mockSessionWithLiveConnection();
  const sessionB = { ...MOCK_SESSION_2, liveConnection: false };

  // Session A: delayed so its fetch is still in-flight when the user
  // clicks to B. This makes doFetch_A resolve after B's initial dispatch,
  // triggering the stale-dispatch race.
  await page.route(new RegExp(`/api/session/${SESSION_A}(\\?|$)`), async (route) => {
    await new Promise((r) => setTimeout(r, 400));
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: sessionA,
        messages: [msgA],
        parts: [partA],
        totalMessages: 1,
        defaultAgent: 'build',
        defaultModel: '',
      }),
    });
  });

  // Session B: fast, no messages.
  await page.route(new RegExp(`/api/session/${SESSION_B}(\\?|$)`), (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: sessionB,
        messages: [],
        parts: [],
        totalMessages: 0,
        defaultAgent: '',
        defaultModel: '',
      }),
    }),
  );

  await page.route(new RegExp(`/api/session/${SESSION_A}/stream`), (route) => route.abort());
  await page.route(new RegExp(`/api/session/${SESSION_B}/stream`), (route) => route.abort());

  await page.route('/api/sessions*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([sessionA, sessionB]),
    }),
  );

  // Open A and wait for its message (confirms A's fetch completed and cached).
  await page.goto(`/session/${SESSION_A}`);
  await expect(page.getByTestId('session-layout')).toBeVisible();
  await expect(page.locator('.oc-msg-assistant', { hasText: 'Message unique to session A' })).toBeVisible({ timeout: 5_000 });

  // Switch to B — A's next fetch will be delayed 400 ms.
  await page.locator('.session-sidebar-item', { hasText: MOCK_SESSION_2.title }).click();
  await expect(page.getByRole('banner')).toContainText(MOCK_SESSION_2.title, { timeout: 1_000 });

  // Wait for A's delayed fetch to resolve while we're on B. The stale
  // doFetch_A resolves here; without the fix it corrupts B's reducer state
  // and then B's cache via the cache-mirror effect.
  await page.waitForTimeout(600);

  // A's messages must NOT bleed into B's thread.
  await expect(page.locator('.oc-msg-assistant', { hasText: 'Message unique to session A' })).toHaveCount(0);

  // Navigate back to A and then return to B. If B's cache was corrupted
  // by the stale dispatch, this second visit to B shows A's messages.
  await page.locator('.session-sidebar-item', { hasText: MOCK_SESSION.title }).click();
  await expect(page.locator('.oc-msg-assistant', { hasText: 'Message unique to session A' })).toBeVisible({ timeout: 3_000 });
  await page.locator('.session-sidebar-item', { hasText: MOCK_SESSION_2.title }).click();
  await expect(page.getByRole('banner')).toContainText(MOCK_SESSION_2.title, { timeout: 1_000 });
  // This is the final assertion: B must show its empty thread, not A's messages.
  await expect(page.locator('.oc-msg-assistant', { hasText: 'Message unique to session A' })).toHaveCount(0, { timeout: 2_000 });
});

// ---------------------------------------------------------------------------
// Regression: streaming text survives a session-switch round-trip
// ---------------------------------------------------------------------------
//
// User-reported bug: while session A is actively streaming, the user
// switches to session B and back to A. After the round-trip, the
// streamed text shows gaps ("text with missing sections") that only a
// browser refresh restores. The previous backend fix (cache invalidation
// on SSE close, sse.spec.ts:292) handled the *whole-message* variant
// where an entire new message arrives during the gap. This test guards
// the more subtle *partial-text* variant: delta-accumulated text loses
// chunks that were already streamed before the gap.
//
// Root cause: when the user returns to A, the cache restores
// "1 2 3 4 5 " (everything previously streamed via SSE). doFetch
// ('reconcile') refetches the server snapshot which — due to OpenCode's
// DB lagging its SSE stream by hundreds of ms — only has "1 2 3 ".
// `upsertSnapshotPart` runs with an empty `_deltaOwnedFields` map (the
// cache mirror doesn't persist it) and so the snapshot wins fully,
// wiping the cached "4 5 ". New deltas from the reattached EventSource
// then append "6 7 " onto "1 2 3 " → final text "1 2 3 6 7 ", with
// the 4 and 5 chunks gone.
//
// Fix: useSession re-seeds `_deltaOwnedFields` from cached parts on
// revisit, and `upsertSnapshotPart` uses a "longest string wins" rule
// for delta-owned streaming fields (which are append-only on the wire).
test('partial streamed text survives switching away and back', async ({ mockedPage: page }) => {
  const SESSION_A = MOCK_SESSION.id;
  const SESSION_B = MOCK_SESSION_2.id;

  const liveSessionA = mockSessionWithLiveConnection({
    ...MOCK_SESSION,
    status: 'busy',
    liveConnection: true,
  });

  // Track whether the user has navigated away from session A so the
  // mock can serve different bodies on initial-load vs reconcile-after-
  // return. A boolean flag is used instead of a request counter because
  // the useSession hook may fire multiple fetches on the initial visit
  // (the initial doFetch plus any reconcile the stream asks for). A
  // counter-based check (`=== 1`) would let the
  // second fetch serve the reconcile snapshot before the user ever
  // leaves, causing the snapshot's text to collide with in-flight SSE
  // deltas and produce duplicated or missing tokens.
  let hasLeftSessionA = false;

  const MSG_ID = 'stream-msg-a';
  const PART_ID = 'stream-part-a';
  const MSG_CREATED_AT = Date.now() - 5_000;

  // The reconcile snapshot returns DB-lagging text. It must be a
  // strict prefix of what the cache holds — that's the precondition
  // that triggers the bug.
  const RECONCILE_TEXT = '1 2 3 ';

  let reconcileServed = false;
  await page.route(new RegExp(`/api/session/${SESSION_A}(\\?|$)`), async (route) => {
    // Before the user navigates away: empty thread — SSE will stream
    // everything. After returning: part exists, text reflects the
    // stale DB state that lags the live SSE stream.
    const isReconcile = hasLeftSessionA;
    if (isReconcile) reconcileServed = true;
    const messages = isReconcile
      ? [
          {
            id: MSG_ID,
            sessionId: SESSION_A,
            timeCreated: MSG_CREATED_AT,
            timeUpdated: MSG_CREATED_AT,
            data: { role: 'assistant' as const },
          },
        ]
      : [];
    const parts = isReconcile
      ? [
          {
            id: PART_ID,
            messageId: MSG_ID,
            sessionId: SESSION_A,
            timeCreated: MSG_CREATED_AT,
            timeUpdated: MSG_CREATED_AT + 100,
            data: { type: 'text', text: RECONCILE_TEXT },
          },
        ]
      : [];
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: liveSessionA,
        messages,
        parts,
        totalMessages: messages.length,
        defaultAgent: 'build',
        defaultModel: 'anthropic/claude-3-5-sonnet-20241022',
      }),
    });
  });

  // Session B: idle, no messages, no live connection.
  // Fetching B means the user has navigated away from A.
  await page.route(new RegExp(`/api/session/${SESSION_B}(\\?|$)`), (route) => {
    hasLeftSessionA = true;
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: MOCK_SESSION_2,
        messages: [],
        parts: [],
        totalMessages: 0,
        defaultAgent: '',
        defaultModel: '',
      }),
    });
  });

  // Session B's stream endpoint: empty stream, kept open.
  await page.route(new RegExp(`/api/session/${SESSION_B}/stream`), (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      headers: { 'Cache-Control': 'no-cache', Connection: 'keep-alive' },
      body: '',
    }),
  );

  await page.route('/api/sessions*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([liveSessionA, MOCK_SESSION_2]),
    }),
  );

  // Install a fake EventSource for session A that streams deltas in
  // two phases, but is driven by the test step-by-step rather than by
  // wall-clock timers:
  //   1st connection (visit A): "1 " "2 " "3 " "4 " "5 "
  //   2nd connection (return to A): "6 7 " at offset 10
  // No event replay of 4/5 on the cold reconnect: the return opens without a
  // cursor, so hello restates the current live prefix before new deltas.
  //
  // The previous timer-based version fired phase 2 on a fixed setTimeout
  // after the second connection opened, independent of when the reconcile
  // REST fetch ("1 2 3 ") landed. On a slow/contended CI runner the
  // reconcile response could arrive after phase 2 had already streamed,
  // re-asserting the part and dropping "6 7" — a flaky failure that only
  // ever reproduced under load. Driving the deltas from the test (each
  // phase pumped only once the prior step is *observably* complete) makes
  // the ordering deterministic regardless of machine speed.
  await page.addInitScript(({ sessionAId, msgId, partId }) => {
    type Bridge = {
      // Resolves once an A-targeting EventSource is open and ready to
      // receive pumped deltas. Re-armed for each new connection.
      ready: Promise<void>;
      // Emit the message and its empty text part (first connection
      // only) + the given offset-anchored deltas through the
      // currently-open A EventSource.
      pump: (deltas: string[], opts: { emitCreated: boolean }) => void;
    };

    let resolveReady: (() => void) | null = null;
    const armReady = () => {
      bridge.ready = new Promise<void>((res) => { resolveReady = res; });
    };

    let activeA: GapStreamingEventSource | null = null;
    const setActiveA = (src: GapStreamingEventSource | null) => { activeA = src; };
    // The server's view of the part: offsets continue across connections.
    let seq = 0;
    let offset = 0;
    let liveText = '';
    let messageCreatedAt = 0;
    const emit = (src: GapStreamingEventSource, event: Record<string, unknown>) => {
      seq += 1;
      const data = JSON.stringify({ v: 1, epoch: 'e2e', seq, sessionId: sessionAId, platform: 'opencode', at: Date.now(), durability: 'live', event });
      for (const cb of src.listeners.oce || []) cb(new MessageEvent('oce', { data, lastEventId: `e2e:${seq}` }));
    };

    const bridge: Bridge = {
      ready: new Promise<void>((res) => { resolveReady = res; }),
      pump: (deltas, { emitCreated }) => {
        const src = activeA;
        if (!src || src.readyState !== GapStreamingEventSource.OPEN) return;
        if (emitCreated) {
          const created = Date.now();
          messageCreatedAt = created;
          emit(src, {
            type: 'message.upserted',
            message: { id: msgId, sessionId: sessionAId, timeCreated: created, data: { role: 'assistant', time: { created } } },
          });
          emit(src, {
            type: 'part.upserted',
            part: { id: partId, messageId: msgId, sessionId: sessionAId, data: { type: 'text', text: '' } },
            final: false,
          });
        }
        for (const text of deltas) {
          emit(src, { type: 'part.delta', messageId: msgId, partId, field: 'text', offset, text, partType: 'text' });
          offset += text.length;
          liveText += text;
        }
      },
    };

    class GapStreamingEventSource {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSED = 2;

      url: string;
      readyState = GapStreamingEventSource.CONNECTING;
      onopen: ((evt: Event) => void) | null = null;
      onerror: ((evt: Event) => void) | null = null;
      onmessage: ((evt: MessageEvent) => void) | null = null;
      listeners: Record<string, Array<(evt: Event) => void>> = {};
      private isATarget: boolean;

      constructor(url: string) {
        this.url = url;
        this.isATarget = url.includes(`/api/session/${sessionAId}/stream`);
        // Register as the active A connection synchronously; the consumer
        // only pumps after `bridge.ready` resolves (on open below).
        if (this.isATarget) setActiveA(this);

        // Open on a microtask so the consumer can assign onopen/onmessage
        // first, exactly like a real EventSource. No data is emitted here —
        // the test pumps deltas explicitly once it has confirmed the prior
        // step landed. Arrow keeps lexical `this` (no alias).
        queueMicrotask(() => {
          if (this.readyState === GapStreamingEventSource.CLOSED) return;
          this.readyState = GapStreamingEventSource.OPEN;
          this.onopen?.(new Event('open'));
          if (this.isATarget) {
            // A real cold hello always includes the server's current-turn
            // overlay, including content already covered by queued deltas.
            emit(this, { type: 'stream.hello', protocol: 1, resumed: false, revision: 0, overlay: {
              status: { type: 'session.status', status: 'busy' }, liveConnection: true,
              prompts: [], judge: [], background: { type: 'background.changed', count: 0, tasks: [] },
              inflight: {
                messages: messageCreatedAt ? [{ id: msgId, sessionId: sessionAId, timeCreated: messageCreatedAt, data: { role: 'assistant' } }] : [],
                parts: messageCreatedAt ? [{ id: partId, messageId: msgId, sessionId: sessionAId, data: { type: 'text', text: liveText } }] : [],
              },
            } });
            resolveReady?.();
            resolveReady = null;
          }
        });
      }

      addEventListener(name: string, cb: (evt: Event) => void) {
        (this.listeners[name] ||= []).push(cb);
      }

      close() {
        this.readyState = GapStreamingEventSource.CLOSED;
        if (activeA === this) {
          setActiveA(null);
          armReady();
        }
      }
    }

    Object.defineProperty(window, 'EventSource', {
      configurable: true,
      writable: true,
      value: GapStreamingEventSource,
    });
    Object.defineProperty(window, '__streamBridge', {
      configurable: true,
      writable: true,
      value: bridge,
    });
  }, { sessionAId: SESSION_A, msgId: MSG_ID, partId: PART_ID });

  type StreamBridge = {
    ready: Promise<void>;
    pump: (deltas: string[], opts: { emitCreated: boolean }) => void;
  };

  // Pump a phase: wait until an A EventSource is open, then emit the
  // deltas in one synchronous burst. Returns after the deltas are
  // dispatched so the caller can assert on the resulting DOM.
  const pumpPhase = (deltas: string[], emitCreated: boolean) =>
    page.evaluate(
      async ({ deltas, emitCreated }) => {
        const b = (window as unknown as { __streamBridge: StreamBridge }).__streamBridge;
        await b.ready;
        b.pump(deltas, { emitCreated });
      },
      { deltas, emitCreated },
    );

  // 1. Visit session A and stream phase 1. The cache mirror records
  //    "1 2 3 4 5 ".
  await page.goto(`/session/${SESSION_A}`);
  await expect(page.getByTestId('session-layout')).toBeVisible();
  await pumpPhase(['1 ', '2 ', '3 ', '4 ', '5 '], true);
  // Scope to the message *body* rather than the whole assistant bubble:
  // the bubble also renders a timestamp footer ("HH:MM") once streaming
  // completes, which would otherwise pollute these text assertions.
  const bubble = page.locator('.oc-msg-assistant .oc-msg-body');
  await expect(bubble).toContainText('1 2 3 4 5', { timeout: 10_000 });

  // 2. Switch to session B. A's EventSource closes; A's REST cache
  //    still has the cached "1 2 3 4 5 " content via the cache mirror.
  await page.locator('.session-sidebar-item', { hasText: MOCK_SESSION_2.title }).click();
  await expect(page.getByRole('banner')).toContainText(MOCK_SESSION_2.title, { timeout: 5_000 });

  // 3. Return to session A. The reconcile fetch returns the DB-lagging
  //    "1 2 3 " snapshot. Wait for that reconcile to be *applied* (the
  //    body reflects the cached "1 2 3 4 5 " merged with the snapshot)
  //    before streaming phase 2 — this is the precondition the test
  //    validates, and gating on it removes the reconcile-vs-delta race.
  await page.locator('.session-sidebar-item', { hasText: MOCK_SESSION.title }).click();
  await expect(page.getByRole('banner')).toContainText(MOCK_SESSION.title, { timeout: 5_000 });
  await expect(bubble).toContainText('1 2 3 4 5', { timeout: 10_000 });
  // Wait until the DB-lagging reconcile snapshot has been served AND the
  // reducer has applied it (a microtask after the fetch resolves), before
  // streaming phase 2. This is the real-world guarantee the test asserts:
  // deltas arriving *after* a stale reconcile must survive. Gating on the
  // applied reconcile (not a fixed timer) makes the ordering deterministic
  // on any runner speed.
  await expect.poll(() => reconcileServed, { timeout: 10_000 }).toBe(true);
  await page.evaluate(() => new Promise<void>((r) => setTimeout(r, 0)));

  // 4. Stream phase 2 ("6 7 ") on the reconnected EventSource.
  await pumpPhase(['6 7 '], false);
  await expect(bubble).toContainText('6 7', { timeout: 10_000 });

  // 5. The full accumulated text must contain every number 1..7 in
  //    order, with no gaps. Without the fix, the snapshot wipes
  //    "4 5 " and the final text is "1 2 3 6 7 ".
  await expect(bubble).toContainText('1 2 3 4 5 6 7', { timeout: 5_000 });
});

// ---------------------------------------------------------------------------
// Queued-message regression tests
// ---------------------------------------------------------------------------

test('user message after a shell command is NOT flagged as queued', async ({ mockedPage: page }) => {
  // Regression: shell commands (`!cmd`) produce an assistant message
  // with no `finish` field. The old queue detection treated this as
  // "unfinished" and incorrectly showed a "Queued" badge on the next
  // user message.
  const sessionId = MOCK_SESSION.id;
  const now = Date.now();

  const messages = [
    {
      id: 'u1', sessionId, timeCreated: now - 3000,
      data: { role: 'user', time: { created: now - 3000 } },
    },
    {
      // Shell-command assistant: no `finish`, no `error`
      id: 'a1-shell', sessionId, timeCreated: now - 2000,
      data: { role: 'assistant', time: { created: now - 2000, completed: now - 1500 } },
    },
    {
      id: 'u2', sessionId, timeCreated: now - 1000,
      data: { role: 'user', time: { created: now - 1000 } },
    },
    {
      id: 'a2', sessionId, timeCreated: now,
      data: { role: 'assistant', finish: 'stop', time: { created: now, completed: now + 500 } },
    },
  ];

  const parts = [
    {
      id: 'p-u1', sessionId, messageId: 'u1', timeCreated: now - 3000,
      data: { type: 'text', text: 'First prompt' },
    },
    {
      // Completed bash tool — synthesized terminal
      id: 'p-shell', sessionId, messageId: 'a1-shell', timeCreated: now - 2000,
      data: { type: 'tool', tool: 'bash', state: { status: 'completed', input: { command: 'ls' }, output: 'file.txt' } },
    },
    {
      id: 'p-u2', sessionId, messageId: 'u2', timeCreated: now - 1000,
      data: { type: 'text', text: 'Second prompt after shell' },
    },
    {
      id: 'p-a2-text', sessionId, messageId: 'a2', timeCreated: now,
      data: { type: 'text', text: 'Here is the reply.' },
    },
  ];

  await page.route(new RegExp(`/api/session/${sessionId}(\\?|$)`), (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: { ...MOCK_SESSION, status: 'waiting' },
        messages,
        parts,
        totalMessages: messages.length,
      }),
    }),
  );

  await page.goto(SESSION_URL);
  await expect(page.getByTestId('session-layout')).toBeVisible();

  // Wait for the thread to render all messages.
  await expect(page.locator('.oc-msg-user')).toHaveCount(2, { timeout: 5_000 });

  // The second user message should be visible and NOT have a "Queued" badge.
  const secondUserMsg = page.locator('.oc-msg-user', { hasText: 'Second prompt after shell' });
  await expect(secondUserMsg).toBeVisible({ timeout: 3_000 });
  // The queued badge should NOT be present.
  await expect(secondUserMsg.locator('.oc-msg-queued-badge')).toHaveCount(0);
  // The message element itself should not have the queued class.
  await expect(secondUserMsg).not.toHaveClass(/oc-msg-queued/);
});

test('long shell output shows a 12-line preview and can be toggled', async ({ mockedPage: page }) => {
  const sessionId = MOCK_SESSION.id;
  const now = Date.now();
  const fullOutput = Array.from({ length: 40 }, (_, index) => `shell-output-line-${index + 1}`).join('\n');

  await page.route(new RegExp(`/api/session/${sessionId}(\\?|$)`), (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: { ...MOCK_SESSION, status: 'waiting' },
        messages: [{
          id: 'a-long-shell', sessionId, timeCreated: now,
          data: { role: 'assistant', time: { created: now, completed: now + 500 } },
        }],
        parts: [{
          id: 'p-long-shell', sessionId, messageId: 'a-long-shell', timeCreated: now,
          data: {
            type: 'tool',
            tool: 'bash',
            state: { status: 'completed', input: { command: 'long-output-command' }, output: fullOutput },
          },
        }],
        totalMessages: 1,
      }),
    }),
  );

  await page.goto(SESSION_URL);
  await expect(page.getByTestId('session-layout')).toBeVisible();

  const shellOutputBlock = page.getByTestId('shell-output-block');
  await expect(shellOutputBlock).toBeVisible();
  await expect(shellOutputBlock).toContainText('shell-output-line-12');
  await expect(shellOutputBlock).not.toContainText('shell-output-line-13');

  await page.getByRole('button', { name: 'Show full output' }).click();
  await expect(shellOutputBlock).toContainText('shell-output-line-40');

  await page.getByRole('button', { name: 'Collapse output' }).click();
  await expect(shellOutputBlock).not.toContainText('shell-output-line-13');
});

test('multiple user messages after shell commands do NOT cascade as queued', async ({ mockedPage: page }) => {
  // Regression: after a shell command, every subsequent user message
  // was incorrectly flagged as queued because the shell-command
  // assistant message has no `finish`.
  const sessionId = MOCK_SESSION.id;
  const now = Date.now();

  const messages = [
    {
      id: 'u1', sessionId, timeCreated: now - 6000,
      data: { role: 'user', time: { created: now - 6000 } },
    },
    {
      // First shell command — no finish
      id: 'a1-shell', sessionId, timeCreated: now - 5000,
      data: { role: 'assistant', time: { created: now - 5000, completed: now - 4500 } },
    },
    {
      id: 'u2', sessionId, timeCreated: now - 4000,
      data: { role: 'user', time: { created: now - 4000 } },
    },
    {
      id: 'a2', sessionId, timeCreated: now - 3000,
      data: { role: 'assistant', finish: 'stop', time: { created: now - 3000, completed: now - 2500 } },
    },
    {
      id: 'u3', sessionId, timeCreated: now - 2000,
      data: { role: 'user', time: { created: now - 2000 } },
    },
    {
      // Second shell command — no finish
      id: 'a3-shell', sessionId, timeCreated: now - 1000,
      data: { role: 'assistant', time: { created: now - 1000, completed: now - 500 } },
    },
    {
      id: 'u4', sessionId, timeCreated: now,
      data: { role: 'user', time: { created: now } },
    },
  ];

  const parts = [
    { id: 'p-u1', sessionId, messageId: 'u1', timeCreated: now - 6000, data: { type: 'text', text: 'Prompt one' } },
    { id: 'p-shell1', sessionId, messageId: 'a1-shell', timeCreated: now - 5000, data: { type: 'tool', tool: 'bash', state: { status: 'completed', input: { command: 'ls' }, output: 'a.txt' } } },
    { id: 'p-u2', sessionId, messageId: 'u2', timeCreated: now - 4000, data: { type: 'text', text: 'Prompt two' } },
    { id: 'p-a2', sessionId, messageId: 'a2', timeCreated: now - 3000, data: { type: 'text', text: 'Reply two' } },
    { id: 'p-u3', sessionId, messageId: 'u3', timeCreated: now - 2000, data: { type: 'text', text: 'Prompt three' } },
    { id: 'p-shell2', sessionId, messageId: 'a3-shell', timeCreated: now - 1000, data: { type: 'tool', tool: 'bash', state: { status: 'completed', input: { command: 'pwd' }, output: '/home' } } },
    { id: 'p-u4', sessionId, messageId: 'u4', timeCreated: now, data: { type: 'text', text: 'Prompt four' } },
  ];

  await page.route(new RegExp(`/api/session/${sessionId}(\\?|$)`), (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        session: { ...MOCK_SESSION, status: 'done' },
        messages,
        parts,
        totalMessages: messages.length,
      }),
    }),
  );

  await page.goto(SESSION_URL);
  await expect(page.getByTestId('session-layout')).toBeVisible();

  // All four user messages should be visible.
  for (const text of ['Prompt one', 'Prompt two', 'Prompt three', 'Prompt four']) {
    await expect(page.locator('.oc-msg-user', { hasText: text })).toBeVisible({ timeout: 3_000 });
  }

  // None of the user messages should have a "Queued" badge.
  const queuedBadges = page.locator('.oc-msg-queued-badge');
  await expect(queuedBadges).toHaveCount(0);
  // No user message should have the queued class.
  const queuedMessages = page.locator('.oc-msg-queued');
  await expect(queuedMessages).toHaveCount(0);
});

// NOTE: the in-thread "Queued" badge was removed on this branch (a
// mid-turn follow-up now surfaces in the compact queue list under the
// composer, not as a thread bubble — see the queue feature). The former
// "genuinely queued user message still shows the Queued badge" test was
// deleted because it asserted removed behaviour; the sibling tests above
// still assert the badge is ABSENT.

// ---------------------------------------------------------------------------
// Phone layout (small tall screens)
// ---------------------------------------------------------------------------

test.describe('phone viewport', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('conversation fills the screen; sidebar and details panel are hidden', async ({ mockedPage: page }) => {
    await page.goto(SESSION_URL);
    await expect(page.getByTestId('session-layout')).toBeVisible();
    await expect(page.getByTestId('session-sidebar')).toBeHidden();
    await expect(page.getByRole('complementary', { name: /Changes/ })).toBeHidden();

    // Regression: .session-main used to compute to 0px high at phone
    // widths, leaving the conversation invisible.
    const viewport = page.viewportSize()!;
    const main = await page.getByTestId('session-main').boundingBox();
    expect(main).not.toBeNull();
    expect(main!.height).toBeGreaterThan(viewport.height / 2);
    expect(main!.width).toBeGreaterThanOrEqual(viewport.width);
  });

  for (const directory of [MOCK_SESSION.directory, '/home/user/projects/a-very-long-project-name-that-must-fit-the-phone-header']) {
    test(`phone header keeps navigation, title, project settings, and actions separate for ${directory}`, async ({ mockedPage: page }) => {
      await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => route.fulfill({ json: {
        session: { ...MOCK_SESSION, directory }, messages: [], parts: [], totalMessages: 0,
      } }));
      await page.goto(SESSION_URL);

      await expect(page.getByRole('heading', { level: 1 }).getByText(MOCK_SESSION.title)).toBeVisible();
      await page.getByRole('button', { name: 'Open session details' }).click();
      const project = page.getByRole('group', { name: 'Session tools' }).getByRole('button', { name: 'Project quick settings' });
      await expect(project).toBeVisible();
      await expect(project).toHaveAttribute('title', directory);
      const heading = await page.getByRole('heading', { level: 1 }).boundingBox();
      const actions = await page.getByTestId('header-actions-row').boundingBox();
      expect(heading).not.toBeNull();
      expect(actions).not.toBeNull();
      expect(Math.abs(actions!.y - heading!.y)).toBeLessThanOrEqual(4);
      const projectBox = await project.boundingBox();
      expect(projectBox!.x + projectBox!.width).toBeLessThanOrEqual(page.viewportSize()!.width);
    });
  }

  test('sessions drawer opens, selects a session, and auto-closes', async ({ mockedPage: page }) => {
    await page.goto(SESSION_URL);
    await page.getByRole('button', { name: 'Open session details' }).click();
    await page.getByRole('button', { name: 'Open session list' }).click();
    await expect(page.getByTestId('session-sidebar')).toBeVisible();
    await expect(page.getByRole('heading').getByText('Sessions')).toBeVisible();

    await page.getByRole('button', { name: /Refactor auth module/ }).click();
    await expect(page).toHaveURL(`/session/${MOCK_SESSION_2.id}`);
    await expect(page.getByTestId('session-sidebar')).toBeHidden();
  });

  test('phone navigation remains usable over the sessions drawer', async ({ mockedPage: page }) => {
    await page.goto(SESSION_URL);
    await page.getByRole('button', { name: 'Open session details' }).click();
    await page.getByRole('button', { name: 'Open session list' }).click();
    await page.getByRole('navigation', { name: 'Phone navigation' }).getByRole('link', { name: 'Projects' }).click();
    await expect(page).toHaveURL('/projects');
  });

  test('details overlay opens full-width and closes with Escape', async ({ mockedPage: page }) => {
    await page.goto(SESSION_URL);
    await page.getByTestId('mobile-details-toggle').click();

    const panel = page.getByRole('complementary', { name: 'Changes' });
    await expect(panel).toBeVisible();
    const box = await panel.boundingBox();
    expect(box!.width).toBeGreaterThanOrEqual(page.viewportSize()!.width);

    await page.keyboard.press('Escape');
    await expect(page.getByRole('complementary', { name: /Changes/ })).toBeHidden();
  });

  test('selecting the active session closes the list without a return button', async ({ mockedPage: page }) => {
    await page.goto(SESSION_URL);
    await page.getByRole('button', { name: 'Open session details' }).click();
    const toggle = page.getByTestId('mobile-sessions-toggle');
    await expect(toggle).toHaveAccessibleName('Open session list');
    await toggle.click();
    await expect(page.getByTestId('session-sidebar')).toBeVisible();
    await expect(page.getByRole('button', { name: 'Close session list' })).toHaveCount(0);
    await page.getByTestId('session-sidebar').getByRole('button', { name: /Fix the login bug/ }).click();
    await expect(page.getByTestId('session-sidebar')).toBeHidden();
  });
});

test.describe('tablet viewport', () => {
  test.use({ viewport: { width: 820, height: 1180 } });

  test('keeps the inline sidebar and hides the phone toggles', async ({ mockedPage: page }) => {
    await page.goto(SESSION_URL);
    await expect(page.getByTestId('session-sidebar')).toBeVisible();
    await expect(page.getByTestId('mobile-sessions-toggle')).toBeHidden();
    await expect(page.getByTestId('mobile-details-toggle')).toBeHidden();
  });
});
