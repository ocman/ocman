// @vitest-environment jsdom
//
// reloadCapabilities re-fetches the agent catalog and the model list
// even though the session identity did not change — that's what makes
// a restarted OpenCode instance's config show up in the pickers.

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { renderHook, act, waitFor } from '@testing-library/react';
import { useSessionCapabilities } from './useSessionCapabilities';
import { api } from '../../lib/api';
import { queryClient } from '../../lib/queryClient';

// The state object must be stable across renders: an unstable
// getModels would re-create refreshModels and re-run the fetch effect
// forever.
const storeState = { getModels: vi.fn().mockResolvedValue([]) };

vi.mock('../../lib/apiStore', () => ({
  useApiStore: (selector: (s: Record<string, unknown>) => unknown) => selector(storeState),
}));

vi.mock('../../lib/api', () => ({
  api: {
    models: () => storeState.getModels(),
    agents: vi.fn().mockResolvedValue([{ name: 'build' }]),
    sessionModels: vi.fn().mockResolvedValue({ hasProviders: true, models: [{ provider: 'p', model: 'm' }] }),
    addFavorite: vi.fn().mockResolvedValue(undefined),
    removeFavorite: vi.fn().mockResolvedValue(undefined),
  },
}));

beforeEach(() => {
  queryClient.removeQueries({ queryKey: ['session-agents'] });
});

