// @vitest-environment jsdom
//
// Tests for `useSession` — the hook that wraps the pure
// `sessionReducer` with the EventSource lifecycle. The hook is
// intentionally small (~80 lines) so the test surface is
// proportional: lifecycle, dispatch routing, reconnect, refetch on
// idle. We do not re-test the reducer here — see
// `sessionReducer.test.ts` for the state-transition table.

import { inUnloadedHistory } from '../../lib/historyGap';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { renderHook, act, waitFor } from '@testing-library/react';
import type { SessionDetail } from '../../lib/api';
import { useSession } from './useSession';
import { useMessageBookmarks } from './useMessageBookmarks';
import { useApiStore } from '../../lib/apiStore';
import { KEEPALIVE_TIMEOUT_MS } from '../../lib/sseKeepalive';
import { SIDEBAR_SESSIONS_KEY } from '../../lib/sessionsCache';
import { queryClient } from '../../lib/queryClient';
import type { OceEvent } from '../../lib/conversation/events';
import { PROGRESS_RECONCILE_MS, SETTLE_RECONCILE_MS, STALE_RECONCILE_MS } from '../../lib/conversation/conversationStream';
import { COMMIT_READ_DELAY_MS } from './useSessionLifecycle';
import { onQueueUpdated } from '../../lib/useGlobalEvents';
import { remoteLog } from '../../lib/remoteLog';
import { APIError, AuthError, throwForStatus } from '../../lib/api.requests';
import { hello, oceEnvelope, partUpserted, streamSessionId, textDelta } from '../../test/oce';

// ---------- Fake EventSource ----------

class FakeEventSource {
  static OPEN = 1 as const;
  static CONNECTING = 0 as const;
  static CLOSED = 2 as const;
  static instances: FakeEventSource[] = [];

  url: string;
  readyState: number = FakeEventSource.CONNECTING;
  withCredentials = false;
  onopen: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  listeners: Record<string, Array<(ev: MessageEvent) => unknown>> = {};
  closed = false;

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(name: string, cb: (ev: MessageEvent) => unknown) {
    (this.listeners[name] ||= []).push(cb);
  }

  removeEventListener() {}

  open() {
    this.readyState = FakeEventSource.OPEN;
    this.onopen?.(new Event('open'));
  }

  emitMessage(data: unknown) {
    const payload = typeof data === 'string' ? data : JSON.stringify(data);
    const event = new MessageEvent('message', { data: payload });
    this.onmessage?.(event);
    for (const cb of this.listeners.message || []) cb(event);
  }

  emitOce(event: OceEvent, opts?: { sessionId?: string; epoch?: string; seq?: number }) {
    this.emitNamed('oce', oceEnvelope(opts?.sessionId ?? streamSessionId(this.url), event, opts));
  }

  emitNamed(name: string, data: unknown) {
    const payload = typeof data === 'string' ? data : JSON.stringify(data);
    const event = new MessageEvent(name, { data: payload });
    for (const cb of this.listeners[name] || []) cb(event);
  }

  error() {
    this.readyState = FakeEventSource.CLOSED;
    this.onerror?.(new Event('error'));
  }

  close() {
    this.closed = true;
    this.readyState = FakeEventSource.CLOSED;
  }

  static latest(): FakeEventSource | undefined {
    return FakeEventSource.instances[FakeEventSource.instances.length - 1];
  }

  static reset() {
    FakeEventSource.instances.length = 0;
  }
}

(globalThis as unknown as { EventSource: typeof FakeEventSource }).EventSource = FakeEventSource;

// ---------- Fixtures ----------

const SID = 'sess-1';

it('routes a notification deep link to its explicit owner instead of a same-id cached owner', async () => {
  const detail = makeDetail();
  useApiStore.getState().setCachedSession(SID, detail);
  const fetchSession = vi.fn().mockResolvedValue({ ...detail, session: { ...detail.session, platform: 'r-laptop:opencode' } });
  const { unmount } = renderHook(() => useSession(SID, { platform: 'r-laptop:opencode', fetchSession }));
  await waitFor(() => expect(fetchSession).toHaveBeenCalledWith(SID, 30, 0, expect.any(AbortSignal), 'r-laptop:opencode', false));
  unmount();
});

it('keeps the active session open while earlier messages await retry', async () => {
  const detail = makeDetail();
  const fetchSession = vi.fn().mockResolvedValueOnce({ ...detail, historyRetryOffset: 0 }).mockResolvedValue(detail);
  const hook = renderHook(() => useSession(SID, { fetchSession }));
  await waitFor(() => expect(hook.result.current.refreshError).toContain('Earlier messages'));
  expect(hook.result.current.session?.id).toBe(SID);
  expect(hook.result.current.loadError).toBeNull();
  await act(async () => { await hook.result.current.reload(); });
  expect(hook.result.current.refreshError).toBeNull();
  hook.unmount();
});

it('consumes a same-ID redirect before switching back while the detail read is pending', async () => {
  const id = 'ocm_00000000-0000-4000-8000-000000000001';
  const detail = makeDetail();
  const fetchSession = vi.fn().mockResolvedValueOnce({ ...detail, session: { ...detail.session, id, platform: 'second' } })
    .mockImplementation(() => new Promise(() => {}));
  const hook = renderHook(({ platform }) => useSession(id, { platform, fetchSession }), { initialProps: { platform: 'first' } });
  await waitFor(() => expect(hook.result.current.movedTo?.platform).toBe('second'));
  hook.rerender({ platform: 'second' });
  expect(hook.result.current.movedTo).toBeNull();
  hook.rerender({ platform: 'first' });
  expect(hook.result.current.movedTo).toBeNull();
  hook.unmount();
});

it('reports the conversation a stale platform session link belongs to without loading it', async () => {
  const detail = makeDetail();
  const conversation = 'ocm_00000000-0000-4000-8000-000000000001';
  const fetchSession = vi.fn().mockResolvedValue({ ...detail, session: { ...detail.session, id: conversation, platform: 'claude' } });
  const { result, unmount } = renderHook(() => useSession(SID, { fetchSession }));
  await waitFor(() => expect(result.current.movedTo).toEqual({ from: SID, id: conversation, platform: 'claude' }));
  expect(result.current.session).toBeNull();
  expect(useApiStore.getState().getCachedSession(SID)).toBeFalsy();
  unmount();
});

function makeDetail(overrides: Partial<SessionDetail> = {}): SessionDetail {
  return {
    session: {
      id: SID,
      platform: 'opencode',
      projectId: 'proj-1',
      title: 'Test session',
      directory: '/tmp/proj',
      timeCreated: 1_000,
      timeUpdated: 2_000,
      summaryAdditions: null,
      summaryDeletions: null,
      summaryFiles: null,
      shareUrl: null,
      messageCount: 0,
      durationMs: 0,
      activeDurationMs: 0,
      totalInputTokens: 0,
      totalOutputTokens: 0,
      totalCost: 0,
      status: 'done',
      liveConnection: true,
      pendingPermission: false,
      pendingQuestion: false,
      archived: false,
      seen: true,
      pinned: false,
      pinnedAt: 0,
      seenTimeUpdated: 0,
      unreadCount: 0,
    },
    messages: [],
    parts: [],
    totalMessages: 0,
    contextTokenCount: 0,
    defaultAgent: 'build',
    defaultModel: 'claude-opus-4',
    ...overrides,
  };
}

// ---------- Test scaffolding ----------

