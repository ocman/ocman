// @vitest-environment jsdom
import { act, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { renderHookWithQuery } from '../test/renderWithQuery';
import { useUpstreams } from './useUpstreams';
import * as upstream from './upstreamApi';

const snapshot = [{ remote: 'origin', host: 'github.com', type: 'github' as const, repo: 'a/repo' }];

afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); });

// Real browsers bubble visibilitychange to window, where react-query listens.
function setHidden(hidden: boolean) {
  vi.spyOn(document, 'hidden', 'get').mockReturnValue(hidden);
  vi.spyOn(document, 'visibilityState', 'get').mockReturnValue(hidden ? 'hidden' : 'visible');
  document.dispatchEvent(new Event('visibilitychange', { bubbles: true }));
}

it('retains the same-resource discovery snapshot when resume fails', async () => {
  const fetcher = vi.spyOn(upstream, 'fetchUpstreams').mockResolvedValue(snapshot);
  const { result, rerender } = renderHookWithQuery(({ owner }) => useUpstreams('/repo', owner), { initialProps: { owner: 'owner-a' } });
  await waitFor(() => expect(result.current.upstreams).toBe(snapshot));
  act(() => setHidden(true));
  fetcher.mockRejectedValue(new Error('offline'));
  act(() => setHidden(false));
  await waitFor(() => expect(result.current.error).toBe('offline'));
  expect(result.current.upstreams).toBe(snapshot);
  rerender({ owner: 'owner-b' });
  await waitFor(() => expect(result.current.error).toBe('offline'));
  expect(result.current.upstreams).toEqual([]);
});

