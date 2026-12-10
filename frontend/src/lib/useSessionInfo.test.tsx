// @vitest-environment jsdom
import { act, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { SessionInfo } from './api';
import { APIError } from './api.requests';
import { renderHookWithQuery } from '../test/renderWithQuery';

const info: SessionInfo = {
  sessionId: 'sess-1',
  supported: true,
  context: { tokens: 1, cost: 0, estCost: 0 },
  tokens: { input: 1, output: 1, cacheRead: 0, cacheWrite: 0 },
  mcpServers: [],
  lspServers: [],
  messages: { user: 1, assistant: 1 },
  commits: [],
};
const getSessionInfo = vi.fn<(id: string, signal?: AbortSignal, platform?: string) => Promise<SessionInfo>>(() => Promise.resolve(info));
vi.mock('./api', () => ({
  api: { sessionInfo: getSessionInfo },
}));

const { useSessionInfo } = await import('./useSessionInfo');

describe('useSessionInfo', () => {
  beforeEach(() => getSessionInfo.mockClear());

  it('qualifies remote requests and cache entries by platform', async () => {
    const { client } = renderHookWithQuery(() => {
      useSessionInfo('same');
      useSessionInfo('same', { platformId: 'r-box:opencode' });
    });
    await waitFor(() => expect(getSessionInfo).toHaveBeenCalledTimes(2));
    expect(getSessionInfo).toHaveBeenCalledWith('same', expect.any(AbortSignal), 'r-box:opencode');
    expect(client.getQueryData(['session-info', 'r-box:opencode', 'same'])).toEqual(info);
  });

  it('skips the fetch when sessionId is missing', () => {
    renderHookWithQuery(() => useSessionInfo(undefined));
    expect(getSessionInfo).not.toHaveBeenCalled();
  });

  it('keeps the panel loading and retries while history syncs', async () => {
    vi.useFakeTimers();
    getSessionInfo.mockRejectedValueOnce(new APIError('syncing', 503, 'history-syncing'));
    const { result, unmount } = renderHookWithQuery(() => useSessionInfo('sess-1'));
    try {
      await act(async () => vi.advanceTimersByTimeAsync(10));
      expect(result.current).toMatchObject({ loading: true, error: null, data: null });
      await act(async () => vi.advanceTimersByTimeAsync(5_000));
      expect(getSessionInfo).toHaveBeenCalledTimes(2);
      expect(result.current).toMatchObject({ loading: false, error: null, data: info });
    } finally { unmount(); vi.useRealTimers(); }
  });

  it('offers a manual refresh when syncing persists', async () => {
    vi.useFakeTimers();
    getSessionInfo.mockRejectedValue(new APIError('syncing', 503, 'history-syncing'));
    const { result, unmount } = renderHookWithQuery(() => useSessionInfo('sess-1'));
    try {
      await act(async () => vi.advanceTimersByTimeAsync(30_000));
      expect(result.current).toMatchObject({ loading: false, error: expect.stringMatching(/retry/i) });
      const attempts = getSessionInfo.mock.calls.length;
      await act(async () => vi.advanceTimersByTimeAsync(30_000));
      expect(getSessionInfo).toHaveBeenCalledTimes(attempts);
      getSessionInfo.mockResolvedValue(info);
      await act(async () => { result.current.refresh(); await vi.advanceTimersByTimeAsync(10); });
      expect(result.current).toMatchObject({ data: info, error: null });
    } finally { getSessionInfo.mockResolvedValue(info); unmount(); vi.useRealTimers(); }
  });
});
