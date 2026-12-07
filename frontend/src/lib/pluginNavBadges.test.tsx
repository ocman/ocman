// @vitest-environment jsdom

import { QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { fetchJSON } from './api';
import { attachLiveNavBadges, resetLiveNavBadges } from './liveNavBadges';
import { usePluginNavBadges } from './pluginNavBadges';
import { queryClient } from './queryClient';

vi.mock('./api', () => ({ fetchJSON: vi.fn() }));

afterEach(async () => {
  resetLiveNavBadges();
  queryClient.clear();
  await vi.runOnlyPendingTimersAsync();
  vi.useRealTimers();
});

it('keeps remote cadence and gives local badges fast polling on error or stream silence', async () => {
  vi.useFakeTimers();
  const reads = { local: 0, remote: 0 };
  let localError = false;
  vi.mocked(fetchJSON).mockImplementation(async (path) => {
    if (path.endsWith('ownerId=local')) {
      reads.local++;
      if (localError) throw new Error('unavailable');
    } else reads.remote++;
    return {} as never;
  });
  const stream = new EventTarget();
  attachLiveNavBadges(stream as EventSource);
  const pulse = () => stream.dispatchEvent(new MessageEvent('b', { data: '1' }));
  pulse();
  const { result, unmount } = renderHook(() => usePluginNavBadges(['local', 'remote']), {
    wrapper: ({ children }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>,
  });
  const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
  const liveFor = async (seconds: number) => {
    for (let i = 0; i < seconds; i++) {
      await advance(1_000);
      act(pulse);
    }
  };
  try {
    await advance(200); // initial fetch and stream reconciliation
    const first = { ...reads };
    await liveFor(44);
    expect(reads).toEqual({ local: first.local, remote: first.remote + 14 });

    localError = true;
    await liveFor(1);
    expect(reads.local).toBe(first.local + 1);
    expect(result.current.get('local')).toBeUndefined();
    await liveFor(6);
    expect(reads.local).toBe(first.local + 3);

    localError = false;
    await liveFor(3);
    expect(result.current.get('local')).toEqual({});
    const recovered = { ...reads };
    await advance(2_700); // lease expiry triggers an immediate reconciliation
    expect(reads.local).toBe(recovered.local + 1);
    await advance(6_000); // then recurring three-second reads
    expect(reads.local).toBe(recovered.local + 3);
    expect(reads.remote).toBeGreaterThanOrEqual(recovered.remote + 2);
  } finally { unmount(); }
});