describe('useSessionCapabilities.reloadCapabilities', () => {
  it('re-fetches agents and models', async () => {
    const { result } = renderHook(() => useSessionCapabilities({
      id: 'sess-1',
      platform: 'opencode',
      liveConnection: true,
      directory: '/p',
      sessionLoaded: true,
    }));

    await waitFor(() => expect(result.current.agentsLoaded).toBe(true));
    expect(vi.mocked(api.agents)).toHaveBeenCalledTimes(1);
    const modelCalls = vi.mocked(api.sessionModels).mock.calls.length;

    await act(async () => { result.current.reloadCapabilities(); });

    await waitFor(() => expect(vi.mocked(api.agents)).toHaveBeenCalledTimes(2));
    expect(vi.mocked(api.sessionModels).mock.calls.length).toBeGreaterThan(modelCalls);
    // A reload or restart may change the inventory: skip the backend cache too.
    expect(vi.mocked(api.sessionModels)).toHaveBeenLastCalledWith('sess-1', 'opencode', true);
  });

  it('reconciles favorite changes with the owning platform and reverts failed changes', async () => {
    const { result } = renderHook(() => useSessionCapabilities({
      id: 'remote-session', platform: 'r-box:opencode', liveConnection: true, directory: '/repo', sessionLoaded: true,
    }));
    await waitFor(() => expect(result.current.modelEntries).toHaveLength(1));
    await act(() => result.current.handleToggleFavorite('p', 'm', true));
    expect(api.addFavorite).toHaveBeenCalledWith('r-box:opencode', 'p', 'm');
    await act(() => result.current.handleToggleFavorite('p', 'm', false));
    expect(api.removeFavorite).toHaveBeenCalledWith('r-box:opencode', 'p', 'm');
    vi.mocked(api.addFavorite).mockRejectedValueOnce(new Error('offline'));
    await act(() => result.current.handleToggleFavorite('p', 'm', true));
    expect(result.current.modelEntries[0].isFavorite).toBe(false);
  });

  it('fetches models per session, and reuses cached agents per [platform, directory]', async () => {
    vi.mocked(api.sessionModels).mockClear();
    vi.mocked(api.sessionModels).mockResolvedValueOnce({ hasProviders: false, models: [{ provider: 'p', model: 'm' }] });
    vi.mocked(api.agents).mockClear();
    const { rerender } = renderHook(
      (props: { id: string; live: boolean; loaded: boolean; dir?: string }) => useSessionCapabilities({
        id: props.id, platform: 'opencode', liveConnection: props.live, directory: props.dir ?? '/repo', sessionLoaded: props.loaded,
      }),
      { initialProps: { id: 'a', live: false, loaded: false, dir: '/repo' } },
    );
    const calls = () => vi.mocked(api.sessionModels).mock.calls.map((c) => c[0]);
    expect(calls()).toEqual([]);
    rerender({ id: 'a', live: false, loaded: true, dir: '/repo' });
    rerender({ id: 'a', live: false, loaded: true, dir: '/repo' });
    await waitFor(() => expect(calls()).toEqual(['a']));
    rerender({ id: 'a', live: true, loaded: true, dir: '/repo' });
    rerender({ id: 'a', live: false, loaded: true, dir: '/repo' });
    await waitFor(() => expect(calls()).toEqual(['a', 'a']));
    await waitFor(() => expect(vi.mocked(api.agents)).toHaveBeenCalledTimes(1));
    // Switching to another session in the same [platform, directory] reuses
    // cached agents without re-fetching, while fetching session-specific models.
    rerender({ id: 'b', live: true, loaded: true, dir: '/repo' });
    await waitFor(() => expect(calls()).toEqual(['a', 'a', 'b']));
    expect(vi.mocked(api.agents)).toHaveBeenCalledTimes(1);
    // Returning to session 'a' asks the backend, which owns the cache.
    rerender({ id: 'a', live: true, loaded: true, dir: '/repo' });
    expect(calls()).toEqual(['a', 'a', 'b', 'a']);
    expect(vi.mocked(api.agents)).toHaveBeenCalledTimes(1);
    // Switching to a different directory fetches fresh agents.
    rerender({ id: 'b', live: true, loaded: true, dir: '/other' });
    await waitFor(() => expect(vi.mocked(api.agents)).toHaveBeenCalledTimes(2));
  });

  it('rejects superseded model responses', async () => {
    let resolveFirst!: (v: { hasProviders: boolean; models: { provider: string; model: string; isFavorite?: boolean }[] }) => void;
    let resolveSecond!: (v: { hasProviders: boolean; models: { provider: string; model: string; isFavorite?: boolean }[] }) => void;
    vi.mocked(api.sessionModels).mockClear();
    vi.mocked(api.sessionModels)
      .mockImplementationOnce(() => new Promise((r) => { resolveFirst = r; }))
      .mockImplementationOnce(() => new Promise((r) => { resolveSecond = r; }));

    const { result } = renderHook(() => useSessionCapabilities({
      id: 'race-sess', platform: 'opencode', liveConnection: true, directory: '/race', sessionLoaded: true,
    }));

    // Trigger a newer refresh before the first resolves.
    act(() => result.current.reloadCapabilities());

    // Newer response settles first with isFavorite: true.
    await act(async () => {
      resolveSecond({ hasProviders: true, models: [{ provider: 'p', model: 'm', isFavorite: true }] });
    });
    expect(result.current.modelEntries[0]?.isFavorite).toBe(true);

    // Superseded first response arrives last with stale isFavorite: false.
    await act(async () => {
      resolveFirst({ hasProviders: true, models: [{ provider: 'p', model: 'm', isFavorite: false }] });
    });
    expect(result.current.modelEntries[0]?.isFavorite).toBe(true);
  });

  it('reads the stars of a sibling session again after a favorite is toggled (A -> B -> A)', async () => {
    vi.mocked(api.sessionModels).mockClear();
    vi.mocked(api.sessionModels)
      .mockResolvedValueOnce({ hasProviders: true, models: [{ provider: 'p', model: 'm', isFavorite: false }] })
      .mockResolvedValueOnce({ hasProviders: true, models: [{ provider: 'p', model: 'm', isFavorite: false }] })
      .mockResolvedValueOnce({ hasProviders: true, models: [{ provider: 'p', model: 'm', isFavorite: true }] })
      .mockResolvedValueOnce({ hasProviders: true, models: [{ provider: 'p', model: 'm', isFavorite: true }] });

    const { result, rerender } = renderHook(
      ({ id }) => useSessionCapabilities({
        id, platform: 'opencode', liveConnection: true, directory: '/repo', sessionLoaded: true,
      }),
      { initialProps: { id: 'sess-a' } },
    );
    await waitFor(() => expect(result.current.modelEntries[0]?.isFavorite).toBe(false));

    rerender({ id: 'sess-b' });
    await waitFor(() => expect(api.sessionModels).toHaveBeenCalledWith('sess-b', 'opencode'));
    await act(() => result.current.handleToggleFavorite('p', 'm', true));
    await waitFor(() => expect(result.current.modelEntries[0]?.isFavorite).toBe(true));

    // Returning to session A within the freshness window must re-fetch rather
    // than serving A's pre-toggle cached star.
    rerender({ id: 'sess-a' });
    await waitFor(() => expect(result.current.modelEntries[0]?.isFavorite).toBe(true));
    expect(vi.mocked(api.sessionModels).mock.calls.filter((c) => c[0] === 'sess-a')).toHaveLength(2);
  });

  it('reissues an active session model read when a favorite change bumps the platform epoch mid-flight', async () => {
    let resolveInFlight!: (v: { hasProviders: boolean; models: { provider: string; model: string; isFavorite?: boolean }[] }) => void;
    let resolveFavoriteWrite!: () => void;
    vi.mocked(api.sessionModels).mockClear();
    vi.mocked(api.addFavorite).mockImplementationOnce(() => new Promise<void>((r) => { resolveFavoriteWrite = r; }));
    vi.mocked(api.sessionModels)
      .mockResolvedValueOnce({ hasProviders: true, models: [{ provider: 'p', model: 'm', isFavorite: false }] })
      .mockImplementationOnce(() => new Promise((r) => { resolveInFlight = r; }))
      .mockResolvedValueOnce({ hasProviders: true, models: [{ provider: 'p', model: 'm', isFavorite: true }] });

    const { result, rerender } = renderHook(
      ({ id, dir }) => useSessionCapabilities({
        id, platform: 'opencode', liveConnection: true, directory: dir, sessionLoaded: true,
      }),
      { initialProps: { id: 'sess-a', dir: '/repo-a' } },
    );
    await waitFor(() => expect(result.current.modelEntries[0]?.isFavorite).toBe(false));

    // Start favorite write in session A, then navigate to session B before it resolves.
    let favPromise!: Promise<void>;
    act(() => { favPromise = result.current.handleToggleFavorite('p', 'm', true); });
    rerender({ id: 'sess-b', dir: '/repo-b' });
    await waitFor(() => expect(api.sessionModels).toHaveBeenCalledWith('sess-b', 'opencode'));

    // Session A's favorite write completes, bumping the platform epoch while B's read is in flight.
    await act(async () => {
      resolveFavoriteWrite();
      await favPromise;
    });

    // Session B's stale-epoch response arrives; it must be replaced by a fresh read.
    await act(async () => {
      resolveInFlight({ hasProviders: true, models: [{ provider: 'p', model: 'm', isFavorite: false }] });
    });
    await waitFor(() => expect(result.current.modelEntries[0]?.isFavorite).toBe(true));
    expect(vi.mocked(api.sessionModels).mock.calls.filter((c) => c[0] === 'sess-b')).toHaveLength(2);
  });

  it('treats availability as unknown until the backend has provider data', async () => {
    vi.mocked(api.sessionModels)
      .mockResolvedValueOnce({ hasProviders: false, models: [{ provider: 'hist', model: 'm1', isAvailable: false }] })
      .mockResolvedValueOnce({ hasProviders: true, models: [{ provider: 'live', model: 'm2', isAvailable: false }] });
    const { result } = renderHook(() => useSessionCapabilities({
      id: 'degraded-sess', platform: 'opencode', liveConnection: true, directory: '/degraded', sessionLoaded: true,
    }));
    await waitFor(() => expect(result.current.modelEntries).toEqual([{ provider: 'hist', model: 'm1', isAvailable: true }]));
    act(() => result.current.refreshModels());
    await waitFor(() => expect(result.current.modelEntries).toEqual([{ provider: 'live', model: 'm2', isAvailable: false }]));
  });

  it('drops the previous session catalog when the route changes before the next loads', async () => {
    let resolveA!: (value: { models: { provider: string; model: string }[] }) => void;
    vi.mocked(api.sessionModels).mockClear();
    vi.mocked(api.sessionModels).mockReturnValueOnce(new Promise((resolve) => { resolveA = resolve; }) as never);
    const { result, rerender } = renderHook(
      (props: { id: string; loaded: boolean }) => useSessionCapabilities({
        id: props.id, platform: 'opencode', liveConnection: true, directory: '/repo', sessionLoaded: props.loaded,
      }),
      { initialProps: { id: 'a', loaded: true } },
    );
    rerender({ id: 'b', loaded: false });
    await act(async () => { resolveA({ models: [{ provider: 'from', model: 'a' }] }); });
    expect(result.current.modelOptions).toEqual([]);
  });

  it('falls back to historical models when the live catalog is unavailable', async () => {
    vi.mocked(api.sessionModels).mockRejectedValueOnce(new Error('offline'));
    storeState.getModels.mockResolvedValueOnce([{ provider: 'history', model: 'recent', count: 5 }]);
    const { result } = renderHook(() => useSessionCapabilities({
      id: 'offline-session', platform: 'opencode', liveConnection: false, directory: '/repo', sessionLoaded: false,
    }));
    act(() => result.current.refreshModels());
    await waitFor(() => expect(result.current.modelOptions).toEqual(['history/recent']));
    expect(result.current.modelEntries[0]).toEqual({ provider: 'history', model: 'recent', isAvailable: true });
  });
});

