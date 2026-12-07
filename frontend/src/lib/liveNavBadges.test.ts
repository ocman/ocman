import { afterEach, expect, it, vi } from 'vitest';
import { QueryObserver } from '@tanstack/react-query';
import { attachLiveNavBadges, localNavBadgeKey, resetLiveNavBadges, useLiveNavBadges } from './liveNavBadges';
import { queryClient } from './queryClient';

afterEach(async () => {
  resetLiveNavBadges();
  queryClient.clear();
  await vi.runOnlyPendingTimersAsync();
  vi.useRealTimers();
});

it('reconciles once per revision, resumes polling on silence and reconciles on a new stream', async () => {
  vi.useFakeTimers();
  const queryFn = vi.fn(async () => ({}));
  const stop = new QueryObserver(queryClient, { queryKey: localNavBadgeKey, queryFn }).subscribe(() => {});
  const connect = () => {
    const stream = new EventTarget();
    attachLiveNavBadges(stream as EventSource);
    return (data: string) => stream.dispatchEvent(new MessageEvent('b', { data }));
  };
  try {
    await vi.advanceTimersByTimeAsync(0);
    const pulse = connect();
    pulse('bad');
    expect(useLiveNavBadges.getState().ready).toBe(false);
    pulse('10');
    await vi.advanceTimersByTimeAsync(1_000);
    pulse('10');
    await vi.advanceTimersByTimeAsync(1_000);
    expect(queryFn).toHaveBeenCalledTimes(2);
    pulse('11');
    await vi.advanceTimersByTimeAsync(150);
    expect(queryFn).toHaveBeenCalledTimes(3);
    expect(useLiveNavBadges.getState().ready).toBe(true);
    await vi.advanceTimersByTimeAsync(2_500);
    expect(useLiveNavBadges.getState().ready).toBe(false);
    expect(queryFn).toHaveBeenCalledTimes(4);
    connect()('11');
    await vi.advanceTimersByTimeAsync(150);
    expect(queryFn).toHaveBeenCalledTimes(5);
  } finally { stop(); }
});