beforeEach(() => {
  FakeEventSource.reset();
  queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, []);
  useApiStore.setState({sessionCache: new Map(), sessionCacheOrder: [] });
});

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('useSession — bounded stream work (#722)', () => {

  const delta = (offset: number, text: string) => textDelta('p', offset, text);
  const busy: OceEvent = { type: 'session.status', status: 'busy', notice: null };
  const idleEdge: OceEvent = { type: 'session.status', status: 'done', provisional: true, notice: null };
  const turnEnded = (outcome: 'done' | 'error' = 'done'): OceEvent => ({ type: 'turn.ended', outcome, endedAt: 1 });
  const textOf = (parts: SessionDetail['parts']) => {
    const data = parts.find((p) => p.id === 'p')?.data;
    return (typeof data === 'string' ? JSON.parse(data) : data)?.text;
  };
  async function setup(debug = false) {
    vi.useFakeTimers();
    let frame: FrameRequestCallback = () => {};
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => { frame = cb; return 1; });
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {});
    const fetchSession = vi.fn(async (id: string) => {
      const detail = makeDetail();
      return { ...detail, session: { ...detail.session, id } };
    });
    const hook = renderHook(({ id }) => useSession(id, { fetchSession, debug }), { initialProps: { id: SID } });
    await act(async () => {});
    return { ...hook, fetchSession, sse: FakeEventSource.latest()!, frame: () => act(() => frame(0)) };
  }

  it('recovers missing conversation output after a transient turn-end read failure without a page refresh', async () => {
    const { result, sse, fetchSession, unmount } = await setup();
    const completed = makeDetail({
      messages: [{ id: 'reply', sessionId: SID, timeCreated: 3, data: { role: 'assistant' } }],
      parts: [{ id: 'reply-part', messageId: 'reply', sessionId: SID, data: JSON.stringify({ type: 'text', text: 'Recovered response' }) }],
    });
    fetchSession.mockRejectedValueOnce(new Error('temporary read failure')).mockResolvedValue(completed);
    await act(async () => sse.emitOce(turnEnded()));
    expect(result.current.refreshError).toBe('temporary read failure');
    expect(result.current.messages).toEqual([]);
    await act(async () => vi.advanceTimersByTimeAsync(1_000));
    expect(result.current.messages.map((m) => m.id)).toContain('reply');
    expect(result.current.refreshError).toBeNull();
    unmount();
  });

  it('retries failed cold-stream recovery and preserves events from the failed read', async () => {
    const { result, sse, fetchSession, unmount } = await setup();
    let reject!: (reason: Error) => void;
    fetchSession.mockReturnValueOnce(new Promise<SessionDetail>((_, fail) => { reject = fail; }))
      .mockRejectedValueOnce(new Error('temporary read failure'));
    act(() => {
      sse.emitOce(hello(false));
      sse.emitOce(partUpserted({ id: 'p', messageId: 'm', data: { type: 'text', text: 'Final streamed response' } }, SID, true));
      sse.emitOce(turnEnded());
    });
    // The turn-end read supersedes the cold read, but fails too.
    await act(async () => {
      reject(new Error('superseded'));
    });
    expect(result.current.refreshError).toBe('temporary read failure');
    await act(async () => vi.advanceTimersByTimeAsync(1_000));
    expect(result.current.refreshError).toBeNull();
    expect(textOf(result.current.parts)).toBe('Final streamed response');
    unmount();
  });

  it('renders a sent prompt and response when content and terminal events are missed on an open stream', async () => {
    const { result, sse, fetchSession, unmount } = await setup();
    const messages = [
      { id: 'user', sessionId: SID, timeCreated: 1, data: { role: 'user' as const } },
      { id: 'assistant', sessionId: SID, timeCreated: 2, data: { role: 'assistant' as const } },
    ];
    const parts = messages.map((m) => ({ id: `${m.id}-part`, messageId: m.id, sessionId: SID,
      data: JSON.stringify({ type: 'text', text: m.id === 'user' ? 'My prompt' : 'My response' }) }));
    fetchSession.mockResolvedValue(makeDetail({ messages, parts }));
    act(() => sse.emitOce(busy));
    expect(result.current.messages).toEqual([]);
    await act(async () => vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS));
    expect(result.current.messages).toEqual(messages);
    expect(result.current.parts).toEqual(parts);
    expect(result.current.session?.status).toBe('done');
    expect(sse.closed).toBe(false);
    const reads = fetchSession.mock.calls.length;
    await act(async () => vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS * 2));
    expect(fetchSession).toHaveBeenCalledTimes(reads);
    unmount();
  });

  it('keeps a syncing session loading and retries until history is available', async () => {
    vi.useFakeTimers();
    const fetchSession = vi.fn().mockImplementationOnce(() => throwForStatus(new Response(
      'Waiting for ingested history',
      { status: 503, headers: { 'X-Ocman-Conversation-Error': 'history-syncing' } },
    ))).mockResolvedValue(makeDetail());
    const { result, unmount } = renderHook(() => useSession(SID, { fetchSession }));
    await act(async () => {});
    expect(result.current.loading).toBe(true);
    expect(result.current.status).toBe('loading');
    expect(result.current.loadError).toBeNull();
    await act(async () => vi.advanceTimersByTimeAsync(1_000));
    expect(fetchSession).toHaveBeenCalledTimes(2);
    expect(result.current.historyReady).toBe(true);
    expect(result.current.loading).toBe(false);
    unmount();
  });

  it('keeps the stalled history warning when only the cache says busy', async () => {
    vi.useFakeTimers();
    const detail = makeDetail();
    useApiStore.getState().setCachedSession(SID, { ...detail, session: { ...detail.session, status: 'busy' } });
    const fetchSession = vi.fn().mockRejectedValue(new APIError('syncing', 503, 'history-syncing'));
    const { result, unmount } = renderHook(() => useSession(SID, { fetchSession }));
    await act(async () => vi.advanceTimersByTimeAsync(30_000));
    expect(result.current.session?.status).toBe('busy');
    expect(result.current.refreshError).toMatch(/retry/i);
    unmount();
  });

  it('keeps unrelated refresh errors visible during a live turn', async () => {
    const { result, sse, fetchSession, unmount } = await setup();
    act(() => sse.emitOce({ type: 'session.status', status: 'busy' }));
    fetchSession.mockRejectedValueOnce(new Error('offline'));
    await act(async () => result.current.refresh());
    expect(result.current.session?.status).toBe('busy');
    expect(result.current.refreshError).toBe('offline');
    unmount();
  });

  it('defers stalled history warnings while streaming', async () => {
    vi.useFakeTimers();
    useApiStore.getState().setCachedSession(SID, makeDetail());
    const fetchSession = vi.fn().mockRejectedValue(new APIError('syncing', 503, 'history-syncing'));
    const { result, unmount } = renderHook(() => useSession(SID, { fetchSession }));
    const sse = FakeEventSource.latest()!;
    act(() => {
      sse.emitOce({ type: 'session.status', status: 'busy' });
      sse.emitOce(textDelta('p', 0, 'live'));
    });
    await act(async () => vi.advanceTimersByTimeAsync(30_000));
    expect(textOf(result.current.parts)).toBe('live');
    expect(result.current.session?.status).toBe('busy');
    expect(result.current.refreshError).toBeNull();
    act(() => sse.emitOce({ type: 'session.status', status: 'done' }));
    await act(async () => vi.advanceTimersByTimeAsync(100));
    expect(result.current.refreshError).toMatch(/retry/i);
    fetchSession.mockResolvedValue(makeDetail());
    await act(async () => result.current.refresh());
    expect(result.current.refreshError).toBeNull();
    unmount();
  });

  it('offers Retry instead of loading indefinitely when sync stalls', async () => {
    vi.useFakeTimers();
    const fetchSession = vi.fn().mockRejectedValue(new APIError('syncing', 503, 'history-syncing'));
    const { result, unmount } = renderHook(() => useSession(SID, { fetchSession }));
    await act(async () => {});
    for (const [index, delay] of [1_000, 2_000, 3_000, 4_000, 5_000].entries()) {
      await act(async () => vi.advanceTimersByTimeAsync(delay - 1));
      expect(fetchSession).toHaveBeenCalledTimes(index + 1);
      expect(result.current).toMatchObject({ loading: true, loadError: null });
      await act(async () => vi.advanceTimersByTimeAsync(1));
      expect(fetchSession).toHaveBeenCalledTimes(index + 2);
    }
    expect(result.current).toMatchObject({ loading: false, status: 'error', loadError: expect.stringMatching(/retry/i) });
    await act(async () => vi.advanceTimersByTimeAsync(30_000));
    expect(fetchSession).toHaveBeenCalledTimes(6);
    fetchSession.mockResolvedValue(makeDetail());
    await act(async () => result.current.reload());
    expect(result.current.loadError).toBeNull();
    expect(result.current.historyReady).toBe(true);
    unmount();
  });

  it('keeps the cached compaction boundary during a failed page refresh', async () => {
    vi.useFakeTimers();
    useApiStore.getState().setCachedSession(SID, makeDetail({
      totalMessages: 10,
      messages: [
        { id: 'live', sessionId: SID, timeCreated: 10, data: { role: 'assistant' } },
        { id: 'stored', sessionId: SID, timeCreated: 20, data: { role: 'user' } },
      ],
      stream: { cursor: '', composedMessageIds: ['live'] },
      compactions: [{ id: 'compact', at: 25, status: 'completed' }],
    }));
    const fetchSession = vi.fn().mockRejectedValue(new Error('offline'));
    const { result, unmount } = renderHook(() => useSession(SID, { fetchSession }));
    expect(result.current.oldestStoredAt).toBe(20);
    await act(async () => vi.advanceTimersByTimeAsync(0));
    expect(result.current.refreshError).toBe('offline');
    expect(result.current.compactions?.[0]?.id).toBe('compact');
    expect(result.current.oldestStoredAt).toBe(20);
    unmount();
  });

  it('retains cached streamed text when retrying a failed page restoration', async () => {
    vi.useFakeTimers();
    const message = { id: 'm', sessionId: SID, timeCreated: 1, data: { role: 'assistant' as const } };
    const part = { id: 'p', messageId: 'm', sessionId: SID, data: JSON.stringify({ type: 'text', text: 'Streamed ahead' }) };
    const detail = makeDetail({ session: { ...makeDetail().session, status: 'busy' }, messages: [message], parts: [part] });
    useApiStore.getState().setCachedSession(SID, detail);
    const fetchSession = vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValue({
      ...detail, parts: [{ ...part, data: JSON.stringify({ type: 'text', text: 'Streamed' }) }],
    });
    const { result, unmount } = renderHook(() => useSession(SID, { fetchSession }));
    await act(async () => vi.advanceTimersByTimeAsync(1_000));
    expect(result.current.refreshError).toBeNull();
    expect(textOf(result.current.parts)).toBe('Streamed ahead');
    unmount();
  });

  it.each([new APIError('not found', 404), new APIError('forbidden', 403), new AuthError()])('does not automatically retry permanent read failures: %s', async (error) => {
    vi.useFakeTimers();
    const fetchSession = vi.fn().mockRejectedValue(error);
    const { unmount } = renderHook(() => useSession(SID, { fetchSession }));
    await act(async () => vi.advanceTimersByTimeAsync(15_000));
    expect(fetchSession).toHaveBeenCalledTimes(1);
    unmount();
  });

  it('keeps an explicit reload authoritative when its first read fails', async () => {
    const { result, fetchSession, unmount } = await setup();
    act(() => result.current.hydrateHistory(
      [{ id: 'removed', sessionId: SID, timeCreated: 1, data: { role: 'user' } }], [], ['removed'],
    ));
    fetchSession.mockRejectedValueOnce(new Error('offline'));
    await act(async () => result.current.reload());
    expect(result.current.messages.map((m) => m.id)).toContain('removed');
    await act(async () => vi.advanceTimersByTimeAsync(1_000));
    expect(result.current.messages).toEqual([]);
    unmount();
  });

  it('bumps the changes tick for a dirty signal without refetching the transcript', async () => {
    const { result, fetchSession, sse, unmount } = await setup();
    const before = result.current.changesDirtyTick;
    act(() => sse.emitOce({ type: 'changes.dirty', reason: 'edit' }));
    await act(async () => vi.advanceTimersByTime(1000));
    expect(result.current.changesDirtyTick).toBe(before + 1);
    expect(fetchSession).toHaveBeenCalledTimes(1);
    unmount();
  });

  it('reconciles once when an idle edge is never followed by a turn end', async () => {
    const { fetchSession, sse, unmount } = await setup();
    act(() => sse.emitOce(idleEdge));
    await act(async () => vi.advanceTimersByTime(SETTLE_RECONCILE_MS - 1));
    expect(fetchSession).toHaveBeenCalledTimes(1);
    await act(async () => vi.advanceTimersByTime(1));
    expect(fetchSession).toHaveBeenCalledTimes(2);
    unmount();
  });

  it.each([
    [{ type: 'history.rewritten', reason: 'compaction' }, 2],
    [{ type: 'stream.reset', reason: 'source-restarted' }, 2],
    [{ type: 'stream.reset', reason: 'slow-consumer' }, 1],
  ] as const)('reconciles for %j as the design requires', async (event, fetches) => {
    const { fetchSession, sse, unmount } = await setup();
    await act(async () => sse.emitOce(event as OceEvent));
    expect(fetchSession).toHaveBeenCalledTimes(fetches);
    unmount();
  });

  it('reconciles a part the stream could not anchor after a grace period', async () => {
    const { result, fetchSession, sse, frame, unmount } = await setup();
    act(() => sse.emitOce(partUpserted({ id: 'p', messageId: 'm', data: { type: 'text', text: 'ab' } }, SID)));
    act(() => sse.emitOce(delta(5, 'gap')));
    frame();
    expect(textOf(result.current.parts)).toBe('ab');
    expect(result.current._stale?.has('p')).toBe(true);
    await act(async () => vi.advanceTimersByTime(STALE_RECONCILE_MS));
    expect(fetchSession).toHaveBeenCalledTimes(2);
    expect(result.current._stale?.size ?? 0).toBe(0);
    unmount();
  });

  it('keeps queued deltas in the outgoing cache and cancels delayed work on navigation', async () => {
    const { result, fetchSession, sse, rerender, unmount } = await setup();
    act(() => sse.emitOce(delta(0, 'keep')));
    act(() => sse.emitOce(idleEdge));
    act(() => sse.emitOce(delta(4, '!')));
    await act(async () => rerender({ id: 'other' }));
    expect(textOf(useApiStore.getState().getCachedSession(SID)!.parts)).toBe('keep!');
    await act(async () => vi.advanceTimersByTime(SETTLE_RECONCILE_MS));
    expect(fetchSession).toHaveBeenCalledTimes(2);
    expect(result.current.sessionId).toBe('other');
    expect(result.current.parts).toEqual([]);
    unmount();
  });

  it('routes queue changes to the queue listeners', async () => {
    const { sse, unmount } = await setup();
    const seen: unknown[] = [];
    const stop = onQueueUpdated((sid, messages) => seen.push([sid, messages]));
    const queued = [{ id: 'q1', text: 'later' }] as never;
    act(() => sse.emitOce({ type: 'queue.changed', messages: queued }));
    expect(seen).toEqual([[SID, queued]]);
    stop();
    unmount();
  });

  it('preserves snapshot/delta ordering and flushes before applying a REST snapshot', async () => {
    const { result, sse, frame, fetchSession, unmount } = await setup();
    act(() => sse.emitOce(partUpserted({ id: 'p', messageId: 'm', data: { type: 'text', text: 'a' } }, SID)));
    act(() => sse.emitOce(delta(1, 'b')));
    act(() => sse.emitOce(partUpserted({ id: 'p', messageId: 'm', data: { type: 'text', text: 'ab' } }, SID)));
    frame();
    expect(textOf(result.current.parts)).toBe('ab');

    let resolve!: (detail: SessionDetail) => void;
    fetchSession.mockImplementationOnce(() => new Promise((done) => { resolve = done; }));
    act(() => sse.emitOce(turnEnded()));
    act(() => sse.emitOce(delta(2, 'c')));
    await act(async () => resolve(makeDetail({
      parts: [{ id: 'p', messageId: 'm', sessionId: SID, data: { type: 'text', text: 'abc' } }],
    })));
    frame();
    expect(textOf(result.current.parts)).toBe('abc');
    unmount();
  });

  it('ignores turn ends addressed to another session', async () => {
    const { fetchSession, sse, unmount } = await setup();
    await act(async () => sse.emitOce(turnEnded(), { sessionId: 'child' }));
    expect(fetchSession).toHaveBeenCalledTimes(1);
    unmount();
  });

  it('loads a turn completed between the initial REST snapshot and first hello', async () => {
    const { result, fetchSession, sse, unmount } = await setup();
    expect(result.current.messages.some((m) => m.id === 'between')).toBe(false);
    fetchSession.mockResolvedValueOnce(makeDetail({ messages: [{ id: 'between', sessionId: SID,
      timeCreated: 123, data: { role: 'assistant', finish: 'stop' } }], parts: [] }));
    await act(async () => { sse.open(); sse.emitOce(hello(false)); });
    expect(result.current.messages.map((m) => m.id)).toEqual(['between']);
    unmount();
  });

  it('keeps the final response when turn end overtakes reconnect recovery before history catches up', async () => {
    const { result, fetchSession, sse, unmount } = await setup();
    let finishRecovery!: (detail: SessionDetail) => void;
    fetchSession.mockImplementationOnce(() => new Promise<SessionDetail>((resolve) => { finishRecovery = resolve; }));
    act(() => sse.emitOce(hello(false)));
    act(() => {
      sse.emitOce({ type: 'message.upserted', message: { id: 'final', sessionId: SID, timeCreated: 3, data: { role: 'assistant' } } });
      sse.emitOce(partUpserted({ id: 'final-part', messageId: 'final', data: { type: 'text', text: 'Final response' } }, SID, true));
      sse.emitOce(idleEdge);
    });
    expect(result.current.messages.map((m) => m.id)).toContain('final');
    await act(async () => sse.emitOce(turnEnded()));
    await act(async () => finishRecovery(makeDetail()));
    expect(result.current.messages.map((m) => m.id)).toContain('final');
    expect(result.current.parts.find((p) => p.id === 'final-part')?.data).toEqual({ type: 'text', text: 'Final response' });
    expect(result.current.refreshError).toBeNull();
    unmount();
  });

  it('shows the ending a turn-end read composes over history that has not stored it', async () => {
    const { result, sse, fetchSession, unmount } = await setup();
    const reply = (data: Record<string, unknown>) => ({ id: 'reply', sessionId: SID, timeCreated: 3, data: { role: 'assistant', ...data } }) as SessionDetail['messages'][number];
    const final = { finish: 'stop', cost: 0.5, tokens: { input: 10, output: 20 }, time: { created: 3, completed: 9 } };
    // The owner overlays the streamed ending on the lagging stored reply.
    fetchSession.mockResolvedValue(makeDetail({ messages: [reply(final)], stream: { cursor: 'e1:3' } }));
    act(() => {
      sse.emitOce(busy, { epoch: 'e1', seq: 1 });
      sse.emitOce({ type: 'message.upserted', message: reply(final) }, { epoch: 'e1', seq: 2 });
    });
    await act(async () => { sse.emitOce(idleEdge, { epoch: 'e1', seq: 3 }); sse.emitOce(turnEnded(), { epoch: 'e1', seq: 4 }); });
    expect(fetchSession).toHaveBeenCalledTimes(2);
    expect(result.current.messages.find((m) => m.id === 'reply')?.data).toMatchObject(final);
    unmount();
  });

  describe('composed reads and their stream cursor', () => {
    const msg = (data: Record<string, unknown>) => ({ id: 'm', sessionId: SID, timeCreated: 2, data: { role: 'assistant', ...data } }) as SessionDetail['messages'][number];
    const composed = (cursor: string) => makeDetail({
      messages: [msg({ cost: 5 })],
      parts: [{ id: 'p', messageId: 'm', sessionId: SID, data: JSON.stringify({ type: 'text', text: 'Hello' }) }],
      stream: { cursor },
    });

    it('recovers from a read and replays only the events after its cursor', async () => {
      const { result, sse, fetchSession, unmount } = await setup();
      let finish!: (d: SessionDetail) => void;
      fetchSession.mockImplementationOnce(() => new Promise<SessionDetail>((resolve) => { finish = resolve; }));
      act(() => sse.emitOce(hello(false), { epoch: 'e1', seq: 1 }));
      act(() => {
        // Covered by the read, which also holds history's metadata.
        sse.emitOce({ type: 'message.upserted', message: msg({}) }, { epoch: 'e1', seq: 2 });
        sse.emitOce(partUpserted({ id: 'p', messageId: 'm', data: { type: 'text', text: 'Hello' } }, SID), { epoch: 'e1', seq: 3 });
        // Newer than the read.
        sse.emitOce(delta(5, ' world'), { epoch: 'e1', seq: 4 });
      });
      await act(async () => finish(composed('e1:3')));
      expect(result.current.messages[0].data.cost).toBe(5);
      expect(textOf(result.current.parts)).toBe('Hello world');
      unmount();
    });

    it('lets events after a reconcile read win over it', async () => {
      const { result, sse, fetchSession, unmount } = await setup();
      let finish!: (d: SessionDetail) => void;
      fetchSession.mockImplementationOnce(() => new Promise<SessionDetail>((resolve) => { finish = resolve; }));
      await act(async () => sse.emitOce(turnEnded(), { epoch: 'e1', seq: 1 }));
      act(() => {
        sse.emitOce({ type: 'message.upserted', message: msg({ cost: 5 }) }, { epoch: 'e1', seq: 2 });
        sse.emitOce({ type: 'message.upserted', message: msg({ cost: 5, time: { created: 2, completed: 9 } }) }, { epoch: 'e1', seq: 3 });
      });
      await act(async () => finish(composed('e1:2')));
      expect(result.current.messages[0].data.time?.completed).toBe(9);
      expect(textOf(result.current.parts)).toBe('Hello');
      unmount();
    });

    it('rereads stored history when it commits while settled, not during a turn', async () => {
      const { result, sse, fetchSession, unmount } = await setup();
      const committed: OceEvent = { type: 'history.committed', revision: 3 };
      act(() => { sse.emitOce(busy); sse.emitOce(committed); });
      await act(async () => vi.advanceTimersByTimeAsync(COMMIT_READ_DELAY_MS));
      expect(fetchSession).toHaveBeenCalledTimes(1);
      fetchSession.mockResolvedValue(composed('e9:1'));
      act(() => { sse.emitOce({ type: 'session.status', status: 'done' }); sse.emitOce(committed); sse.emitOce(committed); });
      await act(async () => vi.advanceTimersByTimeAsync(COMMIT_READ_DELAY_MS));
      expect(fetchSession).toHaveBeenCalledTimes(2);
      // Content the stream never delivered arrives from history.
      expect(textOf(result.current.parts)).toBe('Hello');
      unmount();
    });
  });

  it.each(['rewrite', 'cold reconnect'])('%s removes missed deletions but keeps events received after the request fence', async (trigger) => {
    const { result, fetchSession, sse, unmount } = await setup();
    await act(async () => { sse.open(); sse.emitOce(hello(false)); sse.emitOce(partUpserted({ id: 'p', messageId: 'm', data: { type: 'text', text: 'removed' } }, SID)); });
    act(() => sse.emitOce({ type: 'session.status', status: 'busy' }));
    expect(result.current.parts.some((p) => p.id === 'p')).toBe(true);
    let finish!: (d: SessionDetail) => void;
    fetchSession.mockImplementationOnce(() => new Promise<SessionDetail>((resolve) => { finish = resolve; }));
    await act(async () => {
      if (trigger === 'rewrite') sse.emitOce({ type: 'history.rewritten', reason: 'revert' });
      else { sse.error(); result.current.retryNow(); FakeEventSource.latest()!.open(); FakeEventSource.latest()!.emitOce(hello(false)); }
    });
    const active = FakeEventSource.latest()!;
    act(() => { active.emitOce(partUpserted({ id: 'new', messageId: 'new-m', data: { type: 'text', text: 'new turn' } }, SID)); active.emitOce({ type: 'session.status', status: 'busy' }); });
    await act(async () => finish(makeDetail({ messages: [], parts: [] })));
    expect(result.current.parts.some((p) => p.id === 'p')).toBe(false);
    expect(result.current.parts.some((p) => p.id === 'new')).toBe(true);
    expect(result.current.session?.status).toBe('busy');
    unmount();
  });

  it('shows upstream failures even when EventSource remains open', async () => {
    const { result, sse, unmount } = await setup();
    act(() => { sse.open(); sse.emitOce({ type: 'stream.error', code: 'owner-offline', message: 'Disconnected owner', retryable: true }); });
    expect(result.current.status).toBe('reconnecting');
    expect(result.current.sseReconnecting).toBe(true);
    act(() => sse.emitOce(hello(false)));
    expect(result.current.status).toBe('live');
    expect(result.current.sseReconnecting).toBe(false);
    unmount();
  });

  it('flushes on disconnect and preserves the unmount cache without delayed callbacks', async () => {
    const { result, fetchSession, sse, frame, unmount } = await setup();
    act(() => sse.emitOce(delta(0, 'a')));
    act(() => sse.error());
    expect(textOf(result.current.parts)).toBe('a');
    // A reconnect can still be scheduled when the user leaves.
    unmount();
    act(() => sse.emitOce(delta(1, 'late')));
    frame();
    await act(async () => vi.advanceTimersByTime(1000));
    expect(textOf(useApiStore.getState().getCachedSession(SID)!.parts)).toBe('a');
    expect(fetchSession).toHaveBeenCalledTimes(1);
    expect(FakeEventSource.instances).toHaveLength(1);
  });

  it('batches the debug ring and coalesces resource dirtiness', async () => {
    const { result, sse, frame, unmount } = await setup(true);
    act(() => {
      sse.emitNamed('oce', ' ');
      sse.emitNamed('oce', '{bad json');
      for (let i = 0; i < 60; i++) sse.emitOce(delta(i, 'x'));
      sse.emitOce({ type: 'changes.dirty', reason: 'edit' });
      sse.emitOce({ type: 'changes.dirty', reason: 'commit' });
    });
    frame();
    expect(result.current.sseDebugEvents).toHaveLength(50);
    expect(result.current.changesDirtyTick).toBe(1);
    expect(textOf(result.current.parts)).toBe('x'.repeat(60));
    unmount();
  });
});

