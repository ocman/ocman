// @vitest-environment jsdom

import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ReactNode } from 'react';

vi.hoisted(() => {
  const mem = new Map<string, string>();
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: (key: string) => mem.get(key) ?? null,
      setItem: (key: string, value: string) => void mem.set(key, value),
      removeItem: (key: string) => void mem.delete(key),
    },
  });
});

const recheckNotifyData = vi.fn();
vi.mock('../../lib/useNotifyData', () => ({ recheckNotifyData: () => recheckNotifyData() }));
const navigate = vi.fn();
vi.mock('react-router-dom', () => ({ useNavigate: () => navigate }));
type ChangedListener = (id: string, session?: unknown, patch?: Partial<Session>, platform?: string) => void;
const changedListeners = new Set<ChangedListener>();
const connectListeners = new Set<() => void>();
vi.mock('../../lib/useGlobalEvents', () => ({
  onSessionChanged: (cb: ChangedListener) => {
    changedListeners.add(cb);
    return () => changedListeners.delete(cb);
  },
  onSseConnect: (cb: () => void) => {
    connectListeners.add(cb);
    return () => connectListeners.delete(cb);
  },
}));

import { useApiStore } from '../../lib/apiStore';
import { useUiStore } from '../../lib/uiStore';
import { HeaderSetterContext } from '../../lib/headerContext';
import type { SessionMetadata } from '../../lib/sessionReducer';
import type { Session } from '../../lib/api';
import { useSessionSeen } from './useSessionSeen';
import { SIDEBAR_SESSIONS_KEY, getSidebarSessions, patchSessionLists } from '../../lib/sessionsCache';
import { queryClient } from '../../lib/queryClient';

const cacheMock = vi.hoisted(() => ({ spy: false }));
vi.mock('../../lib/sessionsCache', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../lib/sessionsCache')>();
  // Recorded by default; one test runs the real owner-qualified patch.
  const patchSessionLists = vi.fn((...args: Parameters<typeof actual.patchSessionLists>) => { if (!cacheMock.spy) actual.patchSessionLists(...args); });
  return { ...actual, patchSessionLists };
});

const session = {
  id: 's1', platform: 'opencode', directory: '/home/u/repo', title: 'Fix bug', timeUpdated: 42, remoteId: 'r1',
} as SessionMetadata;

