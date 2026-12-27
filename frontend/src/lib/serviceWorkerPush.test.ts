// @ts-expect-error Node-only test helper; application types exclude Node.
import { readFileSync } from 'node:fs';
// @ts-expect-error Node-only test helper; application types exclude Node.
import { runInNewContext } from 'node:vm';
import { expect, it, vi } from 'vitest';

function worker() {
  const listeners: Record<string, (event: unknown) => void> = {};
  const showNotification = vi.fn().mockResolvedValue(undefined);
  const getNotifications = vi.fn().mockResolvedValue([]);
  const openWindow = vi.fn().mockResolvedValue(undefined);
  const matchAll = vi.fn().mockResolvedValue([]);
  const setAppBadge = vi.fn().mockResolvedValue(undefined);
  const clearAppBadge = vi.fn().mockResolvedValue(undefined);
  runInNewContext(readFileSync(new URL('../../public/sw.js', import.meta.url), 'utf8'), {
    URL, navigator: { setAppBadge, clearAppBadge }, self: { location: { origin: 'https://ocman.test' }, registration: { showNotification, getNotifications }, clients: { openWindow, matchAll },
      addEventListener: (kind: string, cb: (event: unknown) => void) => { listeners[kind] = cb; } },
  });
  async function emit(kind: string, event: object) {
    let work: Promise<unknown> | undefined;
    listeners[kind]({ ...event, waitUntil: (promise: Promise<unknown>) => { work = promise; } });
    await work;
  }
  return { emit, showNotification, getNotifications, openWindow, matchAll, setAppBadge, clearAppBadge };
}

it('displays background push and preserves the owner-qualified target', async () => {
  const w = worker();
  await w.emit('push', { data: { json: () => ({ title: 'ocman — input required', body: 'A session needs input.', kind: 'prompt', tag: 'request', url: '/session/s?platform=r-owner%3Aopencode' }) } });
  expect(w.showNotification).toHaveBeenCalledWith('ocman — input required', expect.objectContaining({ requireInteraction: true, data: expect.objectContaining({ url: '/session/s?platform=r-owner%3Aopencode' }) }));
});

it.each([
  { focused: false, visibilityState: 'visible' },
  { focused: true, visibilityState: 'hidden' },
])('keeps push alerts normal for an inactive window: %j', async (client) => {
  const w = worker();
  w.matchAll.mockResolvedValue([client]);
  await w.emit('push', { data: { json: () => ({ kind: 'prompt' }) } });
  expect(w.showNotification.mock.calls[0][1]).toMatchObject({ requireInteraction: true });
  expect(w.showNotification.mock.calls[0][1]).not.toHaveProperty('silent');
});

it('shows a safe generic alert for missing or malformed push data', async () => {
  const w = worker();
  await w.emit('push', { data: { json: () => { throw new Error('invalid JSON'); } } });
  expect(w.showNotification).toHaveBeenCalledWith('Session update', expect.objectContaining({ data: expect.objectContaining({ url: '/inbox' }) }));
  await w.emit('push', { data: { json: () => ({ url: 'https://evil.test/steal' }) } });
  expect(w.showNotification).toHaveBeenLastCalledWith('Session update', expect.objectContaining({ data: expect.objectContaining({ url: '/inbox' }) }));
});

it('rejects notification clicks targeting other origins', async () => {
  const w = worker();
  await w.emit('notificationclick', { notification: { close: vi.fn(), data: { url: 'https://evil.test/' } } });
  expect(w.matchAll).not.toHaveBeenCalled(); expect(w.openWindow).not.toHaveBeenCalled();
});

it('closes alerts the server reports as resolved after showing the new one', async () => {
  const w = worker();
  const shown = (tag: string, sentAt?: number) => ({ tag, data: { sentAt }, close: vi.fn() });
  const resolved = shown('ocman:a:prompt', 10);
  const unresolved = shown('ocman:b:prompt', 10);
  const newer = shown('ocman:a:prompt', 30);
  const page = shown('ocman:a:prompt');
  w.getNotifications.mockResolvedValue([resolved, unresolved, newer, page]);
  let display = () => {};
  w.showNotification.mockReturnValue(new Promise<void>((resolve) => { display = resolve; }));
  const push = w.emit('push', { data: { json: () => ({ tag: 'ocman:c:prompt', sentAt: 20, resolved: ['ocman:a:prompt'] }) } });
  await vi.waitFor(() => expect(w.showNotification).toHaveBeenCalledOnce());
  await new Promise((resolve) => setTimeout(resolve));
  // Safari revokes subscriptions whose pushes do not show an alert.
  expect(w.getNotifications).not.toHaveBeenCalled();
  expect(resolved.close).not.toHaveBeenCalled();
  display();
  await push;
  expect(w.showNotification.mock.calls[0][1].data).toMatchObject({ sentAt: 20 });
  expect(resolved.close).toHaveBeenCalledOnce();
  for (const kept of [unresolved, newer, page]) expect(kept.close).not.toHaveBeenCalled();
});

it('still shows the alert when displayed notifications cannot be read', async () => {
  const w = worker();
  w.getNotifications.mockRejectedValue(new Error('unsupported'));
  await w.emit('push', { data: { json: () => ({ tag: 'next', sentAt: 20, resolved: ['old'] }) } });
  expect(w.showNotification).toHaveBeenCalledOnce();
});
