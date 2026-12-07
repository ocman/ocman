// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  __resetForTests, NOTIFY_RECHECK_DELAY_MS, NOTIFY_TIMEOUT_MS, notifyQueryKey, recheckNotifyData,
  useNotifySnapshot, type NotifySnapshot,
} from './useNotifyData';
import { api } from './api';
import { queryClient } from './queryClient';
import { __handleResolvedForTests } from './useGlobalEvents';

// Mock the api module so we don't make real HTTP requests.
vi.mock('./api', () => ({
  api: {
    sessionsNotify: vi.fn().mockResolvedValue([
      { id: 's1', status: 'waiting', seen: false },
      { id: 's2', status: 'error', seen: false, pendingPermission: true },
    ]),
  },
}));

let hidden = false;

const snapshot = () => queryClient.getQueryData<NotifySnapshot>(notifyQueryKey);
const data = () => snapshot()?.entries ?? null;
const recheck = recheckNotifyData;
const mounts: (() => void)[] = [];
function subscribe() {
  mounts.push(renderHook(() => useNotifySnapshot()).unmount);
}
function unsubscribe() {
  act(() => mounts.pop()?.());
}

beforeAll(() => queryClient.mount());
afterAll(() => queryClient.unmount());

describe('useNotifySnapshot', () => {
  beforeEach(() => {
    __resetForTests();
    hidden = false;
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => hidden ? 'hidden' : 'visible');
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    vi.useFakeTimers();
  });

  afterEach(() => {
    while (mounts.length) unsubscribe();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('stops polling once the last consumer leaves', async () => {
    const notify = vi.mocked(api.sessionsNotify);
    subscribe();
    await vi.advanceTimersByTimeAsync(0);
    unsubscribe();
    notify.mockClear();
    await vi.advanceTimersByTimeAsync(30_000);
    expect(notify).not.toHaveBeenCalled();
  });

  it('recheck is a no-op when no consumers are active', async () => {
    recheck();
    await vi.advanceTimersByTimeAsync(0);
    expect(data()).toBeNull();
  });

  it('folds a burst of rechecks into one request and never aborts one in flight', async () => {
    const notify = vi.mocked(api.sessionsNotify);
    subscribe();
    await vi.advanceTimersByTimeAsync(0);
    notify.mockClear();
    let release!: () => void;
    const signals: (AbortSignal | undefined)[] = [];
    notify.mockImplementation((_params, signal) => {
      signals.push(signal);
      return new Promise((resolve) => { release = () => resolve([]); });
    });

    for (let i = 0; i < 5; i++) recheck();
    await vi.advanceTimersByTimeAsync(NOTIFY_RECHECK_DELAY_MS);
    expect(notify).toHaveBeenCalledTimes(1);

    // Events during the fetch queue one follow-up instead of cancelling it.
    for (let i = 0; i < 5; i++) recheck();
    await vi.advanceTimersByTimeAsync(NOTIFY_RECHECK_DELAY_MS * 2);
    expect(notify).toHaveBeenCalledTimes(1);
    expect(signals.some((signal) => signal?.aborted)).toBe(false);
    release();
    await vi.advanceTimersByTimeAsync(NOTIFY_RECHECK_DELAY_MS);
    expect(notify).toHaveBeenCalledTimes(2);
    release();
    await vi.advanceTimersByTimeAsync(NOTIFY_RECHECK_DELAY_MS);
    expect(notify).toHaveBeenCalledTimes(2);

    unsubscribe();
    notify.mockReset();
    notify.mockResolvedValue([]);
  });

  it('recovers when a request stalls', async () => {
    const notify = vi.mocked(api.sessionsNotify);
    notify.mockImplementationOnce((_params, signal) => new Promise((_resolve, reject) => {
      signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')));
    }));
    subscribe();
    await vi.advanceTimersByTimeAsync(0);
    recheck();
    await vi.advanceTimersByTimeAsync(NOTIFY_TIMEOUT_MS + NOTIFY_RECHECK_DELAY_MS);
    expect(notify).toHaveBeenCalledTimes(2);
    expect(data()).not.toBeNull();
    unsubscribe();
  });

  it('drops a queued follow-up once the last consumer leaves', async () => {
    const notify = vi.mocked(api.sessionsNotify);
    notify.mockClear();
    let release!: () => void;
    notify.mockImplementationOnce(() => new Promise((resolve) => { release = () => resolve([]); }));
    subscribe();
    await vi.advanceTimersByTimeAsync(0);
    recheck();
    unsubscribe();
    release();
    await vi.advanceTimersByTimeAsync(NOTIFY_RECHECK_DELAY_MS * 2);
    expect(notify).toHaveBeenCalledTimes(1);
  });

  it('masks a prompt resolved mid-request without withholding the snapshot', async () => {
    const notify = vi.mocked(api.sessionsNotify);
    const prompt = { platform: 'opencode', sessionId: 's1', requestId: 'p1' };
    const stale = [
      { id: 's1', status: 'waiting', seen: false, pendingPermission: true, permissions: [prompt] },
      { id: 's2', status: 'waiting', seen: false, pendingQuestion: true },
    ];
    let releaseStale!: () => void;
    notify.mockImplementationOnce(() => new Promise((resolve) => { releaseStale = () => resolve(stale as never); }));
    notify.mockResolvedValueOnce([]);
    subscribe();
    await vi.advanceTimersByTimeAsync(0);
    recheck({ ...prompt, kind: 'permission' });
    releaseStale();
    await vi.advanceTimersByTimeAsync(0);
    expect(data()).toEqual([
      { id: 's1', status: 'waiting', seen: false, pendingPermission: false, permissions: [] },
      stale[1],
    ]);
    unsubscribe();
  });

  it('keeps publishing while events arrive during every request', async () => {
    const notify = vi.mocked(api.sessionsNotify);
    notify.mockClear();
    let n = 0;
    notify.mockImplementation(() => new Promise((resolve) => {
      const id = `s${++n}`;
      setTimeout(() => resolve([{ id, status: 'waiting', seen: false, pendingPermission: true }] as never), 100);
    }));
    subscribe();
    for (let i = 0; i < 20; i++) {
      recheck({ platform: 'opencode', sessionId: 'unrelated', requestId: `resolved-${i}`, kind: 'permission' });
      await vi.advanceTimersByTimeAsync(50);
    }
    expect(notify.mock.calls.length).toBeGreaterThan(2);
    expect(data()?.[0].pendingPermission).toBe(true);
    unsubscribe();
    notify.mockReset();
    notify.mockResolvedValue([]);
  });

  it('treats an unidentified resolution as refresh-only across owners and prompt kinds', async () => {
    const rows = ['opencode', 'r-box:opencode'].map((platform) => ({
      id: 'same', status: 'busy', seen: true, pendingPermission: true, pendingQuestion: true,
      permissions: [{ platform, sessionId: 'same', requestId: 'p1' }],
      questions: [{ platform, sessionId: 'same', requestId: 'q1' }],
    }));
    let release!: () => void;
    vi.mocked(api.sessionsNotify).mockImplementationOnce(() => new Promise((resolve) => { release = () => resolve(rows); }));
    subscribe();
    __handleResolvedForTests(JSON.stringify({ sessionID: 'same', platform: 'opencode' }));
    release();
    await vi.advanceTimersByTimeAsync(0);
    expect(data()).toEqual(rows);
    unsubscribe();
  });
});
