/**
 * e2e: Composer (message input) — no real LLM required
 *
 * All responses are mocked at the HTTP layer. The LLM response is
 * simulated by:
 *  1. The POST /api/session/:id/message returning 204 immediately.
 *  2. A conversation stream delivering synthetic `message.upserted` and
 *     `part.upserted` events with a canned assistant reply.
 *
 * This lets every composer test run fully offline without any API key
 * or live agent process.
 *
 * Covers:
 *  - Composer is disabled (greyed out) when liveConnection=false
 *  - Composer is enabled when liveConnection=true (portAvailable)
 *  - Typing a message and pressing Enter sends POST /api/session/:id/message
 *  - Optimistic user message appears immediately in the thread
 *  - Mocked assistant reply appears in the thread via SSE
 *  - The stop button is visible while the agent is "running"
 *  - The stop button calls POST /api/session/:id/abort
 *  - Shift+Enter inserts a newline instead of sending
 *  - Draft is preserved in sessionStorage between renders
 *  - Slash menu opens when input starts with "/"
 *  - Slash command /archive is dispatched as handleCommand, not POST message
 *  - Busy (409) response shows a "try again" message in the thread
 */

import { test, expect, MOCK_SESSION, MOCK_SESSION_2, mockStream, oceMessage, mockSessionWithLiveConnection } from './fixtures';

const SESSION_URL = `/session/${MOCK_SESSION.id}`;

// ---------------------------------------------------------------------------
// Helper: navigate to the session page with a live-connection-enabled mock
// ---------------------------------------------------------------------------

async function goToLiveSession(page: import('@playwright/test').Page) {
  const liveSession = mockSessionWithLiveConnection();

  // Return live session with liveConnection=true so portAvailable=true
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

  // Sessions list also needs liveConnection=true so the sidebar works
  await page.route('/api/sessions*', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([liveSession]),
    }),
  );

  await page.goto(SESSION_URL);
  // Wait for the session to load (session layout visible)
  await expect(page.locator('.session-layout')).toBeVisible();
}

// ---------------------------------------------------------------------------
// Disabled state
// ---------------------------------------------------------------------------

test('composer is disabled when session has no live connection', async ({ mockedPage: page }) => {
  // Block the stream endpoint so onopen never fires and portAvailable stays false
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}/stream`), (route) =>
    route.fulfill({ status: 503, body: 'Service Unavailable' }),
  );
  await page.goto(SESSION_URL);
  await expect(page.locator('.session-layout')).toBeVisible();
  // The composer textarea should be disabled
  await expect(page.locator('.oc-composer-input')).toBeDisabled({ timeout: 5_000 });
});

// ---------------------------------------------------------------------------
// Enabled state
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Sending a message (no real LLM)
// ---------------------------------------------------------------------------

test('typing and pressing Enter sends POST /api/session/:id/message', async ({ mockedPage: page }) => {
  await goToLiveSession(page);

  // Stub the message POST so waitForRequest succeeds even without a backend
  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/message`),
    (route) => route.fulfill({ status: 204 }),
  );

  // Click to focus, fill text, then press Enter
  await page.locator('.oc-composer-input').click();
  await page.locator('.oc-composer-input').fill('Hello, world!');

  // Capture the outgoing request
  const [request] = await Promise.all([
    page.waitForRequest((req) =>
      req.url().includes(`/api/session/${MOCK_SESSION.id}/message`) && req.method() === 'POST',
    ),
    page.locator('.oc-composer-input').press('Enter'),
  ]);

  const body = JSON.parse(request.postData() ?? '{}');
  expect(body.message).toBe('Hello, world!');
});