describe('useSessionSeen', () => {
  const markSessionSeen = vi.fn(async () => ({ ok: true }));
  const patchRecentSession = vi.mocked(patchSessionLists);
  const setInfo = vi.fn();
  const wrapper = ({ children }: { children: ReactNode }) => (
    <HeaderSetterContext.Provider value={setInfo}>{children}</HeaderSetterContext.Provider>
  );

  beforeEach(() => {
    vi.clearAllMocks();
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, []);
    useApiStore.setState({ markSessionSeen });
    cacheMock.spy = true;
    useUiStore.setState({ lastOpenedSessionId: undefined });
  });

  afterEach(() => vi.useRealTimers());

  it('closes an archive missed while disconnected when the global stream reconnects', async () => {
    vi.useFakeTimers();
    const peekSession = vi.fn(async () => ({ session: { ...session, archived: true }, messages: [], parts: [] }));
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [session] as Session[]);
    useApiStore.setState({peekSession });
    const { unmount } = renderHook(() => useSessionSeen({ session, patchSession: vi.fn() }), { wrapper });
    act(() => { for (const cb of connectListeners) cb(); });
    await act(async () => vi.advanceTimersByTimeAsync(250));
    expect(navigate).toHaveBeenCalledWith('/session/new', { replace: true });
    unmount();
  });

  it('drops an older archived metadata response after another client reopens the session', async () => {
    vi.useFakeTimers();
    let finish!: (value: unknown) => void;
    useApiStore.setState({ peekSession: vi.fn(() => new Promise((resolve) => { finish = resolve; })) } as never);
    const patchSession = vi.fn();
    const { unmount } = renderHook(() => useSessionSeen({ session, patchSession }), { wrapper });
    act(() => { for (const cb of connectListeners) cb(); });
    await act(async () => vi.advanceTimersByTimeAsync(250));
    act(() => { for (const cb of changedListeners) cb('s1', undefined, { archived: false }, 'opencode'); });
    await act(async () => finish({ session: { ...session, archived: true }, messages: [], parts: [] }));
    expect(patchSession).toHaveBeenLastCalledWith({ archived: false });
    expect(navigate).not.toHaveBeenCalled();
    unmount();
  });

  it('keeps the conversation open if reconnect metadata cannot be read', async () => {
    vi.useFakeTimers();
    useApiStore.setState({ peekSession: vi.fn().mockRejectedValue(new Error('offline')) });
    const { unmount } = renderHook(() => useSessionSeen({ session, patchSession: vi.fn() }), { wrapper });
    act(() => { for (const cb of connectListeners) cb(); });
    await act(async () => vi.advanceTimersByTimeAsync(250));
    expect(navigate).not.toHaveBeenCalled();
    unmount();
  });

  it('keeps the conversation open if marking it seen fails', async () => {
    markSessionSeen.mockRejectedValueOnce(new Error('offline'));
    const { unmount } = renderHook(() => useSessionSeen({ session, patchSession: vi.fn() }), { wrapper });
    await act(async () => {});
    expect(navigate).not.toHaveBeenCalled();
    unmount();
  });

  it('acknowledges only the viewed owner when session IDs match', () => {
    const local = { ...session, platform: 'opencode', status: 'interrupted', seen: false, seenTimeUpdated: 0 } as Session;
    const remote = { ...local, platform: 'r-box:opencode', status: 'busy' as const };
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [local, remote]);
    cacheMock.spy = false;
    const patchSession = vi.fn();
    const { rerender } = renderHook(
      ({ value }) => useSessionSeen({ session: value, patchSession }),
      { wrapper, initialProps: { value: remote as SessionMetadata } },
    );
    rerender({ value: { ...remote, status: 'interrupted' } });
    expect(getSidebarSessions().find(s => s.platform === local.platform)?.seen).toBe(false);
    expect(getSidebarSessions().find(s => s.platform === remote.platform)?.seen).toBe(true);
    expect(markSessionSeen).toHaveBeenLastCalledWith(remote.platform, remote.id, remote.timeUpdated, true);
  });

  it('acknowledges an interruption while visible even when its timestamp is unchanged', () => {
    const patchSession = vi.fn();
    const { rerender } = renderHook(
      ({ value }) => useSessionSeen({ session: value, patchSession }),
      { wrapper, initialProps: { value: { ...session, status: 'busy' } as SessionMetadata } },
    );
    rerender({ value: { ...session, status: 'interrupted', archived: true } });
    expect(markSessionSeen).toHaveBeenCalledTimes(2);
    expect(markSessionSeen).toHaveBeenLastCalledWith('opencode', 's1', 42, true);
    expect(patchSession).toHaveBeenLastCalledWith({ seen: true });
    expect(patchRecentSession).toHaveBeenLastCalledWith('s1', { seen: true, seenTimeUpdated: 42 }, 'opencode');
  });

  it('does not flush a pending read after the tab becomes hidden', () => {
    vi.useFakeTimers();
    const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
    const patchSession = vi.fn();
    const { rerender, unmount } = renderHook(
      ({ value }) => useSessionSeen({ session: value, patchSession }),
      { wrapper, initialProps: { value: session } },
    );
    rerender({ value: { ...session, timeUpdated: 200 } });
    hidden.mockReturnValue(true);
    act(() => document.dispatchEvent(new Event('visibilitychange')));
    unmount();
    expect(markSessionSeen).toHaveBeenCalledTimes(1);
    expect(markSessionSeen).toHaveBeenCalledWith('opencode', 's1', 42);
    hidden.mockRestore();
  });

  it('keeps a browsed archive open on repeated events and clears its snooze on restore', () => {
    const patchSession = vi.fn();
    const snoozed = { ...session, archived: true, snoozedUntil: 9999999999999 };
    renderHook(() => useSessionSeen({ session: snoozed, patchSession }), { wrapper });
    act(() => { for (const cb of changedListeners) cb('s1', undefined, { archived: true, snoozedUntil: snoozed.snoozedUntil }, 'opencode'); });
    expect(navigate).not.toHaveBeenCalled();
    act(() => { for (const cb of changedListeners) cb('s1', undefined, { archived: false, snoozedUntil: 0 }, 'opencode'); });
    expect(patchSession).toHaveBeenLastCalledWith({ archived: false, snoozedUntil: 0 });
    expect(navigate).not.toHaveBeenCalled();
    act(() => { for (const cb of changedListeners) cb('s1', undefined, { archived: true }, 'opencode'); });
    expect(navigate).toHaveBeenCalledWith('/session/new', { replace: true });
  });

  it('preserves the archive loaded after a stale cached detail on reconnect', async () => {
    vi.useFakeTimers();
    const archived = { ...session, archived: true };
    useApiStore.setState({ peekSession: vi.fn(async () => ({ session: archived, messages: [], parts: [] })) });
    const { rerender } = renderHook(({ value }) => useSessionSeen({ session: value, patchSession: vi.fn() }), {
      wrapper, initialProps: { value: { ...session, archived: false } },
    });
    rerender({ value: archived });
    act(() => { for (const cb of connectListeners) cb(); });
    await act(async () => vi.advanceTimersByTimeAsync(250));
    expect(navigate).not.toHaveBeenCalled();
  });

  it('uses the owner-qualified sidebar archive on entry, but still closes after a later archive', () => {
    const archived = { ...session, archived: true } as Session;
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [archived]);
    const patchSession = vi.fn();
    renderHook(() => useSessionSeen({ session: { ...session, archived: false }, patchSession, detailReady: false }), { wrapper });
    const publish = (archived: boolean) => act(() => {
      for (const cb of changedListeners) cb(session.id, undefined, { archived }, session.platform);
    });
    publish(true);
    expect(navigate).not.toHaveBeenCalled();
    expect(patchSession).toHaveBeenLastCalledWith({ archived: true });
    publish(false);
    publish(true);
    expect(navigate).toHaveBeenCalledExactlyOnceWith('/session/new', { replace: true });
  });

  it('lets authoritative active detail replace a stale archived sidebar hint', () => {
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [{ ...session, archived: true }]);
    const active = { ...session, archived: false };
    const patchSession = vi.fn();
    const { rerender } = renderHook(({ detailReady }) => useSessionSeen({ session: active, patchSession, detailReady }), {
      wrapper, initialProps: { detailReady: false },
    });
    rerender({ detailReady: true });
    act(() => { for (const cb of changedListeners) cb(session.id, undefined, { archived: true }, session.platform); });
    expect(navigate).toHaveBeenCalledExactlyOnceWith('/session/new', { replace: true });
  });

  it.each([0, 9999999999999])('keeps the cached archive when the sidebar is stale and active (snooze %i)', snoozedUntil => {
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [{ ...session, archived: false }]);
    const patchSession = vi.fn();
    const patch = { archived: true, snoozedUntil };
    renderHook(() => useSessionSeen({ session: { ...session, ...patch }, patchSession, detailReady: false }), { wrapper });
    act(() => { for (const cb of changedListeners) cb(session.id, undefined, patch, session.platform); });
    expect(navigate).not.toHaveBeenCalled();
    expect(patchSession).toHaveBeenLastCalledWith(patch);
  });

  it('closes on a new snooze even when the sidebar already knows the session is archived', () => {
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [{ ...session, archived: true, snoozedUntil: 0 }]);
    const patchSession = vi.fn();
    renderHook(() => useSessionSeen({ session: { ...session, archived: false }, patchSession, detailReady: false }), { wrapper });
    const patch = { archived: true, snoozedUntil: Date.now() + 60_000 };
    act(() => { for (const cb of changedListeners) cb(session.id, undefined, patch, session.platform); });
    expect(navigate).toHaveBeenCalledExactlyOnceWith('/session/new', { replace: true });
    expect(patchSession).toHaveBeenLastCalledWith(patch);
  });

  it('does not let the first detail read rewind a live archive confirmation', () => {
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [{ ...session, archived: true }]);
    const active = { ...session, archived: false };
    const patchSession = vi.fn();
    const { rerender } = renderHook(({ detailReady }) => useSessionSeen({ session: active, patchSession, detailReady }), {
      wrapper, initialProps: { detailReady: false },
    });
    const confirmArchive = () => act(() => {
      for (const cb of changedListeners) cb(session.id, undefined, { archived: true }, session.platform);
    });
    confirmArchive();
    rerender({ detailReady: true });
    confirmArchive();
    expect(navigate).not.toHaveBeenCalled();
  });

  it.each(['opencode', 'r-box:opencode'])('selects the next conversation after snoozing on %s', (platform) => {
    cacheMock.spy = false;
    const patchSession = vi.fn();
    const current = { ...session, platform };
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [current, { ...current, id: 'next' }]);
    renderHook(() => useSessionSeen({ session: current, patchSession }), { wrapper });
    const patch = { archived: true, snoozedUntil: Date.now() + 60_000 };
    act(() => { for (const cb of changedListeners) cb('s1', undefined, patch, platform); });
    expect(patchSession).toHaveBeenLastCalledWith(patch);
    expect(navigate).toHaveBeenCalledWith('/session/next', { replace: true });
    expect(getSidebarSessions().find(row => row.id === 's1')).toMatchObject(patch);
  });

  it('applies an upstream rename of the open session only', () => {
    const patchSession = vi.fn();
    const { unmount } = renderHook(() => useSessionSeen({ session, patchSession }), { wrapper });
    patchSession.mockClear();
    for (const cb of changedListeners) {
      cb('other', undefined, { title: 'Nope' });
      cb('s1', undefined, {});
      cb('s1', undefined, { title: 'Renamed' });
    }
    expect(patchSession.mock.calls).toEqual([[{ title: 'Renamed' }]]);
    unmount();
    expect(changedListeners.size).toBe(0);
  });

  it('re-reads the title when an identity-only change may have superseded a rename', async () => {
    vi.useFakeTimers();
    const peekSession = vi.fn(async () => ({ session: { ...session, title: 'Renamed' } }));
    useApiStore.setState({ peekSession } as never);
    const patchSession = vi.fn();
    const { unmount } = renderHook(() => useSessionSeen({ session, patchSession }), { wrapper });
    patchSession.mockClear();
    for (const cb of changedListeners) {
      cb('s1', undefined, { status: 'busy' } as never); // status-only: no fetch
      cb('s1');
      cb('s1'); // coalesced into one fetch
    }
    await act(async () => vi.advanceTimersByTime(250));
    expect(peekSession).toHaveBeenCalledTimes(1);
    expect(peekSession).toHaveBeenCalledWith('s1', expect.any(AbortSignal), 'opencode');
    expect(patchSession).toHaveBeenCalledWith({ title: 'Renamed' });
    unmount();
  });

  it('drops a title fetch that a newer rename or fetch overtook', async () => {
    vi.useFakeTimers();
    const resolvers: Array<(title: string) => void> = [];
    const peekSession = vi.fn(() => new Promise((resolve) => {
      resolvers.push((title) => resolve({ session: { ...session, title } }));
    }));
    useApiStore.setState({ peekSession } as never);
    const patchSession = vi.fn();
    const { unmount } = renderHook(() => useSessionSeen({ session, patchSession }), { wrapper });
    const emit = (patch?: { title?: string }) => { for (const cb of changedListeners) cb('s1', undefined, patch); };
    patchSession.mockClear();

    emit();
    await act(async () => vi.advanceTimersByTime(250));
    emit({ title: 'Newest' }); // arrives while the fetch is in flight
    await act(async () => resolvers[0]('Stale'));
    expect(patchSession.mock.calls).toEqual([[{ title: 'Newest' }]]);

    emit();
    await act(async () => vi.advanceTimersByTime(250));
    emit();
    await act(async () => vi.advanceTimersByTime(250));
    await act(async () => resolvers[2]('Second fetch'));
    await act(async () => resolvers[1]('First fetch')); // resolves out of order
    expect(patchSession).toHaveBeenLastCalledWith({ title: 'Second fetch' });
    expect(patchSession).toHaveBeenCalledTimes(2);
    unmount();
  });

  it('advances a cached entry watermark to the authoritative timestamp once the burst settles', async () => {
    vi.useFakeTimers();
    const patchSession = vi.fn();
    const { rerender, unmount } = renderHook(
      ({ value }) => useSessionSeen({ session: value, patchSession }),
      { wrapper, initialProps: { value: session } },
    );
    expect(markSessionSeen).toHaveBeenLastCalledWith('opencode', 's1', 42);
    rerender({ value: { ...session, timeUpdated: 100, seen: false } });
    await act(async () => vi.advanceTimersByTime(400));
    rerender({ value: { ...session, timeUpdated: 200, seen: false } });
    await act(async () => vi.advanceTimersByTime(499));
    expect(markSessionSeen).toHaveBeenCalledTimes(1);
    await act(async () => vi.advanceTimersByTime(1));
    expect(markSessionSeen).toHaveBeenCalledTimes(2);
    expect(markSessionSeen).toHaveBeenLastCalledWith('opencode', 's1', 200);
    expect(patchRecentSession).toHaveBeenLastCalledWith('s1', { seen: true, seenTimeUpdated: 200 }, 'opencode');
    expect(recheckNotifyData).toHaveBeenCalledTimes(2);
    rerender({ value: { ...session, timeUpdated: 200 } });
    await act(async () => vi.advanceTimersByTime(1000));
    expect(markSessionSeen).toHaveBeenCalledTimes(2);
    unmount();
  });

});
