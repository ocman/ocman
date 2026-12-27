import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { hello, oceEnvelope } from '../../test/oce';
import { conversationStreamUrl, createConversationStream, PROGRESS_RECONCILE_MS, SETTLE_RECONCILE_MS } from './conversationStream';
import type { OceEnvelope, OceEvent } from './events';

function setup(opts: { hasStale?: () => boolean; isBusy?: () => boolean; reconcile?: () => Promise<boolean>; debug?: boolean; queue?: boolean } = {}) {
  const batches: OceEnvelope[][] = [];
  const calls = { reconcile: 0, dirty: 0 };
  const queued: unknown[] = [];
  const debug: unknown[] = [];
  const upstream = vi.fn();
  const notice = vi.fn();
  const stream = createConversationStream({
    sessionId: 's',
    dispatch: (action) => batches.push(action.envelopes),
    reconcile: async () => { calls.reconcile++; return opts.reconcile ? opts.reconcile() : true; },
    recover: async () => { calls.reconcile++; return true; },
    dirty: () => { calls.dirty++; },
    upstream,
    notice,
    queue: opts.queue === false ? undefined : (messages) => queued.push(messages),
    hasStale: opts.hasStale,
    isBusy: opts.isBusy,
    debug: opts.debug ? (rows) => debug.push(...rows) : undefined,
  });
  let listener: (e: MessageEvent) => void = () => {};
  const source = { addEventListener: (_: string, l: (e: MessageEvent) => void) => { listener = l; } } as unknown as EventSource;
  const send = (event: OceEvent, opts2: { epoch?: string; seq?: number; sessionId?: string } = {}) =>
    listener({ data: JSON.stringify(oceEnvelope(opts2.sessionId ?? 's', event, opts2)) } as MessageEvent);
  const raw = (data: unknown) => listener({ data } as MessageEvent);
  return { stream, source, send, raw, batches, calls, queued, debug, upstream, notice };
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal('requestAnimationFrame', () => 1);
  vi.stubGlobal('cancelAnimationFrame', () => {});
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('conversationStreamUrl', () => {
  it('pins the owner and resumes from a cursor', () => {
    expect(conversationStreamUrl('a b')).toBe('/api/session/a%20b/stream');
    expect(conversationStreamUrl('s', 'r-x:opencode', 'e:1:5')).toBe('/api/session/s/stream?platform=r-x%3Aopencode&after=e%3A1%3A5');
  });
});

describe('createConversationStream', () => {
  it('delivers live notices without altering history or the resume cursor', () => {
    const { stream, source, send, raw, batches, notice } = setup();
    stream.attach(source);
    const event = { type: 'session.notice', severity: 'error', title: 'Agent warning' } as const;
    send(event, { seq: 4 });
    raw(JSON.stringify({ ...oceEnvelope('s', event), replayed: true }));
    send(event, { sessionId: 'other' });
    stream.flush();
    expect(notice).toHaveBeenCalledExactlyOnceWith(event);
    expect(batches).toEqual([]);
    expect(stream.cursor()).toBeUndefined();
    stream.dispose();
  });

  it('does not overlap slow repairs or rearm a disposed stream after a read', async () => {
    let finish!: (ok: boolean) => void;
    const { stream, source, send, calls } = setup({ reconcile: () => new Promise((resolve) => { finish = resolve; }) });
    stream.attach(source);
    send({ type: 'session.status', status: 'busy' });
    await vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS * 3);
    expect(calls.reconcile).toBe(1);
    stream.dispose();
    finish(true);
    await vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS * 2);
    expect(calls.reconcile).toBe(1);
  });

  it('pauses quiet-turn repairs while the page is hidden and reads once on return', async () => {
    const page = Object.assign(new EventTarget(), { hidden: false });
    vi.stubGlobal('document', page);
    const setHidden = (hidden: boolean) => { page.hidden = hidden; page.dispatchEvent(new Event('visibilitychange')); };
    const { stream, source, send, calls } = setup({ isBusy: () => true });
    stream.attach(source);
    send({ type: 'session.status', status: 'busy' });
    await vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS);
    expect(calls.reconcile).toBe(1);

    setHidden(true);
    await vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS * 10);
    expect(calls.reconcile).toBe(1);

    setHidden(false);
    await vi.advanceTimersByTimeAsync(0);
    expect(calls.reconcile).toBe(2);
    await vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS);
    expect(calls.reconcile).toBe(3);

    // Too short an absence to miss a read.
    setHidden(true);
    setHidden(false);
    await vi.advanceTimersByTimeAsync(0);
    expect(calls.reconcile).toBe(3);

    // Overdue, but the throttled timer has not fired yet: read once, now.
    setHidden(true);
    vi.setSystemTime(Date.now() + PROGRESS_RECONCILE_MS);
    setHidden(false);
    setHidden(false);
    expect(calls.reconcile).toBe(4);
    await vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS - 1);
    expect(calls.reconcile).toBe(4);

    setHidden(true);
    await vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS);
    stream.dispose();
    setHidden(false);
    await vi.advanceTimersByTimeAsync(PROGRESS_RECONCILE_MS);
    expect(calls.reconcile).toBe(4);
  });

  it('ignores malformed, foreign and wrong-version frames', () => {
    const { stream, source, send, raw, batches } = setup();
    stream.attach(source);
    for (const data of ['', '  ', '{bad', 'null', '42', JSON.stringify({ v: 2, epoch: 'e', event: { type: 'x' } }), JSON.stringify({ v: 1, epoch: 'e' }), { not: 'a string' }]) raw(data);
    send({ type: 'session.status', status: 'busy' }, { sessionId: 'other' });
    stream.flush();
    expect(batches).toEqual([]);
    expect(stream.cursor()).toBeUndefined();
  });

  it('tracks the cursor, including an empty log hello without a seq', () => {
    const { stream, source, raw, send } = setup();
    stream.attach(source);
    const bare = { ...oceEnvelope('s', hello()), epoch: 'e1' } as Partial<OceEnvelope>;
    delete bare.seq;
    raw(JSON.stringify(bare));
    expect(stream.cursor()).toBe('e1:0');
    raw(JSON.stringify(bare));
    expect(stream.cursor()).toBe('e1:0');
    send({ type: 'turn.started', startedAt: 1 }, { epoch: 'e1', seq: 9 });
    expect(stream.cursor()).toBe('e1:9');
    const { seq: _seq, ...noSeq } = oceEnvelope('s', { type: 'turn.started', startedAt: 1 }, { epoch: 'e1' });
    void _seq;
    raw(JSON.stringify(noSeq));
    expect(stream.cursor()).toBe('e1:9');
  });

  it('reconciles a reconnect only when the owner could not resume it', () => {
    const { stream, source, send, calls, queued } = setup();
    stream.attach(source);
    send(hello(false, { status: { type: 'session.status', status: 'busy' }, prompts: [], judge: [],
      background: { type: 'background.changed', count: 0, tasks: [] }, inflight: { messages: [], parts: [] },
      liveConnection: true, queue: { type: 'queue.changed', messages: [] } }), { epoch: 'e1', seq: 1 });
    expect(calls).toEqual({ reconcile: 1, dirty: 1 });
    expect(queued).toEqual([[]]);
    stream.attach(source);
    send(hello(true), { epoch: 'e1', seq: 2 });
    expect(calls).toEqual({ reconcile: 1, dirty: 1 });
    stream.attach(source);
    send(hello(true), { epoch: 'e2', seq: 1 });
    expect(calls).toEqual({ reconcile: 2, dirty: 2 });
    stream.attach(source);
    send(hello(false), { epoch: 'e2', seq: 2 });
    expect(calls).toEqual({ reconcile: 3, dirty: 3 });
  });

  it('routes resets, rewrites, turn ends and queue changes', () => {
    const { stream, source, send, calls, queued } = setup({ queue: true });
    stream.attach(source);
    send({ type: 'stream.reset', reason: 'slow-consumer' });
    expect(calls.reconcile).toBe(0);
    send({ type: 'stream.reset', reason: 'evicted' });
    send({ type: 'history.rewritten', reason: 'compaction', fromMessageId: 'm' });
    send({ type: 'turn.ended', outcome: 'done', endedAt: 1 });
    expect(calls.reconcile).toBe(3);
    send({ type: 'queue.changed', messages: [{ id: 'q' }] as never });
    expect(queued).toEqual([[{ id: 'q' }]]);
    send({ type: 'session.status', status: 'done' });
    vi.advanceTimersByTime(SETTLE_RECONCILE_MS);
    expect(calls.reconcile).toBe(3);
  });

});