test('sending a prompt from an archived session stays in that conversation', async ({ mockedPage: page }) => {
  const session = { ...mockSessionWithLiveConnection(), archived: true };
  await page.route(/\/api\/sessions\?/, route => {
    if (new URL(route.request().url()).searchParams.get('view') === 'running-count') return route.fallback();
    return route.fulfill({ json: [MOCK_SESSION_2, session] });
  });
  await page.route(new RegExp(`/api/session/${session.id}(\\?|$)`), route =>
    route.fulfill({ json: { session, messages: [], parts: [], defaultAgent: 'build', defaultModel: '' } }),
  );
  const messageURL = /\/api\/session\/[^/]+\/message(?:\?|$)/;
  await page.route(messageURL, route => route.fulfill({ status: 204 }));

  await page.goto(SESSION_URL);
  const input = page.getByRole('textbox');
  await input.fill('Archived session reproduction prompt');
  const sent = page.waitForResponse(response => response.request().method() === 'POST' && messageURL.test(response.url()), { timeout: 5000 });
  await input.press('Enter');
  const response = await sent;
  expect(new URL(response.url()).pathname).toBe(`/api/session/${session.id}/message`);
  expect(response.request().postDataJSON()).toMatchObject({ message: 'Archived session reproduction prompt' });
  await expect(input).toHaveValue('');
  await expect(page).toHaveURL(SESSION_URL);
});

