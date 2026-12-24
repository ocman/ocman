import { test, expect, makeCapabilitiesWithPort, mockSessionWithLiveConnection, mockStream, MOCK_SESSION, MOCK_SESSION_2, type Page } from './fixtures';

interface Exchange { id: number; question: string; answer?: string; status: string; error?: string; askedAt: number; finishedAt?: number }
interface Aside { number: number; askedAt: number; dismissed?: boolean; exchanges: Exchange[] }

/** A small stand-in for the owner's aside store. */
async function mockAsides(page: Page, asides: Aside[], supported = true) {
  const capabilities = makeCapabilitiesWithPort();
  await page.route('/api/capabilities', (route) => route.fulfill({ json: { ...capabilities,
    platforms: capabilities.platforms.map((platform) => ({ ...platform, capabilities: { ...platform.capabilities, asides: supported } })) } }));
  const session = { ...mockSessionWithLiveConnection(), status: 'busy' };
  const at = Date.now() - 60_000;
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => route.fulfill({ json: { session, totalMessages: 2,
    messages: [{ id: 'u1', sessionId: session.id, timeCreated: at, data: { role: 'user', time: { created: at } } },
      { id: 'a1', sessionId: session.id, timeCreated: at + 1_000, data: { role: 'assistant', time: { created: at + 1_000 } } }],
    parts: [{ id: 'p1', messageId: 'u1', sessionId: session.id, data: { type: 'text', text: 'Refactor the auth middleware' } },
      { id: 'p2', messageId: 'a1', sessionId: session.id, data: { type: 'text', text: 'Reading the token code.' } }] } }));
  await mockStream(page, MOCK_SESSION.id, [{ type: 'session.status', status: 'busy' }]);
  const posts: string[] = [];
  page.on('request', (request) => {
    const path = new URL(request.url()).pathname;
    if (request.method() !== 'GET' && path.startsWith(`/api/session/${MOCK_SESSION.id}/`)) posts.push(path.split(`${MOCK_SESSION.id}/`)[1]);
  });
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}/asides`), (route) => {
    const [, number, operation] = /asides(?:\/(\d+)\/(\w+))?/.exec(new URL(route.request().url()).pathname)!;
    const body = route.request().postDataJSON() as { question: string } | null;
    const now = Date.now();
    let touched = Number(number) || undefined;
    const aside = asides.find((candidate) => candidate.number === touched);
    const answer = (list: Exchange[], question: string) => list.push({ id: list.length + 1, question, status: 'answered', answer: `Answer to: ${question}`, askedAt: now, finishedAt: now });
    if (route.request().method() === 'POST') {
      if (!operation) {
        touched = asides.length + 1;
        const exchanges: Exchange[] = [];
        answer(exchanges, body!.question);
        asides.push({ number: touched, askedAt: now, exchanges });
      } else if (!aside) return route.fulfill({ status: 404, body: `There is no btw-${touched} in this conversation.` });
      else if (operation === 'reply') answer(aside.exchanges, body!.question);
      else if (operation === 'retry') { const { question } = aside.exchanges.pop()!; answer(aside.exchanges, question); }
      else if (operation === 'stop') Object.assign(aside.exchanges.at(-1)!, { status: 'failed', error: 'Stopped before it was answered.' });
      else aside.dismissed = operation === 'dismiss';
    }
    return route.fulfill({ json: { asides, number: touched } });
  });
  await page.goto(`/session/${MOCK_SESSION.id}`);
  return posts;
}

const card = (page: Page, number: number) => page.getByRole('region', { name: `btw-${number}, side question` });

for (const width of [1440, 390]) {
  test(`a side question never touches the main thread at ${width}px`, async ({ mockedPage: page }, testInfo) => {
    await page.setViewportSize({ width, height: 844 });
    const posts = await mockAsides(page, []);
    const composer = page.getByRole('textbox', { name: 'Message' });
    await composer.fill('/btw why two caches?');
    await expect(page.getByText("Side question. The main agent won't see this")).toBeVisible();
    await page.getByRole('button', { name: 'Ask', exact: true }).click();
    await expect(card(page, 1)).toContainText('Answer to: why two caches?');
    await expect(card(page, 1)).toContainText('Not seen by the main agent');
    await expect(composer).toHaveValue('');

    // The card's reply box leaves the main draft alone.
    await composer.fill('main draft');
    await card(page, 1).getByRole('button', { name: 'Reply to btw-1' }).click();
    const reply = page.getByRole('textbox', { name: 'Reply to btw-1' });
    await expect(reply).toBeFocused();
    await reply.fill('unsent');
    await reply.press('Escape');
    await expect(reply).toHaveCount(0);
    await page.keyboard.press('Enter');
    await expect(composer).toHaveValue('main draft');
    await card(page, 1).getByRole('button', { name: 'Reply to btw-1' }).click();
    await expect(reply).toHaveValue('unsent');
    await reply.fill('still needed?');
    await reply.press('Enter');
    await expect(card(page, 1)).toContainText('Answer to: still needed?');

    await composer.fill('/btw @btw-1 and mobile?');
    await expect(page.getByText("Replying to btw-1. The main agent won't see this")).toBeVisible();
    await composer.press('Enter');
    await expect(card(page, 1)).toContainText('Answer to: and mobile?');
    await expect(card(page, 1).getByRole('button', { name: /^Show \d earlier messages$/ })).toBeVisible();
    await card(page, 1).screenshot({ path: testInfo.outputPath('aside.png') });

    await composer.fill('/btw @btw-7 hm');
    await composer.press('Enter');
    await expect(page.getByRole('alert')).toContainText('There is no btw-7 in this conversation.');
    await expect(composer).toHaveValue('/btw @btw-7 hm');
    expect(posts.filter((path) => !path.startsWith('asides'))).toEqual([]);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
}

test('stops, retries, dismisses and survives a reload', async ({ mockedPage: page }) => {
  await mockAsides(page, [{ number: 1, askedAt: Date.now() - 1_000, exchanges: [{ id: 1, question: 'which tests?', status: 'answering', askedAt: 1 }] }]);
  await expect(card(page, 1)).toContainText('Answering…');
  await card(page, 1).getByRole('button', { name: 'Stop btw-1' }).click();
  await expect(card(page, 1)).toContainText('Stopped before it was answered.');
  await card(page, 1).getByRole('button', { name: 'Retry btw-1' }).click();
  await expect(card(page, 1)).toContainText('Answer to: which tests?');
  await card(page, 1).getByRole('button', { name: 'Dismiss btw-1' }).click();
  await page.reload();
  const dismissed = page.getByRole('region', { name: 'btw-1, dismissed side question' });
  await expect(dismissed).toContainText('btw-1 dismissed');
  await dismissed.getByRole('button', { name: 'Show btw-1' }).click();
  await expect(card(page, 1)).toContainText('Answer to: which tests?');
});

test('loads older history to show a reply to an earlier side question', async ({ mockedPage: page }) => {
  const at = Date.now() - 3_600_000;
  await mockAsides(page, [{ number: 1, askedAt: at + 500, exchanges: [{ id: 1, question: 'old?', answer: 'yes', status: 'answered', askedAt: at, finishedAt: at }] }]);
  const text = (id: string, created: number, role: string) => ({
    message: { id, sessionId: MOCK_SESSION.id, timeCreated: created, data: { role, time: { created } } },
    part: { id: `p-${id}`, messageId: id, sessionId: MOCK_SESSION.id, data: { type: 'text', text: `text ${id}` } } });
  const recent = Array.from({ length: 30 }, (_, i) => text(`new${i}`, at + 1_800_000 + i, i % 2 ? 'assistant' : 'user'));
  const older = [text('old0', at, 'user'), text('old1', at + 1_000, 'assistant')];
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => {
    const rows = Number(new URL(route.request().url()).searchParams.get('offset')) ? older : recent;
    return route.fulfill({ json: { session: { ...mockSessionWithLiveConnection(), status: 'idle' }, totalMessages: 32, messages: rows.map((row) => row.message), parts: rows.map((row) => row.part) } });
  });
  await page.reload();
  await expect(page.getByText('text new29')).toBeVisible();
  await expect(card(page, 1)).toHaveCount(0);
  const composer = page.getByRole('textbox', { name: 'Message' });
  await composer.fill('/btw @btw-1 and now?');
  await composer.press('Enter');
  await expect(card(page, 1)).toContainText('Answer to: and now?');
  await expect(card(page, 1)).toBeInViewport();
});

test('shows a reply to a side question from far before the loaded history', async ({ mockedPage: page }) => {
  const total = 600;
  const start = Date.now() - 3_600_000;
  const at = start + 40_500;
  await mockAsides(page, [{ number: 1, askedAt: at, exchanges: [{ id: 1, question: 'old?', answer: 'yes', status: 'answered', askedAt: at, finishedAt: at }] }]);
  const rows = Array.from({ length: total }, (_, i) => ({ id: `m${i}`, sessionId: MOCK_SESSION.id, timeCreated: start + i * 1_000, data: { role: i % 2 ? 'assistant' : 'user', time: { created: start + i * 1_000 } } }));
  let broken = true;
  const reads: { limit: number; offset: number }[] = [];
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => {
    const query = new URL(route.request().url()).searchParams;
    const [limit, offset] = [Number(query.get('limit') || 30), Number(query.get('offset'))];
    if (offset) reads.push({ limit, offset });
    if (offset && broken) return route.fulfill({ status: 500, body: 'offline' });
    const messages = rows.slice(Math.max(0, total - offset - limit), total - offset);
    return route.fulfill({ json: { session: { ...mockSessionWithLiveConnection(), status: 'idle' }, totalMessages: total, messages,
      parts: messages.map((row) => ({ id: `p-${row.id}`, messageId: row.id, sessionId: row.sessionId, data: { type: 'text', text: `text ${row.id}.` } })) } });
  });
  await page.reload();
  await expect(page.getByText('text m599.')).toBeVisible();
  const composer = page.getByRole('textbox', { name: 'Message' });
  await composer.fill('/btw @btw-1 and now?');
  await composer.press('Enter');
  const failed = page.getByText('Older messages could not be loaded, so btw-1 is out of view.');
  await expect(failed).toBeVisible();
  const afterFailure = reads.length;
  await page.waitForTimeout(500);
  expect(reads).toHaveLength(afterFailure);
  broken = false;
  await page.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(card(page, 1)).toContainText('Answer to: and now?');
  await expect(card(page, 1)).toBeInViewport();
  await expect(failed).toHaveCount(0);
  expect(reads.length - afterFailure).toBeLessThanOrEqual(total / 30 + 2);
  expect(Math.max(...reads.map((read) => read.limit))).toBeLessThanOrEqual(31);
});

test('shows replies to side questions from different old parts, each between its own messages', async ({ mockedPage: page }) => {
  const total = 180;
  const start = Date.now() - 3_600_000;
  const asked = (number: number, at: number) => ({ number, askedAt: at, exchanges: [{ id: 1, question: `old ${number}?`, answer: 'yes', status: 'answered', askedAt: at, finishedAt: at }] });
  // One before the first message, one near it, one in between.
  await mockAsides(page, [asked(1, start - 500), asked(2, start + 40_500), asked(3, start + 100_500)]);
  const rows = Array.from({ length: total }, (_, i) => ({ id: `m${i}`, sessionId: MOCK_SESSION.id, timeCreated: start + i * 1_000, data: { role: i % 2 ? 'assistant' : 'user', time: { created: start + i * 1_000 } } }));
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}(\\?|$)`), (route) => {
    const query = new URL(route.request().url()).searchParams;
    const [limit, offset] = [Number(query.get('limit') || 30), Number(query.get('offset'))];
    const messages = rows.slice(Math.max(0, total - offset - limit), total - offset);
    return route.fulfill({ json: { session: { ...mockSessionWithLiveConnection(), status: 'idle' }, totalMessages: total, messages,
      parts: messages.map((row) => ({ id: `p-${row.id}`, messageId: row.id, sessionId: row.sessionId, data: { type: 'text', text: `text ${row.id}.` } })) } });
  });
  await page.reload();
  await expect(page.getByText('text m179.')).toBeVisible();
  const composer = page.getByRole('textbox', { name: 'Message' });
  for (const [number, neighbour] of [[2, 'text m40.'], [3, 'text m100.'], [1, 'text m0.']] as const) {
    await composer.fill(`/btw @btw-${number} and now?`);
    await composer.press('Enter');
    await expect(card(page, number)).toContainText('Answer to: and now?');
    await expect(card(page, number)).toBeInViewport();
    const [cardBox, rowBox] = await Promise.all([card(page, number).boundingBox(), page.getByText(neighbour).boundingBox()]);
    const [upper, lower] = number === 1 ? [cardBox!, rowBox!] : [rowBox!, cardBox!];
    expect(lower.y).toBeGreaterThanOrEqual(upper.y + upper.height - 1);
    expect(lower.y - upper.y - upper.height).toBeLessThan(120);
  }
  await expect(page.getByText('is out of view')).toHaveCount(0);
});

