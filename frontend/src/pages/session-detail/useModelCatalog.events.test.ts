// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { api, type SessionModelsResponse } from '../../lib/api';
import { useModelCatalog } from './useModelCatalog';

const { listeners, connects } = vi.hoisted(() => ({ listeners: new Set<(change: { platform: string; sessionID?: string; directory?: string }) => void>(), connects: new Set<() => void>() }));
vi.mock('../../lib/api', () => ({ api: { models: vi.fn(), sessionModels: vi.fn(), addFavorite: vi.fn(), removeFavorite: vi.fn() } }));
vi.mock('../../lib/useGlobalEvents', () => ({
  onSessionModelsChanged: (cb: (change: { platform: string; sessionID?: string; directory?: string }) => void) => {
    listeners.add(cb);
    return () => listeners.delete(cb);
  },
  onSseConnect: (cb: () => void) => {
    connects.add(cb);
    return () => connects.delete(cb);
  },
}));
const catalog = (model: string): SessionModelsResponse => ({ hasProviders: true, models: [{ provider: 'p', model }] });
const announce = (sessionId: string) => { for (const cb of listeners) cb({ platform: 'opencode', sessionID: sessionId }); };

beforeEach(() => {
  vi.mocked(api.sessionModels).mockReset();
});

it('re-reads the picker when the backend announces a changed list for its session', async () => {
  vi.mocked(api.sessionModels).mockResolvedValueOnce(catalog('cached'));
  const { result, unmount } = renderHook(() => useModelCatalog('s1', 'opencode', '/repo', true));
  act(() => result.current.refreshModels());
  await waitFor(() => expect(result.current.modelOptions).toEqual(['p/cached']));

  vi.mocked(api.sessionModels).mockResolvedValue(catalog('refreshed'));
  act(() => announce('other-session'));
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

it.each([
  { to: '/repo', expected: { reasoning: ['high'], isAvailable: false, isProviderDefault: true } },
  { to: '/other', expected: { isAvailable: true } },
  { to: undefined, expected: { isAvailable: true } },
])('keeps only what holds for the next session in $to until its list arrives', async ({ to, expected }) => {
  vi.mocked(api.sessionModels).mockResolvedValueOnce({ hasProviders: true, models: [{
    provider: 'p', model: 'm', modelName: 'M', isFavorite: true, recentRank: 1, isSessionDefault: true,
    reasoning: ['high'], isAvailable: false, isProviderDefault: true, isDefaultEligible: false,
  }] });
  const { result, rerender } = renderHook((props: { id: string; dir?: string }) => useModelCatalog(props.id, 'opencode', props.dir, true), {
    initialProps: { id: 's1', dir: '/repo' } as { id: string; dir?: string },
  });
  act(() => result.current.refreshModels());
  await waitFor(() => expect(result.current.modelEntries[0]?.isSessionDefault).toBe(true));

  let fail!: (error: Error) => void;
  vi.mocked(api.sessionModels).mockReturnValue(new Promise((_resolve, reject) => { fail = reject; }));
  vi.mocked(api.models).mockResolvedValue([]);
  rerender({ id: 's2', dir: to });
  act(() => result.current.refreshModels());
  const lent = { provider: 'p', model: 'm', modelName: 'M', isFavorite: true, ...(to === '/repo' ? { isDefaultEligible: false } : {}), ...expected };
  expect(result.current.modelEntries).toEqual([lent]);
  await act(async () => { fail(new Error('offline')); });
  expect(result.current.modelEntries).toEqual([lent]);
});

it('drops directory details when the same session moves to another directory', async () => {
  vi.mocked(api.sessionModels).mockResolvedValueOnce({ hasProviders: true, models: [
    { provider: 'p', model: 'm', isSessionDefault: true, reasoning: ['high'], isAvailable: false }] });
  const { result, rerender } = renderHook((props: { dir?: string }) => useModelCatalog('s1', 'opencode', props.dir, true), {
    initialProps: { dir: undefined } as { dir?: string },
  });
  act(() => result.current.refreshModels());
  await waitFor(() => expect(result.current.modelEntries).toHaveLength(1));
  // Learning the directory is not a move.
  rerender({ dir: '/repo' });
  expect(result.current.modelEntries[0].reasoning).toEqual(['high']);
  vi.mocked(api.sessionModels).mockResolvedValueOnce({ hasProviders: true, models: [
    { provider: 'p', model: 'm', isSessionDefault: true, reasoning: ['high'], isAvailable: false }] });
  await act(async () => result.current.refreshModels());
  rerender({ dir: '/renamed' });
  expect(result.current.modelEntries).toEqual([{ provider: 'p', model: 'm', isSessionDefault: true, isAvailable: true }]);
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
  act(() => result.current.refreshModels());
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
  act(() => result.current.refreshModels());
  expect(api.sessionModels).toHaveBeenLastCalledWith('s1', 'opencode');
});