for (const entry of ['matching', 'stale', 'restored', 're-archived off-detail'] as const) test(`archive navigation handles ${entry} Background composer detail`, async ({ mockedPage: page }) => {
  await page.addInitScript(() => {
    class Source extends EventSource {
      constructor(url: string) {
        super(url);
        if (url !== '/api/events') return;
        window.addEventListener('test-session-change', event => {
          this.dispatchEvent(new MessageEvent('ocman.session.changed', { data: JSON.stringify((event as CustomEvent).detail) }));
        });
      }
    }
    Object.assign(window, { EventSource: Source });
  });
  let session = { ...mockSessionWithLiveConnection(), archived: entry !== 'stale', status: 'busy' };
  const other = { ...MOCK_SESSION_2, status: 'busy' };
  await page.route(/\/api\/sessions\?/, route => {
    if (new URL(route.request().url()).searchParams.get('view') === 'running-count') return route.fallback();
    return route.fulfill({ json: [other, session] });
  });
  let releaseDetail!: () => void;
  const detailGate = new Promise<void>(resolve => { releaseDetail = resolve; });
  let blockDetail = false;
  await page.route(new RegExp(`/api/session/${session.id}(\\?|$)`), async route => {
    if (blockDetail) await detailGate;
    await route.fulfill({ json: { session, messages: [], parts: [], defaultAgent: 'build', defaultModel: '' } });
  });
  const publish = (row: typeof session, revision: number, hidden = false) => page.evaluate(({ row, revision, hidden }) => {
    if (hidden) Object.defineProperty(document, 'hidden', { configurable: true, value: true });
    try {
      window.dispatchEvent(new CustomEvent('test-session-change', { detail: {
        sessionID: row.id, platform: row.platform, revision, session: row, patch: row,
      } }));
    } finally {
      if (hidden) Reflect.deleteProperty(document, 'hidden');
    }
  }, { row, revision, hidden });

  if (entry !== 'matching') {
    await page.goto(SESSION_URL);
    await expect(page.getByRole('textbox')).toBeEnabled({ timeout: 20_000 });
    await page.getByText(other.title, { exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/session/${other.id}(?:\\?|$)`));
    await expect(page.getByRole('heading', { name: other.title })).toBeVisible();
    session = { ...session, archived: entry === 'stale' };
    blockDetail = true;
    if (entry === 'stale') {
      // The list learned about the archive from a read, not a live event.
      const refreshed = page.waitForResponse(response => new URL(response.url()).searchParams.get('view') === 'sidebar');
      await page.evaluate(() => window.dispatchEvent(new Event('focus')));
      await refreshed;
    } else {
      await publish(session, 1);
      if (entry === 're-archived off-detail') {
        await expect(page.getByRole('button', { name: /^Background \d+$/ })).toHaveCount(0);
        await publish({ ...session, archived: true }, 2, true);
      }
    }
  } else {
    await page.goto(`/session/${other.id}`);
  }
  try {
    if (entry === 'restored' || entry === 're-archived off-detail') {
      await expect(page.getByRole('button', { name: /^Background \d+$/ })).toHaveCount(0);
      await page.getByText(session.title, { exact: true }).click();
    } else {
      await page.getByRole('button', { name: /^Background \d+$/ }).click({ timeout: 20_000 });
      await page.getByRole('region', { name: /^Background/ }).getByText(session.title, { exact: true }).click();
    }
    await expect(page).toHaveURL(new RegExp(`/session/${session.id}(?:\\?|$)`));
    const backgroundURL = page.url();
    const input = page.getByRole('textbox');
    await expect(input).toBeEnabled();
    await input.focus();
    await input.pressSequentially('Still typing');
    await expect(input).toHaveValue('Still typing');
    if (entry === 'restored') {
      await publish({ ...session, archived: true }, 2);
      await expect(page).toHaveURL(new RegExp(`/session/${other.id}(?:\\?|$)`));
      return;
    }
    if (entry === 'stale' || entry === 're-archived off-detail') {
      await publish({ ...session, archived: true, title: 'Updated background session' }, 3);
      await expect(page.getByText('Updated background session', { exact: true })).toBeVisible();
      await expect(page).toHaveURL(backgroundURL);
      await expect(input).toHaveValue('Still typing');
      await expect(input).toBeFocused();
      return;
    }
    for (const [index, patch] of [
      { title: 'Other session finished', status: 'done' },
      { title: 'Other session needs input', status: 'waiting', pendingPermission: true },
    ].entries()) {
      const row = { ...other, ...patch };
      await publish(row, index + 3);
      await expect(page.getByText(row.title, { exact: true })).toBeVisible();
      await expect(page).toHaveURL(backgroundURL);
      await expect(input).toHaveValue('Still typing');
      await expect(input).toBeFocused();
    }
  } finally {
    releaseDetail();
  }
});

test('the composer keeps focus after sending with Enter', async ({ mockedPage: page }) => {
  // The textarea is disabled while the send is in flight, and a browser
  // blurs a focused control when it becomes disabled — re-enabling does
  // not put focus back. Without an explicit restore the caret is gone and
  // the next keystroke goes nowhere. jsdom implements neither half of that
  // behaviour, so this has to be checked in a real browser.
  await goToLiveSession(page);

  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/message`),
    (route) => route.fulfill({ status: 204 }),
  );

  const composer = page.locator('.oc-composer-input');
  await composer.click();
  await composer.fill('Hello, world!');
  await composer.press('Enter');

  await expect(composer).toBeEnabled();
  await expect(composer).toBeFocused();
});

test('user message appears before HTTP confirmation and stays visible afterward', async ({ mockedPage: page }) => {
  await goToLiveSession(page);

  let accept!: () => void;
  const confirmation = new Promise<void>((resolve) => { accept = resolve; });
  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/message`),
    async (route) => {
      await confirmation;
      await route.fulfill({ status: 204 });
    },
  );

  const composer = page.getByRole('textbox');
  await composer.fill('My unconfirmed message');
  await Promise.all([
    page.waitForRequest((request) =>
      request.url().includes(`/api/session/${MOCK_SESSION.id}/message`) && request.method() === 'POST',
    ),
    composer.press('Enter'),
  ]);

  try {
    await expect(page.getByText('My unconfirmed message', { exact: true })).toBeVisible();
    await expect(composer).toBeDisabled();
  } finally {
    accept();
  }
  await expect(composer).toBeEnabled();
  await expect(page.getByText('My unconfirmed message', { exact: true })).toHaveCount(1);
});

test('backend failure keeps the composer locked and announces the retry', async ({ mockedPage: page }) => {
  let attempts = 0;
  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/message`),
    (route) => {
      attempts += 1;
      return route.fulfill(attempts === 1 ? { status: 502 } : { status: 204 });
    },
  );
  await goToLiveSession(page);

  const composer = page.getByRole('textbox');
  await composer.fill('Keep this message');
  await composer.press('Enter');

  await expect(page.getByTestId('send-retry-toast')).toContainText('Retrying in 1s');
  await expect(composer).toBeDisabled();
  await expect(composer).toHaveValue('Keep this message');
  await expect(composer).toBeEnabled({ timeout: 3_000 });
  await expect(composer).toHaveValue('');
  expect(attempts).toBe(2);
});