test('says that side questions could not be loaded where asking is not offered', async ({ mockedPage: page }) => {
  await mockAsides(page, [], false);
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}/asides`), (route) => route.fulfill({ status: 500, body: 'offline' }));
  await page.reload();
  await expect(page.getByText('Side questions could not be loaded.')).toBeVisible({ timeout: 20_000 });
});

test('does not carry a reply over to another session', async ({ mockedPage: page }) => {
  const at = Date.now() - 3_600_000;
  await mockAsides(page, [{ number: 1, askedAt: at, exchanges: [{ id: 1, question: 'old?', answer: 'yes', status: 'answered', askedAt: at, finishedAt: at }] }]);
  const composer = page.getByRole('textbox', { name: 'Message' });
  await composer.fill('/btw @btw-1 and now?');
  await composer.press('Enter');
  await expect(card(page, 1)).toContainText('Answer to: and now?');
  // The other session has a card with the same number, far above its loaded history.
  const rows = Array.from({ length: 30 }, (_, i) => ({ id: `o${i}`, sessionId: MOCK_SESSION_2.id, timeCreated: at + 1_800_000 + i, data: { role: 'user', time: { created: at + 1_800_000 + i } } }));
  let paged = 0;
  await page.route(new RegExp(`/api/session/${MOCK_SESSION_2.id}(\\?|$)`), (route) => {
    if (Number(new URL(route.request().url()).searchParams.get('offset'))) paged++;
    return route.fulfill({ json: { session: MOCK_SESSION_2, totalMessages: 90, messages: rows, parts: rows.map((row) => ({ id: `p-${row.id}`, messageId: row.id, sessionId: row.sessionId, data: { type: 'text', text: `other ${row.id}` } })) } });
  });
  await page.route(new RegExp(`/api/session/${MOCK_SESSION_2.id}/asides`), (route) => route.fulfill({ json: { asides: [{ number: 1, askedAt: at, exchanges: [{ id: 1, question: 'theirs', answer: 'x', status: 'answered', askedAt: at, finishedAt: at }] }] } }));
  await page.getByTestId('session-sidebar').getByRole('button', { name: new RegExp(MOCK_SESSION_2.title) }).click();
  await expect(page.getByText('other o29')).toBeInViewport();
  await page.waitForTimeout(500);
  expect(paged).toBe(0);
  await expect(page.getByText('other o29')).toBeInViewport();
});

test('prints the conversation without its side questions', async ({ mockedPage: page }) => {
  const exchanges = [{ id: 1, question: 'which tests?', answer: 'auth_test.go', status: 'answered', askedAt: 1, finishedAt: 2 }];
  await mockAsides(page, [{ number: 1, askedAt: Date.now() - 1_000, exchanges }, { number: 2, askedAt: Date.now() - 900, dismissed: true, exchanges }]);
  await expect(card(page, 1)).toBeVisible();
  await page.emulateMedia({ media: 'print' });
  await expect(page.getByText('Reading the token code.')).toBeVisible();
  await expect(page.getByText('auth_test.go')).toBeHidden();
  await expect(page.getByText('btw-2 dismissed')).toBeHidden();
});

test('hides /btw where tools cannot be switched off, but keeps earlier answers readable', async ({ mockedPage: page }) => {
  const posts = await mockAsides(page, [{ number: 1, askedAt: Date.now() - 1_000, exchanges: [{ id: 1, question: 'which tests?', answer: 'auth_test.go', status: 'answered', askedAt: 1, finishedAt: 2 }] }], false);
  await expect(card(page, 1)).toContainText('auth_test.go');
  await expect(card(page, 1).getByRole('button', { name: 'Reply to btw-1' })).toHaveCount(0);
  await page.getByRole('textbox', { name: 'Message' }).fill('/btw');
  await expect(page.getByRole('option', { name: /btw/ })).toHaveCount(0);
  await page.getByRole('textbox', { name: 'Message' }).fill('/btw\nsecret question');
  await page.getByRole('textbox', { name: 'Message' }).press('Enter');
  await expect(page.getByRole('alert')).toContainText('Side questions are not available on this platform.');
  expect(posts).toEqual([]);
});

for (const width of [1440, 390]) {
  test(`shares a side question only when it is referenced at ${width}px`, async ({ mockedPage: page }, testInfo) => {
    await page.setViewportSize({ width, height: 844 });
    const aside: Aside & { sharedThrough?: number } = { number: 1, askedAt: Date.now() - 1_000, exchanges: [{ id: 1, question: 'why two caches?', answer: 'For remote sessions.', status: 'answered', askedAt: 1, finishedAt: 2 }] };
    const failed: Aside = { number: 2, askedAt: Date.now() - 900, exchanges: [{ id: 1, question: 'ttl?', error: 'Overloaded.', status: 'failed', askedAt: 1, finishedAt: 2 }] };
    const posts = await mockAsides(page, [aside, failed]);
    const sent: string[] = [];
    await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}/message`), (route) => {
      const { message, shareAsides } = route.request().postDataJSON() as { message: string; shareAsides?: boolean };
      sent.push(shareAsides ? message : `literal: ${message}`);
      return route.fulfill({ status: 204 });
    });
    const composer = page.getByRole('textbox', { name: 'Message' });
    await composer.fill('use @btw-2');
    await composer.press('Enter');
    await expect(page.getByRole('alert')).toContainText('btw-2 has no answer to share.');
    await expect(composer).toHaveValue('use @btw-2');
    expect(sent).toEqual([]);

    await composer.fill('/btw half a question');
    await card(page, 1).getByRole('button', { name: 'Use btw-1 in main thread' }).click();
    await expect(card(page, 1).getByRole('alert')).toContainText('Send or clear the command');
    await expect(composer).toHaveValue('/btw half a question');

    await composer.fill('do what');
    await card(page, 1).getByRole('button', { name: 'Use btw-1 in main thread' }).click();
    await expect(composer).toHaveValue('do what @btw-1 ');
    await expect(composer).toBeFocused();
    await expect(page.getByText('Shares btw-1 with the main agent')).toBeVisible();
    await page.locator('[data-perf="composer"]').screenshot({ path: testInfo.outputPath('sharing.png') });
    await composer.press('Enter');
    await expect.poll(() => sent).toEqual(['do what @btw-1']);
    expect(posts.filter((path) => path.startsWith('message'))).toHaveLength(1);
    aside.sharedThrough = 1;
    await card(page, 1).getByRole('button', { name: 'Reply to btw-1' }).click();
    await page.getByRole('textbox', { name: 'Reply to btw-1' }).fill('and mobile?');
    await page.getByRole('textbox', { name: 'Reply to btw-1' }).press('Enter');
    await expect(card(page, 1)).toContainText('Partly shared with the main agent');
    if (width === 390) await card(page, 1).getByRole('button', { name: 'Show 2 earlier messages' }).click();
    await expect(card(page, 1)).toContainText('Shared up to here');
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  });
}