describe('useSession — initial load', () => {

  it('retries a failed refresh without discarding live content or prompts', async () => {
    useApiStore.getState().setCachedSession(SID, makeDetail());
    const fetchSession = vi.fn()
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue(makeDetail()); // older snapshot: lacks the streamed part
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(result.current.refreshError).toBe('offline'));

    const sse = FakeEventSource.latest()!;
    act(() => sse.emitOce(textDelta('p', 0, 'live')));
    act(() => sse.emitOce({ type: 'prompt.asked', prompt: {
      id: 'q1', kind: 'question', sessionId: SID, askedAt: 1,
      question: { questions: [{ question: 'ok?', header: 'h', options: [] }] },
    } }));
    await waitFor(() => expect(result.current.parts.some((p) => p.id === 'p')).toBe(true));
    expect(result.current.pendingQuestion).not.toBeNull();

    await act(async () => { await result.current.refresh(); });
    expect(result.current.refreshError).toBeNull();
    expect(result.current.parts.some((p) => p.id === 'p')).toBe(true);
    expect(result.current.pendingQuestion).not.toBeNull();
  });

  it('keeps a remote session on its owner when prefetches evict its cache entry', async () => {
    const remote = makeDetail({ session: { ...makeDetail().session, platform: 'r-m2:opencode' } });
    useApiStore.getState().setCachedSession(SID, remote);
    const fetchSession = vi.fn().mockResolvedValue(remote);
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(result.current.refreshing).toBe(false));
    const sse = FakeEventSource.latest()!;
    expect(sse.url).toContain('platform=r-m2');
    act(() => sse.emitOce(textDelta('p', 0, 'live')));
    await waitFor(() => expect(result.current.parts.some((p) => p.id === 'p')).toBe(true));

    // Ten hover prefetches push the active entry out of the LRU.
    for (let i = 0; i < 10; i++) useApiStore.getState().setCachedSession(`other-${i}`, makeDetail());
    expect(useApiStore.getState().getCachedSession(SID)).toBeNull();
    act(() => sse.emitOce(textDelta('p', 4, '!')));

    const text = () => {
      const data = result.current.parts.find((p) => p.id === 'p')?.data;
      return (typeof data === 'string' ? JSON.parse(data) : data)?.text;
    };
    await waitFor(() => expect(text()).toBe('live!'));
    await act(async () => {});
    expect(text()).toBe('live!');
    expect(FakeEventSource.latest()).toBe(sse);
    expect(sse.closed).toBe(false);
    expect(fetchSession).toHaveBeenCalledTimes(1);
    expect(fetchSession).toHaveBeenLastCalledWith(SID, expect.any(Number), 0, expect.anything(), 'r-m2:opencode', false);
  });

  it('caches only the newest page of a long view', async () => {
    const messages = Array.from({ length: 5 }, (_, i) => ({ id: `m${i}`, sessionId: SID, timeCreated: i, data: { role: 'user' as const } }));
    const parts = messages.map((m) => ({ id: `${m.id}-p`, messageId: m.id, sessionId: SID, data: { type: 'text', text: m.id } }));
    useApiStore.getState().setCachedSession(SID, makeDetail());
    const { result, unmount } = renderHook(() => useSession(SID, {
      fetchSession: vi.fn().mockResolvedValue(makeDetail({ messages, parts, totalMessages: 5 })),
      pageSize: 2,
    }));
    await waitFor(() => expect(result.current.messages).toHaveLength(5));
    unmount();
    const cached = useApiStore.getState().getCachedSession(SID)!;
    expect(cached.messages.map((m) => m.id)).toEqual(['m3', 'm4']);
    expect(cached.parts.map((p) => p.messageId)).toEqual(['m3', 'm4']);
    expect(cached.totalMessages).toBe(5);
  });

  it('keeps live messages when fetched jump history is hydrated', async () => {
    const kept = { id: 'kept', sessionId: SID, timeCreated: 1_000, data: { role: 'assistant' as const } };
    const live = { id: 'live', sessionId: SID, timeCreated: 2_000, data: { role: 'assistant' as const } };
    const livePart = { id: 'live-part', messageId: 'live', sessionId: SID, data: { type: 'text', text: 'live result' } };
    const detail = makeDetail({ messages: [kept, live], parts: [livePart] });
    const { result } = renderHook(() => useSession(SID, { fetchSession: vi.fn().mockResolvedValue(detail) }));
    await waitFor(() => expect(result.current.session?.id).toBe(SID));

    act(() => result.current.hydrateHistory(
      [{ ...kept, data: { role: 'assistant', finish: 'stale' } }, { id: 'middle', sessionId: SID, timeCreated: 1_500, data: { role: 'user' } }, { ...live, data: { role: 'assistant', finish: 'stale' } }],
      [{ id: 'old-part', messageId: 'old', sessionId: SID, data: { type: 'text', text: 'old' } }, { ...livePart, data: { type: 'text', text: 'stale' } }],
      [kept.id, 'middle', live.id],
    ));

    expect(result.current.messages.map((message) => message.id)).toEqual(['kept', 'middle', 'live']);
    expect(result.current.messages[0].data).not.toHaveProperty('finish');
    expect(result.current.messages[2].data).not.toHaveProperty('finish');
    expect(result.current.parts.find((part) => part.id === 'live-part')?.data).toEqual(livePart.data);
  });

  it('retains a protected jump target when hydrated history exceeds the memory limit', async () => {
    const detail = makeDetail({ messages: [{ id: 'latest', sessionId: SID, timeCreated: 300, data: { role: 'assistant' } }] });
    const { result } = renderHook(() => useSession(SID, {
      fetchSession: vi.fn().mockResolvedValue(detail),
      maxMessages: 200,
      trimTo: 150,
      protectedMessageId: 'oldest',
    }));
    await waitFor(() => expect(result.current.session?.id).toBe(SID));
    const history = Array.from({ length: 201 }, (_, index) => ({
      id: index === 0 ? 'oldest' : `m-${index}`,
      sessionId: SID,
      timeCreated: index,
      data: { role: 'assistant' as const },
    }));

    act(() => result.current.hydrateHistory(history, [], history.map((m) => m.id)));

    await waitFor(() => expect(result.current.messages).toHaveLength(150));
    expect(result.current.messages.some((message) => message.id === 'oldest')).toBe(true);
  });

  it.each(['failure', 'm-45'])('restores %s on a notice-led page and can still load earlier messages', async (saved) => {
    const rows = Array.from({ length: 120 }, (_, i) => ({
      id: `m-${i}`, sessionId: SID, timeCreated: i, data: { role: 'assistant' as const },
    }));
    const fetchSession = vi.fn(async (_id: string, limit: number, offset: number) => {
      const end = rows.length - offset;
      const detail = makeDetail({ totalMessages: rows.length, messages: rows.slice(Math.max(0, end - limit), end) });
      const anchor = detail.messages.findIndex(m => m.id === 'm-30');
      if (anchor >= 0) {
        detail.messages.splice(anchor, 0, { id: 'failure', sessionId: SID, timeCreated: 29, data: { role: 'notice' } });
        detail.parts.push({ id: 'failure-part', messageId: 'failure', sessionId: SID, data: { type: 'text', text: 'failed' } });
      }
      return detail;
    });
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(result.current.historyReady).toBe(true));
    await act(async () => { expect(await result.current.seekReadingPosition(saved, new AbortController().signal)).toBe('found'); });
    expect(result.current.messages[0].id).toBe('failure');
    await act(async () => { await result.current.loadMore(); });
    expect(result.current.messages.slice(29, 32).map(m => m.id)).toEqual(['m-29', 'failure', 'm-30']);
    expect(result.current.parts.filter(p => p.messageId === 'failure')).toHaveLength(1);
    expect(fetchSession.mock.calls.at(-1)?.[2]).toBe(89);
  });

  it('restores a newly persisted notice between already loaded native messages', async () => {
    let persisted = false;
    const fetchSession = async () => {
      const detail = makeDetail({ totalMessages: 2, messages: [1, 3].map(i => ({
        id: `m-${i}`, sessionId: SID, timeCreated: i, data: { role: 'assistant' as const },
      })) });
      detail.parts.push({ id: 'reply', messageId: 'm-3', sessionId: SID, data: { type: 'text', text: 'answer' } });
      if (persisted) {
        detail.messages.splice(1, 0, { id: 'failure', sessionId: SID, timeCreated: 2, data: { role: 'notice' } });
        detail.parts.push({ id: 'failure-part', messageId: 'failure', sessionId: SID, data: { type: 'text', text: 'failed' } });
      }
      return detail;
    };
    const { result } = renderHook(() => {
      const view = useSession(SID, { fetchSession });
      const bookmarks = useMessageBookmarks({ id: SID, session: view.session, messages: view.messages, parts: view.parts, recentSessions: [] });
      return { ...view, ...bookmarks };
    });
    await waitFor(() => expect(result.current.historyReady).toBe(true));
    act(() => result.current.handleToggleMessageBookmark('m-3'));
    persisted = true;
    await act(async () => { expect(await result.current.seekReadingPosition('failure', new AbortController().signal)).toBe('found'); });
    expect(result.current.messages.map(m => m.id)).toEqual(['m-1', 'failure', 'm-3']);
    expect(result.current.parts.map(p => p.id)).toEqual(['reply', 'failure-part']);
    expect([...result.current.bookmarkedMessageIds]).toEqual(['m-3']);
    act(() => result.current.handleToggleMessageBookmark('m-3'));
    expect(result.current.bookmarkedMessageIds.size).toBe(0);
    expect(result.current.totalMessages).toBe(2);
  });

  it('keeps a trailing failure next to its native anchor when filling the reading gap', async () => {
    const rows = Array.from({ length: 120 }, (_, i) => ({
      id: `m-${i}`, sessionId: SID, timeCreated: i, data: { role: 'assistant' as const },
    }));
    const fetchSession = async (_id: string, limit: number, offset: number) => {
      const end = rows.length - offset;
      const detail = makeDetail({ totalMessages: rows.length, messages: rows.slice(Math.max(0, end - limit), end) });
      const anchor = detail.messages.findIndex(m => m.id === 'm-59');
      if (anchor >= 0) detail.messages.splice(anchor + 1, 0, { id: 'failure', sessionId: SID, timeCreated: 59, data: { role: 'notice' } });
      return detail;
    };
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(result.current.historyReady).toBe(true));
    await act(async () => { expect(await result.current.seekReadingPosition('m-45', new AbortController().signal)).toBe('found'); });
    await act(async () => { await result.current.loadReadingGap?.(); });
    expect(result.current.messages.slice(29, 32).map(m => m.id)).toEqual(['m-59', 'failure', 'm-60']);
  });

  it('knows which times are missing around parts loaded by time', async () => {
    const rows = Array.from({ length: 330 }, (_, i) => ({ id: `m-${i}`, sessionId: SID, timeCreated: 1_000 + i * 10, data: { role: 'assistant' as const } }));
    const fetchSession = vi.fn(async (_id: string, limit: number, offset: number) => {
      const end = rows.length - offset;
      return makeDetail({ totalMessages: rows.length, messages: rows.slice(Math.max(0, end - limit), end) });
    });
    const { result } = renderHook(() => useSession(SID, { fetchSession, maxMessages: 240, trimTo: 150 }));
    await waitFor(() => expect(result.current.historyReady).toBe(true));
    const seek = (at: number) => act(async () => { expect(await result.current.seekReadingPosition({ at }, new AbortController().signal)).toBe('found'); });
    const loaded = () => result.current.messages.map(m => Number(m.id.slice(2)));
    const range = (from: number) => Array.from({ length: 30 }, (_, i) => from + i);
    const hidden = (at: number) => inUnloadedHistory(at, result.current.oldestStoredAt, result.current.historyGap);

    await seek(1_000 + 65 * 10);
    expect(loaded()).toEqual([...range(60), ...range(300)]);
    expect([hidden(1_599), hidden(1_600), hidden(1_899), hidden(1_900), hidden(3_999), hidden(4_000)]).toEqual([true, false, false, true, true, false]);
    // Between two parts: that page takes the place of the older one, in order.
    await seek(1_000 + 155 * 10);
    expect(loaded()).toEqual([...range(150), ...range(300)]);
    expect([hidden(1_650), hidden(2_550), hidden(2_800)]).toEqual([true, false, true]);
    // Right after a page's last message is still next to it.
    await seek(1_000 + 89 * 10 + 5);
    expect(loaded()).toEqual([...range(60), ...range(300)]);
    expect(hidden(1_895)).toBe(false);
    // Before the very first message: the start is loaded, although a gap follows.
    await seek(5);
    expect(loaded()).toEqual([...range(0), ...range(300)]);
    expect(result.current.oldestStoredAt).toBeUndefined();
    expect([hidden(5), hidden(1_295), hidden(1_300)]).toEqual([false, false, true]);
    // Loading on from there moves the edge and never closes the gap early.
    await act(async () => { await result.current.loadReadingGap?.(); });
    expect(loaded()).toEqual([...range(0), ...range(30), ...range(300)]);
    expect(result.current.oldestStoredAt).toBeUndefined();
    expect([hidden(1_590), hidden(1_595), hidden(1_600)]).toEqual([false, false, true]);
    for (let page = 0; page < 10 && result.current.loadReadingGap; page++) await act(async () => { await result.current.loadReadingGap?.(); });
    // 240 messages were missing: eight more pages, and the last one knows that nothing is left.
    expect(result.current.historyGap).toBeUndefined();
    const [first] = loaded();
    expect(loaded()).toEqual(Array.from({ length: 330 - first }, (_, i) => first + i));
  });

  it('loads one bounded window for a deep reading anchor and continues paging from there', async () => {
    let messages = Array.from({ length: 330 }, (_, index) => ({
      id: `m-${index}`, sessionId: SID, timeCreated: index, data: { role: 'assistant' as const },
    }));
    const fetchSession = vi.fn(async (_id: string, limit: number, offset: number) => {
      const end = messages.length - offset;
      return makeDetail({ totalMessages: messages.length, messages: messages.slice(Math.max(0, end - limit), end) });
    });
    const { result } = renderHook(() => useSession(SID, { fetchSession, maxMessages: 240, trimTo: 150 }));
    await waitFor(() => expect(result.current.historyReady).toBe(true));
    await act(async () => {
      expect(await result.current.seekReadingPosition('m-132', new AbortController().signal)).toBe('found');
    });
    expect(result.current.messages).toHaveLength(60);
    expect(result.current.messages.map(message => message.id)).toContain('m-132');
    expect(result.current.messages.at(-1)?.id).toBe('m-329');
    fetchSession.mockClear();
    await act(async () => { await result.current.loadReadingGap?.(); });
    expect(result.current.messages.map(message => message.id)).toContain('m-150');
    expect(fetchSession).toHaveBeenCalledTimes(1);
    fetchSession.mockClear();
    for (const oldest of ['m-90', 'm-60', 'm-30']) {
      await act(async () => { await result.current.loadMore(); });
      expect(result.current.messages[0]?.id).toBe(oldest);
    }
    expect(fetchSession.mock.calls.map(([, limit, offset]) => [limit, offset])).toEqual([[31, 209], [31, 239], [31, 269]]);
    fetchSession.mockClear();
    messages = [...messages, ...Array.from({ length: 30 }, (_, i) => ({ id: `m-${330+i}`, sessionId: SID, timeCreated: 330+i, data: { role: 'assistant' as const } }))];
    await act(async () => { await result.current.loadMore(); });
    expect(fetchSession.mock.calls[0]?.[2]).toBe(299);
    expect(fetchSession.mock.calls.at(-1)?.[2]).toBe(329);
    expect(result.current.messages[0]?.id).toBe('m-0');
  });

  it('restarts reading seeks when a non-resumed stream replaces their history', async () => {
    const messages = Array.from({ length: 60 }, (_, index) => ({
      id: `m-${index}`, sessionId: SID, timeCreated: index, data: { role: 'assistant' as const },
    }));
    const older = makeDetail({ totalMessages: 60, messages: messages.slice(0, 30) });
    const newest = makeDetail({ totalMessages: 60, messages: messages.slice(30) });
    let finishOlder: ((detail: SessionDetail) => void) | undefined;
    let holdOlder = false;
    const fetchSession = vi.fn(async (_id: string, _limit: number, offset: number) => {
      if (offset > 0 && holdOlder) return new Promise<SessionDetail>(resolve => { finishOlder = resolve; });
      return offset > 0 ? older : newest;
    });
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(result.current.historyReady).toBe(true));
    const seek = result.current.seekReadingPosition;
    const signal = new AbortController().signal;
    await act(async () => { expect(await seek('m-12', signal)).toBe('found'); });
    expect(result.current.messages[0]?.id).toBe('m-0');

    holdOlder = true;
    const inFlight = seek('m-12', signal);
    await waitFor(() => expect(finishOlder).toBeDefined());
    await act(async () => FakeEventSource.latest()!.emitOce(hello(false), { epoch: 'replaced', seq: 1 }));
    expect(result.current.messages[0]?.id).toBe('m-30');
    await act(async () => {
      finishOlder!(older);
      expect(await inFlight).toBe('aborted');
    });
    expect(result.current.messages[0]?.id).toBe('m-30');
    expect(result.current.seekReadingPosition).not.toBe(seek);
    holdOlder = false;
    await act(async () => { expect(await result.current.seekReadingPosition('m-12', signal)).toBe('found'); });
    expect(result.current.messages[0]?.id).toBe('m-0');
  });

  it('skips when id is undefined', () => {
    const fetchSession = vi.fn();
    const { result } = renderHook(() => useSession(undefined, { fetchSession }));
    expect(fetchSession).not.toHaveBeenCalled();
    expect(result.current.status).toBe('loading');
  });

  it.each([
    ['error', 'error', 'connection refused'],
    ['busy', 'rate_limit', "This request would exceed your account's rate limit. Please try again later."],
  ] as const)('adds %s session %s notices to the message history', async (status, kind, message) => {
    const detail = makeDetail({
      session: {
        ...makeDetail().session,
        status,
        notice: { kind, message, retryAt: 0, attempt: 0 },
      },
    });
    const fetchSession = vi.fn().mockResolvedValue(detail);

    const { result } = renderHook(() => useSession(SID, { fetchSession }));

    await waitFor(() => {
      expect(result.current.messages.some((m) => m.id === `ocman-session-notice-${SID}`)).toBe(true);
    });
    expect(result.current.parts.find((p) => p.messageId === `ocman-session-notice-${SID}`)?.data).toEqual({
      type: 'text',
      text: message,
    });
  });
});

