// @vitest-environment jsdom

import { PR_METADATA_KEY } from './prMetadataKey';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { QueryObserver } from '@tanstack/react-query';

// Spy on the collaborators before importing the module under test so
// the module captures the mocked references.
const notifyPromptDismissed = vi.fn();
const recheckNotifyData = vi.fn();
const clearSettingsCache = vi.fn();
vi.mock('./projectSettingsCache', () => ({ clearSettingsCache: () => clearSettingsCache() }));

vi.mock('./useToastNotify', () => ({
  notifyPromptDismissed: (...args: unknown[]) => notifyPromptDismissed(...args),
}));
vi.mock('./useNotifyData', () => ({
  recheckNotifyData: (...args: unknown[]) => recheckNotifyData(...args),
}));

import {
  __handleResolvedForTests,
  __handleSurfaceForTests,
  __handleSessionChangedForTests,
  __handleQueueUpdatedForTests,
  __handleProjectsChangedForTests,
  __handlePRMetadataForTests,
  onPRMetadataUpdated,
  __resetForTests,
  onSessionChanged,
  onGitCommand,
  onSessionActivity,
  onSessionStartProgress,
  onQueueUpdated,
  onProjectsChanged,
  onInboxChanged,
  onSessionModelsChanged,
  onSseConnect,
  useGlobalEvents,
} from './useGlobalEvents';
import { onPageResume } from './pageResume';
import { KEEPALIVE_TIMEOUT_MS } from './sseKeepalive';
import { queryClient } from './queryClient';

class FakeEventSource {
  static instances: FakeEventSource[] = [];

  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  url: string;

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  listeners = new Map<string, (event?: { data: string }) => void>();
  addEventListener(name: string, listener: (event?: { data: string }) => void) { this.listeners.set(name, listener); }
  close() {}
  open() { this.onopen?.(); }
  error() { this.onerror?.(); }
}

(globalThis as unknown as { EventSource: typeof FakeEventSource }).EventSource = FakeEventSource;

let hidden = false;
Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden });

/** Hide the tab, let `ms` pass, then bring it back. */
async function awayFor(ms: number) {
  hidden = true;
  act(() => { document.dispatchEvent(new Event('visibilitychange')); });
  await act(() => vi.advanceTimersByTimeAsync(ms));
  hidden = false;
  act(() => { document.dispatchEvent(new Event('visibilitychange')); });
}

