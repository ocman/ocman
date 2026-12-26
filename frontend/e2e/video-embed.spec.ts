import { readFileSync } from 'node:fs';
import { test, expect, MOCK_SESSION, MOCK_SESSION_2 } from './fixtures';

const clip = readFileSync(new URL('./media/clip.webm', import.meta.url));
const staleURL = '/api/file/L3RtcC9jbGlwLndlYm0.sig';
const freshURL = '/api/file/L3RtcC9jbGlwLndlYm0.4102444800.fresh';

test('embedded videos play inline from a refreshed URL with range requests', async ({ mockedPage: page }, testInfo) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const session = { ...MOCK_SESSION, status: 'idle' };
  const message = { id: 'answer', sessionId: session.id, timeCreated: 2000, data: { role: 'assistant', finish: 'stop' } };
  const parts = [{ id: 'video', messageId: message.id, sessionId: session.id, data: {
    type: 'text', text: `Here it is:\n\n![Mascot clip](${staleURL} "video/webm")`,
  } }];
  await page.route(new RegExp(`/api/session/${session.id}(\\?|$)`), route => route.fulfill({
    json: { session, messages: [message], parts, totalMessages: 1 },
  }));
  await page.route('**/api/files/refresh', route => route.fulfill({ json: { url: freshURL } }));
  await page.route(`**${staleURL}`, route => route.fulfill({ status: 403, body: 'invalid file token' }));
  const ranges: string[] = [];
  await page.route(new RegExp(`${freshURL.replaceAll('/', '\\/')}(\\?.*)?$`), route => {
    const range = route.request().headers().range ?? '';
    ranges.push(range);
    const [, from, to] = /^bytes=(\d+)-(\d*)$/.exec(range) ?? [];
    if (from === undefined) return route.fulfill({ contentType: 'video/webm', body: clip, headers: { 'Accept-Ranges': 'bytes' } });
    const start = Number(from);
    const end = to ? Math.min(Number(to), clip.length - 1) : clip.length - 1;
    return route.fulfill({
      status: 206,
      contentType: 'video/webm',
      body: clip.subarray(start, end + 1),
      headers: { 'Accept-Ranges': 'bytes', 'Content-Range': `bytes ${start}-${end}/${clip.length}` },
    });
  });

  await page.goto(`/session/${session.id}?platform=opencode`);
  const video = page.getByTestId('inline-video');
  await expect(video).toBeVisible();
  await expect(video).toHaveAccessibleName('Mascot clip');
  await expect(video).toHaveAttribute('src', new RegExp(`^${freshURL.replaceAll('/', '\\/')}\\?t=\\d+$`));
  await expect(video).toHaveAttribute('controls', '');
  await expect(video).toHaveAttribute('preload', 'metadata');
  await expect.poll(() => video.evaluate((el: HTMLVideoElement) => el.readyState)).toBeGreaterThanOrEqual(1);
  expect(await video.evaluate((el: HTMLVideoElement) => el.duration)).toBeGreaterThan(1);
  expect(ranges.some(range => range.startsWith('bytes='))).toBe(true);
  await expect(page.getByRole('img', { name: 'Mascot clip' })).toHaveCount(0);
  const screenshot = testInfo.outputPath('video-embed.png');
  await page.screenshot({ path: screenshot, animations: 'disabled' });
  await testInfo.attach('video-embed', { path: screenshot, contentType: 'image/png' });
});

for (const action of ['archiving', 'switching'] as const) {
  test(`${action} a session unloads its playing video`, async ({ mockedPage: page }) => {
    const session = { ...MOCK_SESSION, status: 'idle' };
    const message = { id: 'answer', sessionId: session.id, timeCreated: 2000, data: { role: 'assistant', finish: 'stop' } };
    const parts = [{ id: 'video', messageId: message.id, sessionId: session.id, data: {
      type: 'text', text: `![Mascot clip](${freshURL} "video/webm")`,
    } }];
    await page.route(new RegExp(`/api/session/${session.id}(\\?|$)`), route => route.fulfill({
      json: { session, messages: [message], parts, totalMessages: 1 },
    }));
    await page.route('/api/sessions*', route => route.fulfill({ json: [session, MOCK_SESSION_2] }));
    await page.route('/api/session/archive', route => route.fulfill({ json: { ok: true } }));
    await page.route('**/api/files/refresh', route => route.fulfill({ json: { url: freshURL } }));
    await page.route(`**${freshURL}*`, route => route.fulfill({ contentType: 'video/webm', body: clip }));

    await page.goto(`/session/${session.id}?platform=opencode`);
    const video = await page.getByTestId('inline-video').elementHandle() as import('@playwright/test').ElementHandle<HTMLVideoElement>;
    await video.evaluate(async el => { el.loop = true; el.muted = true; await el.play(); });
    expect(await video.evaluate(el => el.paused)).toBe(false);

    if (action === 'archiving') {
      const row = page.locator('.session-sidebar-item', { hasText: session.title });
      await row.hover();
      await row.getByRole('button', { name: 'Archive session' }).click();
    } else {
      await page.locator('.session-sidebar-item', { hasText: MOCK_SESSION_2.title }).click();
    }
    await expect(page).toHaveURL(new RegExp(`/session/${MOCK_SESSION_2.id}`));

    // A paused player that is still loaded can be resumed by the system.
    await expect.poll(() => video.evaluate(el => ({
      paused: el.paused, attached: el.isConnected, loaded: el.networkState !== el.NETWORK_EMPTY,
    }))).toEqual({ paused: true, attached: false, loaded: false });
  });
}