describe('useSession — conversation stream dispatch', () => {
  async function connected() {
    const fetchSession = vi.fn().mockResolvedValue(makeDetail());
    const hook = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(hook.result.current.session?.id).toBe(SID));
    const sse = FakeEventSource.latest()!;
    act(() => { sse.open(); sse.emitOce(hello()); });
    return { ...hook, sse, fetchSession };
  }

  it('ignores legacy channels on the conversation stream', async () => {
    const { result, sse } = await connected();
    act(() => {
      sse.emitMessage({ type: 'message.part.delta', properties: { partID: 'p', messageID: 'm', sessionID: SID, field: 'text', delta: 'x' } });
      sse.emitNamed('message.part.delta', { properties: { partID: 'p', messageID: 'm', sessionID: SID, field: 'text', delta: 'x' } });
    });
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 60)); });
    expect(result.current.parts).toEqual([]);
  });

  it('opens the conversation stream against the correct URL', async () => {
    const fetchSession = vi.fn().mockResolvedValue(makeDetail());
    renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(FakeEventSource.latest()).toBeDefined());
    expect(FakeEventSource.latest()!.url).toBe(`/api/session/${SID}/stream`);
  });

});

describe('useSession — session.idle refetch', () => {
  it.each(['reload', 'back_forward'])('preserves an archive on a browser %s but allows later navigation to reopen', async (type) => {
    Object.defineProperty(performance, 'getEntriesByType', { configurable: true, value: vi.fn(() => [{ type, name: `http://localhost/session/${SID}` }]) });
    const fetchSession = vi.fn().mockResolvedValue(makeDetail());
    const { rerender, unmount } = renderHook(({ id }) => useSession(id, { fetchSession }), { initialProps: { id: SID } });
    await waitFor(() => expect(fetchSession).toHaveBeenCalledOnce());
    expect(fetchSession.mock.calls[0][5]).toBe(true);
    await act(async () => rerender({ id: 'other-session' }));
    expect(fetchSession.mock.calls.at(-1)?.[5]).toBe(false);
    await act(async () => rerender({ id: 'new' }));
    await act(async () => rerender({ id: 'other-session' }));
    expect(fetchSession.mock.calls.at(-1)?.[5]).toBe(false);
    unmount();
    Reflect.deleteProperty(performance, 'getEntriesByType');
  });

  it('keeps a session archived elsewhere when an existing tab refreshes or reconnects', async () => {
    vi.useFakeTimers();
    const requests: URL[] = [];
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = new URL(String(input), 'http://localhost');
      requests.push(url);
      const detail = makeDetail();
      detail.session.id = url.pathname.split('/').pop()!;
      return new Response(JSON.stringify(detail), { headers: { 'Content-Type': 'application/json' } });
    });
    const { result, rerender, unmount } = renderHook(({ id }) => useSession(id, { reconnectDelay: () => 10 }), {
      initialProps: { id: SID },
    });
    await act(async () => {});
    expect(requests).toHaveLength(1);
    expect(requests[0].searchParams.has('peek')).toBe(false);
    const sse = FakeEventSource.latest()!;
    act(() => sse.open());

    // Another client archives the session. This tab has no navigation event.
    act(() => sse.error());
    await act(async () => vi.advanceTimersByTimeAsync(10));
    await act(async () => { FakeEventSource.latest()!.open(); FakeEventSource.latest()!.emitOce(hello(false)); });
    expect(requests).toHaveLength(2);
    expect(requests[1].searchParams.get('peek')).toBe('1');
    await act(async () => FakeEventSource.latest()!.emitOce({ type: 'turn.ended', outcome: 'done', endedAt: 1 }));
    await act(async () => result.current.reload());
    await act(async () => result.current.loadMore());
    expect(requests).toHaveLength(5);
    expect(requests.slice(1).every((url) => url.searchParams.get('peek') === '1')).toBe(true);

    await act(async () => rerender({ id: 'other-session' }));
    expect(requests).toHaveLength(6);
    expect(requests[5].searchParams.has('peek')).toBe(false);
    unmount();
  });

});