describe('useGlobalEvents connection', () => {
  it('rechecks notifications if another device marks a session seen while the app is hidden', () => {
    hidden = true;
    const { unmount } = renderHook(() => useGlobalEvents());
    try {
      recheckNotifyData.mockClear();
      const source = FakeEventSource.instances.at(-1)!;
      source.listeners.get('ocman.session.seen')?.({ data: '{"sessionID":"s","platform":"owner:agent"}' });
      expect(recheckNotifyData).toHaveBeenCalledOnce();
    } finally {
      hidden = false;
      unmount();
    }
  });

  it('clears settings on SSE invalidation and reconnect', () => {
    const { unmount } = renderHook(() => useGlobalEvents());
    clearSettingsCache.mockClear();
    const source = FakeEventSource.instances.at(-1)!;
    act(() => source.listeners.get('ocman.settings.changed')!());
    expect(clearSettingsCache).toHaveBeenCalledTimes(1);
    act(() => source.open());
    expect(clearSettingsCache).toHaveBeenCalledTimes(2);
    unmount();
  });
  it('delivers git hints, rejects malformed payloads, and unsubscribes', () => {
    const changed = vi.fn();
    const unsubscribe = onGitCommand(changed);
    const { unmount } = renderHook(() => useGlobalEvents());
    const emit = FakeEventSource.instances.at(-1)!.listeners.get('ocman.git.command')!;
    const hint = { sessionID: 's', action: 'push', remoteId: 'box', projectId: 'p', directory: '/repo' };
    for (const value of ['{', 'null', '{}', JSON.stringify({ ...hint, action: 'status' }), JSON.stringify(hint)]) {
      emit({ data: value });
    }
    expect(changed).toHaveBeenCalledExactlyOnceWith(hint);
    unsubscribe();
    emit({ data: JSON.stringify(hint) });
    expect(changed).toHaveBeenCalledOnce();
    unmount();
  });
  it('delivers session start progress and ignores malformed payloads', () => {
    const progress = vi.fn();
    const unsubscribe = onSessionStartProgress(progress);
    const { unmount } = renderHook(() => useGlobalEvents());
    const emit = FakeEventSource.instances.at(-1)!.listeners.get('ocman.session.start.progress')!;
    act(() => {
      emit({ data: '{' });
      emit({ data: '{"startId":"a","step":"opencode"}' });
      emit({ data: '{"startId":"a","step":"opencode","state":"active"}' });
    });
    expect(progress).toHaveBeenCalledExactlyOnceWith('a', 'opencode', 'active');
    unsubscribe();
    unmount();
  });

  it('delivers activity timestamps and ignores malformed payloads', () => {
    const activity = vi.fn();
    const unsubscribe = onSessionActivity(activity);
    const { unmount } = renderHook(() => useGlobalEvents());
    const emit = FakeEventSource.instances.at(-1)!.listeners.get('ocman.session.activity')!;
    act(() => {
      emit({ data: '{' });
      emit({ data: 'null' });
      emit({ data: '{"sessionID":"s","timeUpdated":"123"}' });
      emit({ data: '{"sessionID":"s","timeUpdated":123}' });
    });
    expect(activity).toHaveBeenCalledExactlyOnceWith('s', 123);
    unsubscribe();
    emit({ data: '{"sessionID":"s","timeUpdated":124}' });
    expect(activity).toHaveBeenCalledOnce();
    unmount();
  });
  it('delivers session model changes and ignores malformed payloads', () => {
    const changed = vi.fn();
    const unsubscribe = onSessionModelsChanged(changed);
    const { unmount } = renderHook(() => useGlobalEvents());
    const emit = FakeEventSource.instances.at(-1)!.listeners.get('ocman.session.models')!;
    act(() => {
      emit({ data: '{' });
      emit({ data: '{"sessionID":"s1"}' });
      emit({ data: '{"platform":"opencode"}' });
      emit({ data: '{"platform":"opencode","sessionID":"s1"}' });
    });
    expect(changed).toHaveBeenCalledExactlyOnceWith({ platform: 'opencode', sessionID: 's1' });
    unsubscribe();
    emit({ data: '{"platform":"opencode","sessionID":"s1"}' });
    expect(changed).toHaveBeenCalledOnce();
    unmount();
  });
  it('refreshes inbox subscribers when a permission changes and unsubscribes cleanly', () => {
    const changed = vi.fn();
    const unsubscribe = onInboxChanged(changed);
    const { unmount } = renderHook(() => useGlobalEvents());
    const source = FakeEventSource.instances.at(-1)!;
    act(() => source.listeners.get('ocman.inbox.changed')?.());
    expect(changed).toHaveBeenCalledOnce();
    unsubscribe();
    act(() => source.listeners.get('ocman.inbox.changed')?.());
    expect(changed).toHaveBeenCalledOnce();
    unmount();
  });
  beforeEach(() => {
    vi.useFakeTimers();
    FakeEventSource.instances = [];
    __resetForTests();
  });

  afterEach(() => {
    __resetForTests();
    vi.useRealTimers();
  });

  it('opens a fresh stream after a hard connection failure', async () => {
    const reconcile = vi.fn();
    const unsubscribe = onSseConnect(reconcile);
    const { unmount } = renderHook(() => useGlobalEvents());
    expect(FakeEventSource.instances).toHaveLength(1);

    act(() => FakeEventSource.instances[0].open());
    reconcile.mockClear();
    act(() => FakeEventSource.instances[0].error());
    await act(() => vi.runOnlyPendingTimersAsync());

    expect(FakeEventSource.instances).toHaveLength(2);
    expect(FakeEventSource.instances[1].url).toBe('/api/events');
    act(() => FakeEventSource.instances[1].open());
    expect(reconcile).toHaveBeenCalledOnce();
    unsubscribe();
    unmount();
  });

  it('backs off repeated failures while the backend remains unavailable', async () => {
    const random = vi.spyOn(Math, 'random').mockReturnValue(1);
    const { unmount } = renderHook(() => useGlobalEvents());

    for (const delay of [1_000, 2_000, 4_000, 8_000, 16_000, 32_000, 60_000, 60_000]) {
      const count = FakeEventSource.instances.length;
      act(() => FakeEventSource.instances[count - 1].error());
      await act(() => vi.advanceTimersByTimeAsync(delay - 1));
      expect(FakeEventSource.instances).toHaveLength(count);
      await act(() => vi.advanceTimersByTimeAsync(1));
      expect(FakeEventSource.instances).toHaveLength(count + 1);
    }

    random.mockRestore();
    unmount();
  });

  // Sleep or a network change can leave the socket half-open: the
  // EventSource still reports open, so no error fires and nothing ever
  // reconciles the events broadcast meanwhile.
  it('replaces a silently dead stream and reconciles when the user returns', async () => {
    const reconcile = vi.fn();
    const unsubscribe = onSseConnect(reconcile);
    const { unmount } = renderHook(() => useGlobalEvents());
    act(() => FakeEventSource.instances[0].open());
    reconcile.mockClear();

    // Shorter than the keepalive watchdog, so only the resume signal acts.
    await awayFor(KEEPALIVE_TIMEOUT_MS - 1);

    expect(FakeEventSource.instances).toHaveLength(2);
    act(() => FakeEventSource.instances[1].open());
    expect(reconcile).toHaveBeenCalledOnce();
    unsubscribe();
    unmount();
  });

  it('replaces a visible stream that stops receiving keepalives', async () => {
    const reconcile = vi.fn();
    const unsubscribe = onSseConnect(reconcile);
    const { unmount } = renderHook(() => useGlobalEvents());
    const first = FakeEventSource.instances[0];
    act(() => first.open());
    reconcile.mockClear();

    await act(() => vi.advanceTimersByTimeAsync(KEEPALIVE_TIMEOUT_MS - 1));
    act(() => first.listeners.get('ocman.keepalive')!());
    await act(() => vi.advanceTimersByTimeAsync(KEEPALIVE_TIMEOUT_MS - 1));
    expect(FakeEventSource.instances).toHaveLength(1);

    await act(() => vi.advanceTimersByTimeAsync(1));
    expect(FakeEventSource.instances).toHaveLength(2);
    act(() => FakeEventSource.instances[1].open());
    expect(reconcile).toHaveBeenCalledOnce();
    unsubscribe();
    unmount();
  });

  it('probes the backend when a stream goes silent', async () => {
    const fetch = vi.fn(async () => new Response('{}'));
    vi.stubGlobal('fetch', fetch);
    const { unmount } = renderHook(() => useGlobalEvents());
    await act(() => vi.advanceTimersByTimeAsync(KEEPALIVE_TIMEOUT_MS));
    expect(fetch).toHaveBeenCalledWith('/api/auth/me', expect.anything());
    unmount();
    vi.unstubAllGlobals();
  });

  it('keeps the stream whose opening ended an outage and wakes the others', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => { throw new TypeError('Failed to fetch'); }));
    const resumed = vi.fn();
    const { unmount } = renderHook(() => useGlobalEvents());
    const unsubscribe = onPageResume(resumed);
    act(() => FakeEventSource.instances[0].error());
    await act(() => vi.advanceTimersByTimeAsync(1_500));
    const count = FakeEventSource.instances.length;
    act(() => FakeEventSource.instances.at(-1)!.open());
    expect(resumed).toHaveBeenCalledOnce();
    expect(FakeEventSource.instances).toHaveLength(count);
    unsubscribe();
    unmount();
    vi.unstubAllGlobals();
  });

  it('reconnects at once on return instead of waiting out a long backoff', async () => {
    vi.spyOn(Math, 'random').mockReturnValue(1);
    const { unmount } = renderHook(() => useGlobalEvents());
    for (let i = 0; i < 7; i++) {
      act(() => FakeEventSource.instances.at(-1)!.error());
      await act(() => vi.runOnlyPendingTimersAsync());
    }
    act(() => FakeEventSource.instances.at(-1)!.error());
    const count = FakeEventSource.instances.length;

    // Away for less than the pending 60s backoff.
    await awayFor(45_000);

    expect(FakeEventSource.instances).toHaveLength(count + 1);
    vi.mocked(Math.random).mockRestore();
    unmount();
  });

  it('cancels a pending reconnect when the last consumer unmounts', async () => {
    const { unmount } = renderHook(() => useGlobalEvents());
    act(() => FakeEventSource.instances[0].error());

    unmount();
    await act(() => vi.runOnlyPendingTimersAsync());

    expect(FakeEventSource.instances).toHaveLength(1);
  });
});