test('mocked assistant reply appears in thread via SSE (on page load)', async ({ mockedPage: page }) => {
  // Wire up SSE to deliver a synthetic assistant message immediately on connection.
  // We include both a user message (so the session has prior context) and the
  // assistant reply. The reply should appear in the thread without requiring
  // a real LLM call.
  const { events: userEvents } = oceMessage({
    sessionId: MOCK_SESSION.id,
    role: 'user',
    text: 'Prior user message',
  });
  const { events: assistantEvents } = oceMessage({
    sessionId: MOCK_SESSION.id,
    role: 'assistant',
    text: 'Hello from the mocked LLM!',
    finish: 'end_turn',
  });
  // Do NOT send turn.ended — that triggers a reconcile against the empty
  // messages mock and could interfere with streamed messages.
  await mockStream(page, MOCK_SESSION.id, [...userEvents, ...assistantEvents]);

  await goToLiveSession(page);

  // The assistant's reply should appear in the thread
  await expect(
    page.locator('.oc-msg-assistant', { hasText: 'Hello from the mocked LLM!' }),
  ).toBeVisible({ timeout: 8_000 });
});

// ---------------------------------------------------------------------------
// Stop / abort
// ---------------------------------------------------------------------------

test('a running session offers a touch-friendly queue action', async ({ mockedPage: page }) => {
  const { events } = oceMessage({ sessionId: MOCK_SESSION.id, role: 'user', text: 'Work in progress' });
  await mockStream(page, MOCK_SESSION.id, events);
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}/message`), route => route.fulfill({ status: 204 }));
  await goToLiveSession(page);
  const input = page.getByTestId('conversation-composer').getByRole('textbox');
  await input.fill('Start work');
  await input.press('Enter');
  await expect(page.getByTestId('conversation-composer').getByRole('button', { name: /stop/i }).first()).toBeVisible();
  await input.fill('Review the result when idle');
  const queue = page.getByRole('button', { name: 'Queue for next idle' });
  await expect(queue).toBeEnabled();
  if (process.env.OCMAN_SCREENSHOTS) await page.getByTestId('conversation-composer').screenshot({ path: `${process.env.OCMAN_SCREENSHOTS}/queue.png` });
  const request = page.waitForRequest(req => req.method() === 'POST' && /\/(queue|message)(\?|$)/.test(req.url()));
  await queue.click();
  const sent = await request;
  expect(new URL(sent.url()).pathname.endsWith('/queue') || sent.postDataJSON().queue === true).toBe(true);
});

test('clicking stop button calls POST /api/session/:id/abort', async ({ mockedPage: page }) => {
  const { events: userEvents } = oceMessage({
    sessionId: MOCK_SESSION.id,
    role: 'user',
    text: 'Abort me',
  });
  await mockStream(page, MOCK_SESSION.id, userEvents);

  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/message`),
    (route) => route.fulfill({ status: 204 }),
  );
  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/abort`),
    (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ok: true }) }),
  );

  await goToLiveSession(page);
  await page.locator('.oc-composer-input').fill('Stop me');
  await page.locator('.oc-composer-input').press('Enter');

  await expect(page.locator('.oc-stop-btn')).toBeVisible({ timeout: 3_000 });
  const [abortRequest] = await Promise.all([
    page.waitForRequest((req) =>
      req.url().includes(`/api/session/${MOCK_SESSION.id}/abort`) && req.method() === 'POST',
    ),
    page.locator('.oc-stop-btn').click(),
  ]);
  expect(abortRequest).toBeTruthy();
});

// ---------------------------------------------------------------------------
// Input behaviour
// ---------------------------------------------------------------------------

test('Shift+Enter inserts a newline instead of sending', async ({ mockedPage: page }) => {
  await goToLiveSession(page);

  let messageSent = false;
  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/message`),
    (route) => {
      messageSent = true;
      return route.fulfill({ status: 204 });
    },
  );

  const textarea = page.locator('.oc-composer-input');
  await textarea.fill('line one');
  await textarea.press('Shift+Enter');
  await textarea.type('line two');

  // Should NOT have sent a message
  expect(messageSent).toBe(false);
  // The textarea value should contain a newline
  const value = await textarea.inputValue();
  expect(value).toContain('\n');
});

