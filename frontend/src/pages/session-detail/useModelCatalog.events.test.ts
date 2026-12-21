// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { api, type SessionModelsResponse } from '../../lib/api';
import { clearModelCatalogCache } from '../../lib/modelCatalogCache';
import { queryClient } from '../../lib/queryClient';
import { useModelCatalog } from './useModelCatalog';

const { listeners, connects } = vi.hoisted(() => ({ listeners: new Set<(sessionId: string) => void>(), connects: new Set<() => void>() }));
vi.mock('../../lib/api', () => ({ api: { models: vi.fn(), sessionModels: vi.fn(), addFavorite: vi.fn(), removeFavorite: vi.fn() } }));
vi.mock('../../lib/useGlobalEvents', () => ({
  onSessionModelsChanged: (cb: (sessionId: string) => void) => {
    listeners.add(cb);
    return () => listeners.delete(cb);
  },
  onSseConnect: (cb: () => void) => {
    connects.add(cb);
    return () => connects.delete(cb);
  },
}));
const catalog = (model: string): SessionModelsResponse => ({ hasProviders: true, models: [{ provider: 'p', model }] });
const announce = (sessionId: string) => { for (const cb of listeners) cb(sessionId); };

beforeEach(() => {
  vi.mocked(api.sessionModels).mockReset();
  clearModelCatalogCache();
  queryClient.clear();
});

it('re-reads the picker when the backend announces a changed list for its session', async () => {
  vi.mocked(api.sessionModels).mockResolvedValueOnce(catalog('cached'));
  const { result, unmount } = renderHook(() => useModelCatalog('s1', 'opencode', '/repo', true));
  act(() => result.current.refreshModels());
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/cached']));

  // Inside the client cache's freshness window, only the event re-reads.
  vi.mocked(api.sessionModels).mockResolvedValue(catalog('refreshed'));
  act(() => announce('other-session'));
  act(() => result.current.refreshModels());
  expect(api.sessionModels).toHaveBeenCalledTimes(1);

  act(() => announce('s1'));
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/refreshed']));
  expect(api.sessionModels).toHaveBeenCalledTimes(2);

  unmount();
  expect(listeners.size).toBe(0);
  expect(connects.size).toBe(0);
});

it('re-reads the picker when the event stream reconnects, since missed events are not replayed', async () => {
  vi.mocked(api.sessionModels).mockResolvedValueOnce(catalog('cached'));
  const { result } = renderHook(() => useModelCatalog('s1', 'opencode', '/repo', true));
  act(() => result.current.refreshModels());
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/cached']));
  vi.mocked(api.sessionModels).mockResolvedValue(catalog('refreshed'));
  act(() => { for (const cb of connects) cb(); });
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/refreshed']));
});

it('does not read before the session has loaded', () => {
  renderHook(() => useModelCatalog('s1', 'opencode', '/repo', false));
  act(() => { for (const cb of connects) cb(); });
  expect(api.sessionModels).not.toHaveBeenCalled();
});

it('asks the backend to skip its cache on an explicit reload', async () => {
  vi.mocked(api.sessionModels).mockResolvedValue(catalog('cached'));
  const { result } = renderHook(() => useModelCatalog('s1', 'opencode', '/repo', true));
  act(() => result.current.refreshModels());
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/cached']));
  expect(api.sessionModels).toHaveBeenLastCalledWith('s1', 'opencode');
  act(() => result.current.refreshModels(undefined, { reload: true }));
  expect(api.sessionModels).toHaveBeenLastCalledWith('s1', 'opencode', true);
});

it('keeps a reload authoritative when a reconnect re-reads while it is in flight', async () => {
  vi.mocked(api.sessionModels).mockResolvedValueOnce(catalog('old'));
  const { result } = renderHook(() => useModelCatalog('s1', 'opencode', '/repo', true));
  act(() => result.current.refreshModels());
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/old']));

  let finishReload!: (resp: SessionModelsResponse) => void;
  vi.mocked(api.sessionModels).mockImplementation((_id, _platform, refresh) => refresh
    ? new Promise((resolve) => { finishReload = resolve; })
    : Promise.resolve(catalog('old'))); // the backend's warm list
  act(() => result.current.refreshModels(undefined, { reload: true }));
  const calls = vi.mocked(api.sessionModels).mock.calls.length;
  // The reconnect and a change event wait for the reload instead of superseding it.
  act(() => { for (const cb of connects) cb(); });
  act(() => announce('s1'));
  expect(api.sessionModels).toHaveBeenCalledTimes(calls);

  await act(async () => { finishReload(catalog('fresh')); });
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/fresh']));
  // A successful reload already answered the deferred reads.
  expect(api.sessionModels).toHaveBeenCalledTimes(calls);

  // Once settled, ordinary reads use the backend cache again.
  act(() => result.current.refreshModels(undefined, { force: true }));
  expect(api.sessionModels).toHaveBeenLastCalledWith('s1', 'opencode');
});

it('runs the deferred read when the reload fails', async () => {
  vi.mocked(api.sessionModels).mockResolvedValueOnce(catalog('old'));
  const { result } = renderHook(() => useModelCatalog('s1', 'opencode', '/repo', true));
  act(() => result.current.refreshModels());
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/old']));

  let failReload!: (error: Error) => void;
  vi.mocked(api.sessionModels).mockImplementation((_id, _platform, refresh) => refresh
    ? new Promise((_resolve, reject) => { failReload = reject; })
    : Promise.resolve(catalog('changed')));
  act(() => result.current.refreshModels(undefined, { reload: true }));
  act(() => { for (const cb of connects) cb(); });
  await act(async () => { failReload(new Error('platform down')); });
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/changed']));
  expect(api.sessionModels).toHaveBeenLastCalledWith('s1', 'opencode');
});

it('clears a pending reload that was aborted', async () => {
  vi.mocked(api.sessionModels).mockResolvedValue(catalog('a'));
  const { result } = renderHook(() => useModelCatalog('s1', 'opencode', '/repo', true));
  const controller = new AbortController();
  act(() => result.current.refreshModels(controller.signal, { reload: true }));
  controller.abort();
  await act(async () => { await Promise.resolve(); });
  act(() => result.current.refreshModels(undefined, { force: true }));
  expect(api.sessionModels).toHaveBeenLastCalledWith('s1', 'opencode');
});