describe('useGlobalEvents resolved handler', () => {
  beforeEach(() => {
    notifyPromptDismissed.mockClear();
    recheckNotifyData.mockClear();
  });

  it('dismisses the toast and rechecks notify on a valid payload', () => {
    __handleResolvedForTests(
      JSON.stringify({ platform: 'claudecode', sessionID: 'sess-1', permissionId: 'p1', reason: 'auto-approved' }),
    );
    expect(notifyPromptDismissed).toHaveBeenCalledWith('sess-1');
    expect(recheckNotifyData).toHaveBeenCalledTimes(1);
    expect(recheckNotifyData).toHaveBeenCalledWith({
      platform: 'claudecode', sessionId: 'sess-1', requestId: 'p1', kind: 'permission',
    });
  });

  it('dismisses the toast for a resolved question payload', () => {
    __handleResolvedForTests(
      JSON.stringify({ platform: 'opencode', sessionID: 'sess-q', requestId: 'r1', reason: 'rejected' }),
    );
    expect(notifyPromptDismissed).toHaveBeenCalledWith('sess-q');
    expect(recheckNotifyData).toHaveBeenCalledTimes(1);
    expect(recheckNotifyData).toHaveBeenCalledWith({
      platform: 'opencode', sessionId: 'sess-q', requestId: 'r1', kind: 'question',
    });
  });

  it('never assumes an owner for a resolution without a platform', () => {
    __handleResolvedForTests(JSON.stringify({ sessionID: 'sess-c', permissionId: 'p1', reason: 'replied' }));
    expect(notifyPromptDismissed).toHaveBeenCalledWith('sess-c');
    expect(recheckNotifyData).toHaveBeenCalledWith(undefined);
  });

  it('retains the owner on remote resolution identities', () => {
    __handleResolvedForTests(JSON.stringify({ sessionID: 'child', permissionId: 'p1', platform: 'r-box:opencode' }));
    expect(recheckNotifyData).toHaveBeenCalledWith({
      platform: 'r-box:opencode', sessionId: 'child', requestId: 'p1', kind: 'permission',
    });
  });

  it('only schedules a refresh when a resolution has no request identity', () => {
    __handleResolvedForTests(JSON.stringify({ sessionID: 'same', platform: 'opencode' }));
    expect(recheckNotifyData).toHaveBeenCalledWith(undefined);
  });

  it('ignores payloads without a sessionID', () => {
    __handleResolvedForTests(JSON.stringify({ permissionId: 'p1' }));
    expect(notifyPromptDismissed).not.toHaveBeenCalled();
    expect(recheckNotifyData).not.toHaveBeenCalled();
  });
});

