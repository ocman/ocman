import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { disablePush, enablePush, pushSubscribed, pushSupported, showSystemNotification, dismissIrrelevantSessionNotifications } from './pushNotifications';
import { fetchJSON, postJSON } from './api.requests';

vi.mock('./api.requests', () => ({ fetchJSON: vi.fn(), postJSON: vi.fn() }));

function setup(existing = false) {
  const subscription = { endpoint: 'https://fcm.googleapis.com/device', options: {}, toJSON: () => ({ endpoint: 'https://fcm.googleapis.com/device' }), unsubscribe: vi.fn().mockResolvedValue(true) };
  const registration = {
    pushManager: { getSubscription: vi.fn().mockResolvedValue(existing ? subscription : null), subscribe: vi.fn().mockResolvedValue(subscription) },
    showNotification: vi.fn().mockResolvedValue(undefined),
  };
  vi.stubGlobal('navigator', { serviceWorker: {
    getRegistration: vi.fn().mockResolvedValue(registration), register: vi.fn().mockResolvedValue(registration), ready: Promise.resolve(registration),
  } });
  vi.stubGlobal('PushManager', function () {});
  return { subscription, registration };
}

beforeEach(() => {
  vi.mocked(fetchJSON).mockResolvedValue({ publicKey: 'AQID' });
  vi.mocked(postJSON).mockImplementation(async (url) => url.endsWith('/subscription') ? { active: true } : undefined);
});
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); vi.resetAllMocks(); });

describe('device push subscriptions', () => {
  it('times out stalled readiness without subscribing or persisting', async () => {
    vi.useFakeTimers();
    const { registration } = setup();
    Object.assign(navigator.serviceWorker, { ready: new Promise(() => {}) });
    const rejected = expect(enablePush()).rejects.toThrow('Service worker did not become ready');
    await vi.advanceTimersByTimeAsync(10_000);
    await rejected;
    expect(registration.pushManager.subscribe).not.toHaveBeenCalled();
    expect(postJSON).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
  });
  it('subscribes with the server key and persists the device', async () => {
    const { registration } = setup();
    expect(pushSupported()).toBe(true);
    expect(await pushSubscribed()).toBe(false);
    await enablePush();
    expect(registration.pushManager.subscribe).toHaveBeenCalledWith({ userVisibleOnly: true, applicationServerKey: new Uint8Array([1, 2, 3]) });
    expect(postJSON).toHaveBeenCalledWith('/api/notifications/subscribe', { endpoint: 'https://fcm.googleapis.com/device' }, { parseJSON: false });
  });
  it('removes a newly created browser subscription if server persistence fails', async () => {
    const { subscription } = setup();
    vi.mocked(postJSON).mockRejectedValue(new Error('offline'));
    await expect(enablePush()).rejects.toThrow('offline');
    expect(subscription.unsubscribe).toHaveBeenCalledOnce();
  });
  it('rotates browser subscriptions when the installation key changes', async () => {
    const { subscription, registration } = setup(true);
    Object.assign(subscription.options, { applicationServerKey: new Uint8Array([9, 9]).buffer });
    await enablePush();
    expect(subscription.unsubscribe).toHaveBeenCalledOnce();
    expect(registration.pushManager.subscribe).toHaveBeenCalledOnce();
  });
  it('reconciles browser-only subscriptions against server registration on reload', async () => {
    setup(true);
    vi.mocked(postJSON).mockResolvedValue({ active: false });
    expect(await pushSubscribed()).toBe(false);
    vi.mocked(postJSON).mockRejectedValue(new Error('offline'));
    expect(await pushSubscribed()).toBe(false);
  });
  it('handles unsupported browsers and devices without a subscription', async () => {
    setup(); await disablePush(); expect(postJSON).not.toHaveBeenCalled();
    vi.stubGlobal('navigator', {}); vi.stubGlobal('PushManager', undefined);
    expect(pushSupported()).toBe(false); expect(await pushSubscribed()).toBe(false);
    await disablePush();
  });
});

describe('OS notification display', () => {
  it('does not display without permission', async () => {
    const { registration } = setup();
    vi.stubGlobal('Notification', { permission: 'denied' }); await showSystemNotification('alert', {});
    vi.stubGlobal('Notification', undefined); await showSystemNotification('alert', {});
    expect(registration.showNotification).not.toHaveBeenCalled();
  });

  it('uses the service worker for granted notifications', async () => {
    const { registration } = setup();
    vi.stubGlobal('Notification', { permission: 'granted' });
    await showSystemNotification('Session finished', { tag: 'ocman:session:completed', data: { url: '/session/ocm_example' } });
    expect(registration.showNotification).toHaveBeenCalledWith('Session finished', {
      tag: 'ocman:session:completed',
      data: { url: '/session/ocm_example', createdAt: expect.any(Number) },
    });
  });

  it('focuses the app and closes a fallback notification when clicked', async () => {
    vi.stubGlobal('navigator', {});
    vi.stubGlobal('window', { focus: vi.fn() });
    const created = vi.fn<(notification: PageNotification) => void>();
    class PageNotification {
      static permission = 'granted';
      onclick?: () => void;
      close = vi.fn();
      constructor() { created(this); }
    }
    vi.stubGlobal('Notification', PageNotification);
    const open = vi.fn();
    await showSystemNotification('Permission requested', {}, open);
    const [notification] = created.mock.calls[0];
    notification.onclick?.();
    expect(window.focus).toHaveBeenCalledOnce();
    expect(open).toHaveBeenCalledOnce();
    expect(notification.close).toHaveBeenCalledOnce();
  });
});

it('dismisses read/resolved session alerts while retaining current and newer notifications', async () => {
  const stale = { tag: 'ocman:opencode:read:completed', data: { createdAt: 10 }, close: vi.fn() };
  const resolved = { tag: 'ocman:opencode:answered:prompt', data: { createdAt: 10 }, close: vi.fn() };
  const pending = { tag: 'ocman:opencode:pending:prompt', data: { createdAt: 10 }, close: vi.fn() };
  const unread = { tag: 'ocman:opencode:unread:completed', data: { createdAt: 10 }, close: vi.fn() };
  const future = { tag: 'ocman:opencode:new:prompt', data: { createdAt: 200 }, close: vi.fn() };
  const factory = { tag: 'ocman:local:factory-action', data: { createdAt: 10 }, close: vi.fn() };
  vi.stubGlobal('navigator', { serviceWorker: { getRegistration: vi.fn().mockResolvedValue({ getNotifications: vi.fn().mockResolvedValue([stale, resolved, pending, unread, future, factory]) }) } });
  await dismissIrrelevantSessionNotifications([
    { id: 'pending', platform: 'opencode', status: 'busy', seen: true, pendingQuestion: true },
    { id: 'unread', platform: 'opencode', status: 'waiting', seen: false },
  ], 100);
  expect(stale.close).toHaveBeenCalledOnce(); expect(resolved.close).toHaveBeenCalledOnce();
  for (const kept of [pending, unread, future, factory]) expect(kept.close).not.toHaveBeenCalled();
});

it('does not reconcile notifications against an obsolete snapshot', async () => {
  const close = vi.fn(); const controller = new AbortController();
  vi.stubGlobal('navigator', { serviceWorker: { getRegistration: vi.fn().mockResolvedValue({ getNotifications: async () => { controller.abort(); return [{ tag: 'ocman:session:completed', data: { createdAt: 10 }, close }]; } }) } });
  await dismissIrrelevantSessionNotifications([], 100, controller.signal);
  expect(close).not.toHaveBeenCalled();
});
