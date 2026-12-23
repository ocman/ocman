// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { startVisiblePolling } from './visiblePolling';

const stream = vi.hoisted(() => ({ listeners: new Set<() => void>() }));
vi.mock('./useGlobalEvents', () => ({ onSseConnect: (cb: () => void) => { stream.listeners.add(cb); return () => stream.listeners.delete(cb); } }));
const reconnect = () => { for (const cb of stream.listeners) cb(); };

let hidden = false;
let stop: (() => void) | undefined;
beforeEach(() => {
  vi.useFakeTimers(); hidden = false;
  vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
});
afterEach(() => { stop?.(); stop = undefined; vi.useRealTimers(); vi.restoreAllMocks(); });
function visibility(value: boolean) { hidden = value; document.dispatchEvent(new Event('visibilitychange')); }
async function settle() { await Promise.resolve(); await Promise.resolve(); await Promise.resolve(); }

it('serializes focus/reconnect, retries failures and keeps the visible cadence', async () => {
  let finish!: () => void;
  const load = vi.fn().mockImplementationOnce(() => new Promise<void>((resolve) => { finish = resolve; }))
    .mockRejectedValueOnce(new Error('offline')).mockResolvedValue(undefined);
  stop = startVisiblePolling(load, 5000);
  window.dispatchEvent(new Event('focus')); window.dispatchEvent(new Event('online'));
  await vi.advanceTimersByTimeAsync(20_000);
  expect(load).toHaveBeenCalledTimes(1);
  finish(); await settle();
  await vi.advanceTimersByTimeAsync(5000);
  expect(load).toHaveBeenCalledTimes(2);
  await vi.advanceTimersByTimeAsync(5000);
  expect(load).toHaveBeenCalledTimes(3);
});

it('reconciles after a pre-hide read completes, without overlapping it', async () => {
  let finish!: () => void;
  const load = vi.fn().mockImplementationOnce(() => new Promise<void>((resolve) => { finish = resolve; })).mockResolvedValue(undefined);
  stop = startVisiblePolling(load, 5000);
  visibility(true); visibility(false);
  expect(load).toHaveBeenCalledTimes(1);
  finish(); await settle();
  expect(load).toHaveBeenCalledTimes(2);
  visibility(true);
  await vi.advanceTimersByTimeAsync(60_000);
  window.dispatchEvent(new Event('focus')); window.dispatchEvent(new Event('online'));
  expect(load).toHaveBeenCalledTimes(2);
  visibility(false); await settle();
  expect(load).toHaveBeenCalledTimes(3);
});

it('does not schedule work after disposal during an in-flight read', async () => {
  let finish!: () => void;
  const load = vi.fn(() => new Promise<void>((resolve) => { finish = resolve; }));
  stop = startVisiblePolling(load, 5000);
  stop(); finish(); await settle();
  visibility(true); visibility(false); window.dispatchEvent(new Event('online')); window.dispatchEvent(new Event('focus'));
  await vi.advanceTimersByTimeAsync(20_000);
  expect(load).toHaveBeenCalledTimes(1);
});

it('stretches the interval after repeated failures, resets it on success and retries at once on focus or reconnect', async () => {
  const load = vi.fn().mockRejectedValue(new Error('overloaded'));
  stop = startVisiblePolling(load, 10_000);
  await settle();
  // Polls at 0, 10, 30, 70 and 130s.
  await vi.advanceTimersByTimeAsync(130_000);
  expect(load).toHaveBeenCalledTimes(5);
  await vi.advanceTimersByTimeAsync(59_000);
  expect(load).toHaveBeenCalledTimes(5);
  window.dispatchEvent(new Event('focus')); await settle();
  expect(load).toHaveBeenCalledTimes(6);
  load.mockResolvedValue(undefined);
  reconnect(); await settle();
  expect(load).toHaveBeenCalledTimes(7);
  await vi.advanceTimersByTimeAsync(10_000);
  expect(load).toHaveBeenCalledTimes(8);
  // A healthy poll does not gain a request when the stream reconnects.
  reconnect(); await settle();
  expect(load).toHaveBeenCalledTimes(8);
});

it.each([['focus', () => window.dispatchEvent(new Event('focus'))], ['reconnect', () => reconnect()]])('retries once when a failing read is in flight on %s', async (_, signal) => {
  let settleRead!: (ok: boolean) => void;
  const load = vi.fn().mockRejectedValueOnce(new Error('overloaded'))
    .mockImplementation(() => new Promise<void>((resolve, reject) => { settleRead = (ok) => ok ? resolve() : reject(new Error('timeout')); }));
  stop = startVisiblePolling(load, 10_000);
  await settle();
  await vi.advanceTimersByTimeAsync(10_000);
  expect(load).toHaveBeenCalledTimes(2);
  signal(); signal();
  expect(load).toHaveBeenCalledTimes(2);
  settleRead(false); await settle();
  expect(load).toHaveBeenCalledTimes(3);
  // A read that succeeds needs no follow-up.
  signal(); settleRead(true); await settle();
  expect(load).toHaveBeenCalledTimes(3);
});