describe('useGlobalEvents surface handler', () => {
  beforeEach(() => {
    notifyPromptDismissed.mockClear();
    recheckNotifyData.mockClear();
  });

  it('rechecks notify without dismissing a toast (flagged/idle)', () => {
    __handleSurfaceForTests(JSON.stringify({ sessionID: 'sess-2', reason: 'flagged' }));
    expect(recheckNotifyData).toHaveBeenCalledTimes(1);
    expect(notifyPromptDismissed).not.toHaveBeenCalled();
  });

  it('ignores malformed or session-less payloads', () => {
    __handleSurfaceForTests('nope');
    __handleSurfaceForTests(JSON.stringify({ reason: 'flagged' }));
    expect(recheckNotifyData).not.toHaveBeenCalled();
  });
});

describe('useGlobalEvents session.changed handler', () => {
  it('notifies registered listeners with the session id', () => {
    const cb = vi.fn();
    const unsub = onSessionChanged(cb);
    __handleSessionChangedForTests(JSON.stringify({ sessionID: 'sess-new' }));
    expect(cb).toHaveBeenCalledWith('sess-new', undefined, undefined, undefined);
    unsub();
    __handleSessionChangedForTests(JSON.stringify({ sessionID: 'sess-2' }));
    expect(cb).toHaveBeenCalledTimes(1); // not called after unsubscribe
  });

  it('forwards a provisional session row when present', () => {
    const cb = vi.fn();
    const unsub = onSessionChanged(cb);
    const session = { id: 'sess-new', directory: '/repo/a' };
    __handleSessionChangedForTests(JSON.stringify({ sessionID: 'sess-new', session }));
    expect(cb).toHaveBeenCalledWith('sess-new', session, undefined, undefined);
    unsub();
  });

  it('forwards a session patch when present', () => {
    const cb = vi.fn();
    const unsub = onSessionChanged(cb);
    const patch = { status: 'busy' };
    __handleSessionChangedForTests(JSON.stringify({ sessionID: 'sess-live', patch }));
    expect(cb).toHaveBeenCalledWith('sess-live', undefined, patch, undefined);
    unsub();
  });

  it('preserves the compound platform on completion events', () => {
    const cb = vi.fn();
    const unsub = onSessionChanged(cb);
    const patch = { status: 'waiting' };
    __handleSessionChangedForTests(JSON.stringify({ sessionID: 'shared', platform: 'r-owner:opencode', patch }));
    expect(cb).toHaveBeenCalledWith('shared', undefined, patch, 'r-owner:opencode');
    const session = { id: 'shared', platform: 'r-owner:opencode' };
    __handleSessionChangedForTests(JSON.stringify({ sessionID: 'shared', session }));
    expect(cb).toHaveBeenLastCalledWith('shared', session, undefined, session.platform);
    unsub();
  });
  it('preserves the owner of a lifecycle patch', () => {
    const cb = vi.fn();
    const unsub = onSessionChanged(cb);
    const patch = { status: 'limited', resetsAt: 12345 };
    __handleSessionChangedForTests(JSON.stringify({ sessionID: 'same', platform: 'fake', patch }));
    expect(cb).toHaveBeenCalledWith('same', undefined, patch, 'fake');
    unsub();
  });

  it('ignores malformed or session-less payloads', () => {
    const cb = vi.fn();
    const unsub = onSessionChanged(cb);
    __handleSessionChangedForTests('nope');
    __handleSessionChangedForTests(JSON.stringify({ reason: 'x' }));
    expect(cb).not.toHaveBeenCalled();
    unsub();
  });
});