describe('useSession — session change', () => {
  it('tears down the old EventSource and opens a fresh one on id change', async () => {
    const fetchSession = vi.fn()
      .mockResolvedValueOnce(makeDetail({ session: { ...makeDetail().session, id: 'sess-a' } }))
      .mockResolvedValueOnce(makeDetail({ session: { ...makeDetail().session, id: 'sess-b' } }));
    const { result, rerender } = renderHook(({ id }) => useSession(id, { fetchSession }), {
      initialProps: { id: 'sess-a' as string | undefined },
    });
    await waitFor(() => {
      expect(result.current.session?.id).toBe('sess-a');
    });
    const firstSse = FakeEventSource.latest()!;

    rerender({ id: 'sess-b' });

    await waitFor(() => {
      expect(result.current.session?.id).toBe('sess-b');
    });
    // The previous EventSource was closed on session change.
    expect(firstSse.closed).toBe(true);
    // And a fresh one was created for sess-b.
    expect(FakeEventSource.instances.length).toBe(2);
    expect(FakeEventSource.latest()!.url).toContain('sess-b');
  });
});

describe('useSession — loadMore', () => {
  function msg(id: string, sessionId: string) {
    return { id, sessionId, timeCreated: 1_000, data: { role: 'user' as const } };
  }


  it('updates busy status without dropping the older page on a follow-up refresh', async () => {
    const head = makeDetail({ messages: [msg('m2', SID)], totalMessages: 2 });
    const fetchSession = vi.fn().mockResolvedValueOnce(head)
      .mockResolvedValueOnce(makeDetail({ messages: [msg('m1', SID)], totalMessages: 2 }))
      .mockResolvedValue({ ...head, session: { ...head.session, status: 'busy' } });
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(result.current.messages).toHaveLength(1));
    await act(async () => { await result.current.loadMore(); });
    await act(async () => { await result.current.refresh(); });
    expect(result.current.session?.status).toBe('busy');
    expect(result.current.messages.map(m => m.id)).toEqual(['m1', 'm2']);
  });

  it('keeps loaded older history when stored history commits', async () => {
    const head = makeDetail({ messages: [msg('m2', SID)], totalMessages: 2 });
    const fetchSession = vi.fn().mockResolvedValueOnce(head)
      .mockResolvedValueOnce(makeDetail({ messages: [msg('m1', SID)], totalMessages: 2 }))
      .mockResolvedValue(head);
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(result.current.messages).toHaveLength(1));
    await act(async () => { await result.current.loadMore(); });
    act(() => FakeEventSource.latest()!.emitOce({ type: 'history.committed', revision: 2 }));
    await waitFor(() => expect(fetchSession).toHaveBeenCalledTimes(3));
    expect(result.current.messages.map((m) => m.id)).toEqual(['m1', 'm2']);
  });

  it('keeps the conversation and stream usable after a failed history page', async () => {
    const failure = new Error('history temporarily unavailable');
    const log = vi.spyOn(remoteLog, 'error').mockImplementation(() => {});
    const fetchSession = vi.fn()
      .mockResolvedValueOnce(makeDetail({ messages: [msg('m2', SID)], totalMessages: 2 }))
      .mockRejectedValueOnce(failure)
      .mockResolvedValueOnce(makeDetail({ messages: [msg('m1', SID)], totalMessages: 2 }));
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(result.current.messages).toHaveLength(1));
    const stream = FakeEventSource.latest();

    await act(async () => { await result.current.loadMore(); });
    expect(result.current.messages.map((message) => message.id)).toEqual(['m2']);
    expect(result.current.loadingMore).toBe(false);
    expect(FakeEventSource.latest()).toBe(stream);
    expect(stream?.closed).toBe(false);
    expect(log).toHaveBeenCalledWith('loadMore failed', failure);

    await act(async () => { await result.current.loadMore(); });
    expect(result.current.messages.map((message) => message.id)).toEqual(['m1', 'm2']);
  });

  // A pagination response that lands after the user navigated away
  // used to be dispatched against the captured (old) view, splicing
  // session A's history into session B.
  it('cannot modify the new session when it resolves after a session change', async () => {
    const detailA = makeDetail({
      session: { ...makeDetail().session, id: 'sess-a' },
      messages: [msg('a2', 'sess-a')],
      totalMessages: 2,
    });
    const detailB = makeDetail({
      session: { ...makeDetail().session, id: 'sess-b' },
      messages: [msg('b1', 'sess-b')],
      totalMessages: 1,
    });
    const olderA = makeDetail({
      session: { ...makeDetail().session, id: 'sess-a' },
      messages: [msg('a1', 'sess-a')],
      totalMessages: 2,
    });

    let releaseOlderA: () => void = () => {};
    const olderAGate = new Promise<void>((resolve) => { releaseOlderA = resolve; });

    const fetchSession = vi.fn((id: string, _limit: number, offset: number) => {
      if (id === 'sess-b') return Promise.resolve(detailB);
      if (offset > 0) return olderAGate.then(() => olderA);
      return Promise.resolve(detailA);
    });

    const { result, rerender } = renderHook(({ id }) => useSession(id, { fetchSession }), {
      initialProps: { id: 'sess-a' as string | undefined },
    });
    await waitFor(() => expect(result.current.session?.id).toBe('sess-a'));

    // Start pagination for A, then navigate to B before it resolves.
    const pending = result.current.loadMore();
    rerender({ id: 'sess-b' });
    await waitFor(() => expect(result.current.session?.id).toBe('sess-b'));

    await act(async () => {
      releaseOlderA();
      await pending;
    });

    expect(result.current.sessionId).toBe('sess-b');
    expect(result.current.session?.id).toBe('sess-b');
    expect(result.current.messages.map((m) => m.id)).toEqual(['b1']);
  });

  // The cleanup aborts the in-flight page, but `fetchSession` is an
  // injected seam: an implementation that ignores the signal and never
  // settles never reaches the `finally`. Leaving the in-flight ref set
  // then disables pagination for the rest of the page's life and pins
  // the spinner on.
  it('resets the in-flight state when the session changes mid-page', async () => {
    const detailA = makeDetail({
      session: { ...makeDetail().session, id: 'sess-a' },
      messages: [msg('a2', 'sess-a')],
      totalMessages: 2,
    });
    const detailB = makeDetail({
      session: { ...makeDetail().session, id: 'sess-b' },
      messages: [msg('b2', 'sess-b')],
      totalMessages: 2,
    });
    const olderB = makeDetail({
      session: { ...makeDetail().session, id: 'sess-b' },
      messages: [msg('b1', 'sess-b')],
      totalMessages: 2,
    });

    const fetchSession = vi.fn((id: string, _limit: number, offset: number) => {
      if (offset === 0) return Promise.resolve(id === 'sess-b' ? detailB : detailA);
      // Session A's page never settles and ignores the abort signal.
      if (id === 'sess-a') return new Promise<never>(() => {});
      return Promise.resolve(olderB);
    });

    const { result, rerender } = renderHook(({ id }) => useSession(id, { fetchSession }), {
      initialProps: { id: 'sess-a' as string | undefined },
    });
    await waitFor(() => expect(result.current.session?.id).toBe('sess-a'));

    act(() => { void result.current.loadMore(); });
    await waitFor(() => expect(result.current.loadingMore).toBe(true));

    rerender({ id: 'sess-b' });
    await waitFor(() => expect(result.current.session?.id).toBe('sess-b'));
    expect(result.current.loadingMore).toBe(false);

    // ...and pagination still works on the new session.
    await act(async () => { await result.current.loadMore(); });
    expect(result.current.messages.map((m) => m.id)).toEqual(['b1', 'b2']);
  });

  it('ignores a second call while one is already in flight', async () => {
    const head = makeDetail({ messages: [msg('m2', SID)], totalMessages: 3 });
    let release: () => void = () => {};
    const gate = new Promise<void>((resolve) => { release = resolve; });
    const fetchSession = vi.fn((_id: string, _limit: number, offset: number) => {
      if (offset > 0) return gate.then(() => makeDetail({ messages: [msg('m1', SID)], totalMessages: 3 }));
      return Promise.resolve(head);
    });
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(result.current.messages).toHaveLength(1));

    // Both calls issued in the same tick — `loadingMore` state has not
    // re-rendered yet, so only an in-flight ref can block the second.
    const first = result.current.loadMore();
    const second = result.current.loadMore();
    await act(async () => {
      release();
      await Promise.all([first, second]);
    });

    // 1 head fetch + exactly 1 pagination fetch.
    expect(fetchSession).toHaveBeenCalledTimes(2);
  });
});