it('refetches agents for a different owner even when the session ID is identical', async () => {
  vi.mocked(api.agents).mockResolvedValueOnce([{ name: 'local-agent' }]).mockResolvedValueOnce([{ name: 'remote-agent' }]);
  const { result, rerender } = renderHook((props) => useSessionCapabilities({
    id: 'duplicate', platform: props.platform, liveConnection: true, directory: '/same', sessionLoaded: true,
  }), { initialProps: { platform: 'opencode' } });
  await waitFor(() => expect(result.current.agents[0]?.name).toBe('local-agent'));
  rerender({ platform: 'r-owner:opencode' });
  await waitFor(() => expect(result.current.agents[0]?.name).toBe('remote-agent'));
  expect(api.agents).toHaveBeenLastCalledWith('duplicate', expect.any(AbortSignal), 'r-owner:opencode');
});

it.each([
  { platform: 'r-owner:opencode', directory: '/initial' },
  { platform: 'opencode', directory: '/moved' },
])('replaces pending model reads when the same session changes scope to $platform:$directory', async (next) => {
  let resolveOld!: (value: { hasProviders: boolean; models: { provider: string; model: string }[] }) => void;
  vi.mocked(api.sessionModels).mockClear();
  vi.mocked(api.sessionModels).mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve; }));
  vi.mocked(api.sessionModels).mockResolvedValueOnce({ hasProviders: true, models: [{ provider: 'p', model: 'fresh' }] });
  const { result, rerender } = renderHook((props) => useSessionCapabilities({
    id: 'duplicate', ...props, liveConnection: true, sessionLoaded: true,
  }), { initialProps: { platform: 'opencode', directory: '/initial' } });
  rerender(next);
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/fresh']));
  expect(api.sessionModels).toHaveBeenCalledTimes(2);
  expect(api.sessionModels).toHaveBeenLastCalledWith('duplicate', next.platform);
  await act(async () => { resolveOld({ hasProviders: true, models: [{ provider: 'p', model: 'old' }] }); });
  expect(result.current.modelOptions).toEqual(['p/fresh']);
});

it('keeps the list on screen for a session of the same platform only', async () => {
  vi.mocked(api.sessionModels).mockResolvedValueOnce({ hasProviders: true, models: [{ provider: 'p', model: 'm' }] });
  const { result, rerender } = renderHook((props) => useSessionCapabilities({
    ...props, liveConnection: true, directory: '/repo', sessionLoaded: true,
  }), { initialProps: { id: 'a', platform: 'opencode' } });
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/m']));
  vi.mocked(api.sessionModels).mockReturnValue(new Promise(() => {}));
  rerender({ id: 'b', platform: 'opencode' });
  expect(result.current.modelOptions).toEqual(['p/m']);
  rerender({ id: 'c', platform: 'claudecode' });
  expect(result.current.modelOptions).toEqual([]);
});