describe('useGlobalEvents queue.updated handler', () => {
  it('notifies registered listeners with the session id and messages', () => {
    const cb = vi.fn();
    const unsub = onQueueUpdated(cb);
    // No messages key → undefined (listener falls back to a refetch).
    __handleQueueUpdatedForTests(JSON.stringify({ sessionID: 'sess-q' }));
    expect(cb).toHaveBeenCalledWith('sess-q', undefined);
    // With messages → forwarded so the listener applies them directly.
    const msgs = [{ id: 'a', text: 'hi', hasImages: false, createdAt: 1 }];
    __handleQueueUpdatedForTests(JSON.stringify({ sessionID: 'sess-q', messages: msgs }));
    expect(cb).toHaveBeenCalledWith('sess-q', msgs);
    unsub();
    __handleQueueUpdatedForTests(JSON.stringify({ sessionID: 'sess-q2' }));
    expect(cb).toHaveBeenCalledTimes(2); // not called after unsubscribe
  });

  it('ignores malformed or session-less payloads', () => {
    const cb = vi.fn();
    const unsub = onQueueUpdated(cb);
    __handleQueueUpdatedForTests('nope');
    __handleQueueUpdatedForTests(JSON.stringify({ reason: 'x' }));
    expect(cb).not.toHaveBeenCalled();
    unsub();
  });
});