describe('useSession — keepalive watchdog before first open', () => {
  // The snapshot loaded but the first stream hung connecting; events from
  // that window are not replayed, so the replacement must reconcile.
  it('reconciles when replacing a stream that never opened', async () => {
    vi.useFakeTimers();
    const fetchSession = vi.fn().mockResolvedValue(makeDetail());
    const { result } = renderHook(() => useSession(SID, { fetchSession }));
    await vi.waitFor(() => expect(result.current.session?.id).toBe(SID));
    const first = FakeEventSource.latest()!;

    act(() => { vi.advanceTimersByTime(KEEPALIVE_TIMEOUT_MS); });
    expect(first.closed).toBe(true);
    const fetches = fetchSession.mock.calls.length;
    await act(async () => { FakeEventSource.latest()!.open(); FakeEventSource.latest()!.emitOce(hello(false)); });
    expect(fetchSession.mock.calls.length).toBe(fetches + 1);
  });
});

describe('useSession — read-only sessions', () => {
  const readOnly = (extra: Partial<SessionDetail> = {}): SessionDetail => {
    const detail = makeDetail(extra);
    return { ...detail, session: { ...detail.session, liveConnection: false, readOnly: true } };
  };
  const liveHello = () => hello(false, { status: { type: 'session.status', status: 'done' }, prompts: [], judge: [],
    background: { type: 'background.changed', count: 0, tasks: [] }, inflight: { messages: [], parts: [] }, liveConnection: true });

  // A conversation another client writes stays current through history
  // notifications, from a cached open and across reconnects, and never
  // becomes writable.
  it('shows history committed after a cached open and a reconnect without becoming writable', async () => {
    vi.useFakeTimers();
    useApiStore.getState().setCachedSession(SID, readOnly());
    const fetchSession = vi.fn().mockResolvedValue(readOnly());
    const { result, unmount } = renderHook(() => useSession(SID, { fetchSession, reconnectDelay: () => 10 }));
    expect(result.current.session?.readOnly).toBe(true);
    const first = FakeEventSource.latest()!;
    await act(async () => { first.open(); first.emitOce(liveHello()); });
    act(() => first.error());
    await act(async () => vi.advanceTimersByTimeAsync(10));
    const reconnected = FakeEventSource.latest()!;
    expect(reconnected).not.toBe(first);
    await act(async () => { reconnected.open(); reconnected.emitOce(liveHello()); });
    expect(result.current.sseReconnecting).toBe(false);
    expect(result.current.session?.liveConnection).toBe(false);
    fetchSession.mockResolvedValue(readOnly({
      messages: [{ id: 'cli', sessionId: SID, timeCreated: 5, data: { role: 'assistant' } }],
      parts: [{ id: 'cli-part', messageId: 'cli', sessionId: SID, data: { type: 'text', text: 'Written by the CLI' } }],
    }));
    act(() => reconnected.emitOce({ type: 'history.committed', revision: 4 }));
    await act(async () => vi.advanceTimersByTimeAsync(COMMIT_READ_DELAY_MS));
    expect(result.current.parts.find((p) => p.id === 'cli-part')?.data).toEqual({ type: 'text', text: 'Written by the CLI' });
    expect(result.current.session?.liveConnection).toBe(false);
    expect(result.current.session?.readOnly).toBe(true);
    unmount();
  });
});

