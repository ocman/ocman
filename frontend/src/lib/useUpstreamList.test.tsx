// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import * as api from './upstreamApi';
import { useUpstreamList } from './useUpstreamList';
import { queryClient } from './queryClient';

beforeEach(() => { vi.restoreAllMocks(); queryClient.clear(); });

it('only bypasses the backend cache for an explicit refresh, not page changes or automatic reads', async () => {
  const fetch = vi.spyOn(api, 'fetchPRs').mockResolvedValue({ prs: [], pagination: { page: 1, hasMore: true }, rateLimit: { limited: false } });
  const { result } = renderHook(() => useUpstreamList<api.PR>({
    kind: 'prs', dir: '/repo', remoteId: 'local', remote: 'origin', state: 'open', mine: undefined, enabled: true,
  }));
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
  expect(fetch.mock.calls[0][0].refresh).toBe(false);
  await act(() => result.current.refresh());
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
  expect(fetch.mock.calls[1][0].refresh).toBe(true);
  act(() => result.current.setPage(2));
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(3));
  expect(fetch.mock.calls[2][0].refresh).toBe(false);
  await act(() => result.current.refresh(false));
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(4));
  expect(fetch.mock.calls[3][0].refresh).toBe(false);
});

it('clears rows when the project changes', async () => {
  const snapshots: Array<{ dir: string; titles: string[] }> = [];
  vi.spyOn(api, 'fetchPRs')
    .mockResolvedValueOnce({
      prs: [{ number: 7, title: 'old project' } as api.PR],
      pagination: { page: 1, hasMore: false },
      rateLimit: { limited: false },
    })
    .mockReturnValueOnce(new Promise(() => {}));

  const { result, rerender } = renderHook(
    ({ dir }) => {
      const value = useUpstreamList<api.PR>({
        kind: 'prs', dir, remoteId: 'local', remote: 'origin', state: 'open', mine: undefined, enabled: true,
      });
      snapshots.push({ dir, titles: value.items.map((item) => item.title) });
      return value;
    },
    { initialProps: { dir: '/old' } },
  );
  await waitFor(() => expect(result.current.items).toHaveLength(1));
  expect(result.current.pagination).toEqual({ page: 1, hasMore: false });

  rerender({ dir: '/new' });
  await waitFor(() => expect(result.current.loading).toBe(true));
  expect(result.current.items).toEqual([]);
  expect(result.current.pagination).toEqual({ page: 1, hasMore: false });
  expect(result.current.rateLimit).toEqual({ limited: false });
  expect(snapshots).not.toContainEqual({ dir: '/new', titles: ['old project'] });
});

it('does not expose rows from another owner or query', async () => {
  const base = {
    kind: 'prs' as const, dir: '/repo', remoteId: 'old-owner', remote: 'origin',
    state: 'open' as api.StateFilter, mine: undefined as string | undefined, enabled: true,
  };
  const changes = [
    { remoteId: 'new-owner' },
    { remote: 'mirror' },
    { state: 'closed' as api.StateFilter },
    { mine: 'alice' },
  ];

  for (const change of changes) {
    vi.restoreAllMocks();
    vi.spyOn(api, 'fetchPRs')
      .mockResolvedValueOnce({
        prs: [{ number: 7, title: 'old query' } as api.PR],
        pagination: { page: 1, hasMore: false }, rateLimit: { limited: false },
      })
      .mockReturnValueOnce(new Promise(() => {}));
    const snapshots: Array<{ key: string; titles: string[] }> = [];
    const hook = renderHook(
      ({ opts }) => {
        const value = useUpstreamList<api.PR>(opts);
        snapshots.push({ key: JSON.stringify(opts), titles: value.items.map((item) => item.title) });
        return value;
      },
      { initialProps: { opts: base } },
    );
    await waitFor(() => expect(hook.result.current.items).toHaveLength(1));

    const next = { ...base, ...change };
    hook.rerender({ opts: next });
    expect(hook.result.current.items).toEqual([]);
    expect(snapshots).not.toContainEqual({ key: JSON.stringify(next), titles: ['old query'] });
    hook.unmount();
  }
});
