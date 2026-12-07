// @vitest-environment jsdom
import { waitFor } from '@testing-library/react';
import { renderHookWithQuery as renderHook } from '../test/renderWithQuery';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import * as api from './upstreamApi';
import { useUpstreams } from './useUpstreams';

describe('useUpstreams', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('separates identical project paths by owner', async () => {
    const fetchUpstreams = vi.spyOn(api, 'fetchUpstreams').mockResolvedValue([]);
    const { rerender } = renderHook(
      ({ remoteId }) => useUpstreams('/repo', remoteId),
      { initialProps: { remoteId: 'machine-a' } },
    );

    await waitFor(() => expect(fetchUpstreams).toHaveBeenCalledTimes(1));
    rerender({ remoteId: 'machine-b' });

    await waitFor(() => expect(fetchUpstreams).toHaveBeenCalledTimes(2));
    expect(fetchUpstreams.mock.calls.map((call) => call[1])).toEqual(['machine-a', 'machine-b']);
  });

  it('does not expose the previous owner upstreams while loading', async () => {
    const snapshots: Array<{ owner: string; repos: string[] }> = [];
    vi.spyOn(api, 'fetchUpstreams')
      .mockResolvedValueOnce([{ remote: 'origin', host: 'github.com', type: 'github', repo: 'old/repo' }])
      .mockReturnValueOnce(new Promise(() => {}));
    const { result, rerender } = renderHook(
      ({ owner }) => {
        const value = useUpstreams('/repo', owner);
        snapshots.push({ owner, repos: value.upstreams.map((upstream) => upstream.repo) });
        return value;
      },
      { initialProps: { owner: 'old-owner' } },
    );
    await waitFor(() => expect(result.current.upstreams).toHaveLength(1));

    rerender({ owner: 'new-owner' });
    expect(result.current.upstreams).toEqual([]);
    expect(snapshots).not.toContainEqual({ owner: 'new-owner', repos: ['old/repo'] });
  });

  it('refetches on refresh', async () => {
    const fetchUpstreams = vi.spyOn(api, 'fetchUpstreams').mockResolvedValue([]);
    const { result } = renderHook(() => useUpstreams('/repo', 'local'));
    await waitFor(() => expect(result.current.ready).toBe(true));
    result.current.refresh();
    await waitFor(() => expect(fetchUpstreams).toHaveBeenCalledTimes(2));
  });

});