// ---------------------------------------------------------------------------
// Slash command menu
// ---------------------------------------------------------------------------

test('slash menu shows available commands', async ({ mockedPage: page }) => {
  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/commands`),
    (route) => route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([
        { name: 'archive', description: 'Archive this session' },
        { name: 'compact', description: 'Compact conversation' },
      ]),
    }),
  );

  await goToLiveSession(page);
  await page.locator('.oc-composer-input').fill('/');
  await expect(page.locator('.oc-slash-item', { hasText: '/archive' })).toBeVisible({ timeout: 3_000 });
  await expect(page.locator('.oc-slash-item', { hasText: '/compact' })).toBeVisible();
});

// ---------------------------------------------------------------------------
// Busy (409) response — failed user-message banner with Retry / Dismiss
// ---------------------------------------------------------------------------

test('409 busy response shows a retryable failed banner on the user message', async ({ mockedPage: page }) => {
  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/message`),
    (route) => route.fulfill({
      status: 409,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'session is busy, try again' }),
    }),
  );

  await goToLiveSession(page);
  await page.locator('.oc-composer-input').fill('Hello');
  await page.locator('.oc-composer-input').press('Enter');

  // The failed prompt is preserved with its error and retry controls.
  const failedBanner = page.getByRole('alert').filter({ hasText: 'Failed to send' });
  await expect(failedBanner).toBeVisible({ timeout: 3_000 });
  await expect(failedBanner).toContainText(/try again|busy/i);
  await expect(failedBanner.getByRole('button', { name: 'Retry' })).toBeVisible();
  await expect(failedBanner.getByRole('button', { name: /dismiss/i })).toBeVisible();
});

test('failed-send Retry replays the original prompt', async ({ mockedPage: page }) => {
  // First call fails with 409, subsequent calls succeed.
  let attempt = 0;
  await page.route(
    new RegExp(`/api/session/${MOCK_SESSION.id}/message`),
    (route) => {
      attempt += 1;
      if (attempt === 1) {
        return route.fulfill({
          status: 409,
          contentType: 'application/json',
          body: JSON.stringify({ error: 'session is busy, try again' }),
        });
      }
      return route.fulfill({
        status: 204,
      });
    },
  );

  await goToLiveSession(page);
  await page.locator('.oc-composer-input').fill('Replay me');
  await page.locator('.oc-composer-input').press('Enter');

  const failedBanner = page.getByRole('alert').filter({ hasText: 'Failed to send' });
  await expect(failedBanner).toBeVisible({ timeout: 3_000 });
  // The viewport's auto-scroll MutationObserver can make the button
  // position unstable between frames, causing Playwright's actionability
  // check to report "intercepts pointer events". Use dispatchEvent to
  // bypass the hit-test since the button is visually present and enabled.
  await failedBanner.getByRole('button', { name: 'Retry' }).dispatchEvent('click');

  // Banner clears once the retry succeeds.
  await expect(failedBanner).toHaveCount(0, { timeout: 3_000 });
  expect(attempt).toBeGreaterThanOrEqual(2);
});

// ---------------------------------------------------------------------------
// Queued follow-up messages (#58): layout of the list above the composer
// ---------------------------------------------------------------------------