test('continues a side question as a normal session', async ({ mockedPage: page }) => {
  const posts = await mockAsides(page, [{ number: 1, askedAt: Date.now() - 1_000, exchanges: [{ id: 1, question: 'why?', answer: 'Because.', status: 'answered', askedAt: 1, finishedAt: 2 }] }]);
  const start = { title: 'why?', message: 'context and request', directory: '/repo', model: 'p/m' };
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}/asides/1/continue`), (route) => route.fulfill({ json: start }));
  let started: Record<string, unknown> = {};
  await page.route('/api/sessions/start', (route) => {
    started = route.request().postDataJSON() as Record<string, unknown>;
    return route.fulfill({ json: { sessionId: 'ses_side', platform: 'opencode', remoteId: 'local', directory: '/repo', firstMessageSent: true, firstMessageError: '' } });
  });
  await card(page, 1).getByRole('button', { name: 'Continue btw-1 as session' }).click();
  await expect(page).toHaveURL(/\/session\/ses_side/);
  expect(started).toMatchObject({ directory: '/repo', platform: 'opencode', title: 'why?', send: { message: start.message, model: 'p/m' } });
  expect(posts).toEqual(['asides/1/continue']);
});

test('stays where the user went while a side question becomes a session', async ({ mockedPage: page }) => {
  await mockAsides(page, [{ number: 1, askedAt: Date.now() - 1_000, exchanges: [{ id: 1, question: 'why?', answer: 'Because.', status: 'answered', askedAt: 1, finishedAt: 2 }] }]);
  await page.route(new RegExp(`/api/session/${MOCK_SESSION.id}/asides/1/continue`), (route) => route.fulfill({ json: { title: 'why?', message: 'context', directory: '/repo' } }));
  let release = () => {};
  const held = new Promise<void>((resolve) => { release = resolve; });
  await page.route('/api/sessions/start', async (route) => {
    await held;
    return route.fulfill({ json: { sessionId: 'ses_side', platform: 'opencode', remoteId: 'local', directory: '/repo', firstMessageSent: true, firstMessageError: '' } });
  });
  const requested = page.waitForRequest('/api/sessions/start');
  await card(page, 1).getByRole('button', { name: 'Continue btw-1 as session' }).click();
  await requested;
  await page.getByTestId('session-sidebar').getByRole('button', { name: new RegExp(MOCK_SESSION_2.title) }).click();
  await expect(page).toHaveURL(new RegExp(MOCK_SESSION_2.id));
  const finished = page.waitForResponse('/api/sessions/start');
  release();
  await finished;
  await page.waitForTimeout(300);
  await expect(page).toHaveURL(new RegExp(MOCK_SESSION_2.id));
});