describe('useGlobalEvents projects.changed handler', () => {
  it('invalidates cached final-identity lookups after a merge or inventory change', () => {
    const invalidate = vi.spyOn(queryClient, 'invalidateQueries');
    __handleProjectsChangedForTests();
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['project-identities'] });
    invalidate.mockRestore();
  });
  it('notifies registered listeners', () => {
    const cb = vi.fn();
    const unsub = onProjectsChanged(cb);
    __handleProjectsChangedForTests();
    expect(cb).toHaveBeenCalledOnce();
    unsub();
    __handleProjectsChangedForTests();
    expect(cb).toHaveBeenCalledOnce();
  });
});

describe('useGlobalEvents pr.metadata handler', () => {
  const queryKey = [PR_METADATA_KEY, 'opencode', 's1', []];
  let unsubscribe: (() => void) | undefined;
  const observe = (queryFn: () => Promise<string>) => {
    unsubscribe = new QueryObserver(queryClient, { queryKey, queryFn, staleTime: Infinity }).subscribe(() => {});
  };

  afterEach(() => {
    unsubscribe?.();
    vi.useRealTimers();
    queryClient.clear();
  });

  it('re-reads popup metadata that settled before the event', async () => {
    vi.useFakeTimers();
    const queryFn = vi.fn().mockResolvedValue('fresh');
    observe(queryFn);
    await vi.advanceTimersByTimeAsync(0);
    expect(queryFn).toHaveBeenCalledTimes(1);
    __handlePRMetadataForTests();
    await vi.advanceTimersByTimeAsync(200);
    expect(queryFn).toHaveBeenCalledTimes(2);
  });

  it('reads again after the initial read that was in flight when the event arrived', async () => {
    vi.useFakeTimers();
    let release!: (value: string) => void;
    const queryFn = vi.fn()
      .mockReturnValueOnce(new Promise<string>(resolve => { release = resolve; }))
      .mockResolvedValue('fresh');
    observe(queryFn);
    await vi.advanceTimersByTimeAsync(0);
    __handlePRMetadataForTests();
    await vi.advanceTimersByTimeAsync(200);
    expect(queryFn).toHaveBeenCalledTimes(1);
    release('stale');
    await vi.advanceTimersByTimeAsync(200);
    expect(queryFn).toHaveBeenCalledTimes(2);
  });

  it('notifies registered panes once the refresh settles', async () => {
    vi.useFakeTimers();
    const cb = vi.fn();
    const off = onPRMetadataUpdated(cb);
    __handlePRMetadataForTests();
    __handlePRMetadataForTests();
    await vi.advanceTimersByTimeAsync(200);
    expect(cb).toHaveBeenCalledOnce();
    off();
    __handlePRMetadataForTests();
    await vi.advanceTimersByTimeAsync(200);
    expect(cb).toHaveBeenCalledOnce();
  });
});
