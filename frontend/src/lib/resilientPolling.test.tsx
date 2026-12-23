// @vitest-environment jsdom
import type { ReactNode } from 'react';
import { act, cleanup, renderHook } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useBadgeSettings } from './badgeSettings';
import { useMachines } from './machines';
import { usePluginNotices } from './pluginNotices';
import { usePluginPages } from './pluginPages';
import { usePluginUIs } from './pluginUI';
import { useInbox } from './queries';
import { queryClient } from './queryClient';
import { __resetForTests, useGlobalEvents } from './useGlobalEvents';

vi.mock('./settingsQueries', () => {
  const hosts = { data: [{ remoteId: 'local', pluginManagement: true }], refetch: vi.fn() };
  return { useHostCapabilities: () => hosts };
});

class FakeEventSource {
  static last: FakeEventSource;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  constructor() { FakeEventSource.last = this; }
  addEventListener() {}
  close() {}
}

type Mode = 'ok' | 'fail' | 'hang';
let mode: Mode;
let starts: number[];
let signals: AbortSignal[];
let hidden: boolean;
let path: string;

beforeEach(() => {
  vi.useFakeTimers();
  mode = 'ok'; starts = []; signals = []; hidden = false;
  vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => hidden ? 'hidden' : 'visible');
  vi.stubGlobal('EventSource', FakeEventSource);
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    if (!url.startsWith(path)) return new Response('{}');
    starts.push(Date.now());
    if (init?.signal) signals.push(init.signal);
    if (mode === 'fail') return new Response('overloaded', { status: 500 });
    if (mode === 'hang') return new Promise<Response>((_, reject) => {
      init?.signal?.addEventListener('abort', () => reject(init.signal!.reason));
    });
    return new Response(path === '/api/inbox' ? '{"items":[]}' : '[]');
  }));
});
afterEach(() => {
  cleanup(); __resetForTests(); queryClient.clear();
  vi.useRealTimers(); vi.restoreAllMocks(); vi.unstubAllGlobals();
});

const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
const gaps = () => starts.slice(1).map((at, i) => Math.round((at - starts[i]) / 100) / 10);
function mount(hook: () => unknown, client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  return renderHook(() => hook(), { wrapper: ({ children }: { children: ReactNode }) =>
    <QueryClientProvider client={client}>{children}</QueryClientProvider> });
}
async function setHidden(value: boolean) {
  hidden = value;
  await act(async () => { document.dispatchEvent(new Event('visibilitychange', { bubbles: true })); });
}

const polls = [
  { name: 'plugin notices', url: '/api/plugins/notices', hook: usePluginNotices, seconds: 3, deadline: 4 },
  { name: 'plugin UI', url: '/api/plugins/ui', hook: usePluginUIs, seconds: 15, deadline: 30 },
  { name: 'plugin pages', url: '/api/plugins/pages', hook: usePluginPages, seconds: 15, deadline: 30 },
  { name: 'machines', url: '/api/machines', hook: useMachines, seconds: 5, deadline: 30 },
  { name: 'badge settings', url: '/api/settings/notification-badge', hook: useBadgeSettings, seconds: 10, deadline: 30 },
  { name: 'inbox', url: '/api/inbox', hook: useInbox, seconds: 10, deadline: 20 },
];

describe.each(polls)('$name poll', ({ url, hook, seconds, deadline }) => {
  beforeEach(() => { path = url; });

  it('keeps its interval while healthy', async () => {
    mount(hook);
    await advance(seconds * 4_000 + 500);
    expect(gaps()).toEqual([seconds, seconds, seconds, seconds]);
  });

  it('stretches to the cap while failing and resets on the first success', async () => {
    mode = 'fail';
    mount(hook);
    await advance(400_000);
    const failing = gaps();
    expect(failing.slice(0, 3)).toEqual([seconds, seconds * 2, Math.min(60, seconds * 4)]);
    expect(failing.at(-1)).toBe(60);
    expect(Math.max(...failing)).toBe(60);

    mode = 'ok';
    await advance(60_000);
    starts = [starts.at(-1)!];
    await advance(seconds * 2_000);
    expect(gaps().slice(0, 2)).toEqual([seconds, seconds]);

    // A later failure starts from the normal interval again.
    mode = 'fail';
    await advance(seconds * 1_000);
    starts = [starts.at(-1)!];
    await advance(seconds * 1_000);
    expect(gaps()).toEqual([seconds]);
  });

  it('aborts a stalled request at its deadline, and at once when the caller leaves', async () => {
    mode = 'hang';
    const view = mount(hook);
    await advance(deadline * 1_000 - 100);
    expect(signals[0].aborted).toBe(false);
    await advance(200);
    expect(signals[0].aborted).toBe(true);
    await advance(seconds * 1_000);
    expect(signals).toHaveLength(2);
    expect(signals[1].aborted).toBe(false);
    view.unmount();
    expect(signals[1].aborted).toBe(true);
  });
});

describe('recovery of a backed-off poll', () => {
  beforeEach(async () => {
    path = '/api/plugins/ui';
    mode = 'fail';
    mount(() => { useGlobalEvents(); usePluginUIs(); }, queryClient);
    // Failures at 0, 15, 45, 105 and 165s; the next poll is due at 225s.
    await advance(170_000);
    expect(starts).toHaveLength(5);
    mode = 'ok';
  });

  it('refetches at once on window focus, then keeps the normal interval', async () => {
    await act(async () => { window.dispatchEvent(new Event('focus')); });
    await advance(0);
    expect(starts).toHaveLength(6);
    await advance(15_100);
    expect(starts).toHaveLength(7);
    // Healthy polls do not gain a request on focus.
    await act(async () => { window.dispatchEvent(new Event('focus')); });
    await advance(0);
    expect(starts).toHaveLength(7);
  });

  it('refetches at once when the event stream reconnects', async () => {
    await act(async () => { FakeEventSource.last.onopen?.(); });
    await advance(0);
    expect(starts).toHaveLength(6);
  });

  it('follows a doomed request in flight with a fresh one on reconnect', async () => {
    mode = 'hang';
    await advance(56_000);
    expect(starts).toHaveLength(6);
    mode = 'ok';
    await act(async () => { FakeEventSource.last.onopen?.(); });
    await advance(0);
    expect(starts).toHaveLength(6);
    await advance(30_000);
    expect(starts).toHaveLength(7);
  });

  it('drops a queued retry when the tab is hidden before the request settles', async () => {
    mode = 'hang';
    await advance(56_000);
    await act(async () => { FakeEventSource.last.onopen?.(); });
    await setHidden(true);
    await advance(31_000);
    expect(starts).toHaveLength(6);
  });

  it('stays paused while hidden and refetches when shown', async () => {
    await setHidden(true);
    await act(async () => { FakeEventSource.last.onopen?.(); });
    await advance(200_000);
    expect(starts).toHaveLength(5);
    await setHidden(false);
    await advance(0);
    expect(starts).toHaveLength(6);
  });
});