describe('useSession — retryNow', () => {

  it('is a no-op after unmount', async () => {
    vi.useFakeTimers();
    const fetchSession = vi.fn().mockResolvedValue(makeDetail());
    const { result, unmount } = renderHook(() =>
      useSession(SID, { fetchSession, reconnectDelay: () => 30_000 }),
    );

    await vi.waitFor(() => expect(result.current.session?.id).toBe(SID));
    act(() => FakeEventSource.latest()!.open());
    act(() => FakeEventSource.latest()!.error());

    unmount();

    // retryNow should not create a new EventSource after unmount.
    act(() => result.current.retryNow());
    expect(FakeEventSource.instances.length).toBe(1);
  });
});

describe('useSession — subagent event routing', () => {
  async function connected(detail = makeDetail()) {
    const fetchSession = vi.fn().mockResolvedValue(detail);
    const hook = renderHook(() => useSession(SID, { fetchSession }));
    await waitFor(() => expect(hook.result.current.session?.id).toBe(SID));
    const sse = FakeEventSource.latest()!;
    act(() => sse.open());
    return { ...hook, sse };
  }

  it('drops envelopes addressed to a different (subagent) session', async () => {
    const { result, sse } = await connected();
    act(() => {
      sse.emitOce({ type: 'message.upserted', message: { id: 'm-subagent', sessionId: 'subagent-sess-99', timeCreated: 100, data: { role: 'assistant' } } }, { sessionId: 'subagent-sess-99' });
      sse.emitOce(textDelta('p-sub', 0, 'streaming', 'm-sub'), { sessionId: 'subagent-sess-99' });
    });
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 60)); });
    expect(result.current.messages.find((m) => m.id === 'm-subagent')).toBeUndefined();
    expect(result.current.parts.find((p) => p.id === 'p-sub')).toBeUndefined();
  });

});
