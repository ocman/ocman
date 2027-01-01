// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api, type PrepareSessionResponse } from '../../lib/api';
import { cacheNewSessionCatalog, getNewSessionCatalog } from '../../lib/newSessionCatalogCache';
import { useDraftCatalog } from './useDraftCatalog';
import { loadProjectSettings } from '../../lib/projectSettingsCache';

vi.mock('../../lib/api', () => ({ api: { prepareSession: vi.fn(), cachedModels: vi.fn() } }));
const { listeners, connects } = vi.hoisted(() => ({ listeners: new Set<(change: { platform: string; directory?: string }) => void>(), connects: new Set<() => void>() }));
vi.mock('../../lib/useGlobalEvents', () => ({
  onSessionModelsChanged: (cb: (change: { platform: string; directory?: string }) => void) => {
    listeners.add(cb);
    return () => listeners.delete(cb);
  },
  onSseConnect: (cb: () => void) => {
    connects.add(cb);
    return () => connects.delete(cb);
  },
}));
vi.mock('../../lib/projectSettingsCache', () => ({ loadProjectSettings: vi.fn(async () => ({ models: [], off: false })) }));

const selected: PrepareSessionResponse = {
  platform: 'opencode', agents: [], commands: [], liveConnection: true,
  models: { hasProviders: true, models: [{ provider: 'openai', model: 'gpt', platform: 'opencode' }] },
};
const full: PrepareSessionResponse = {
  ...selected, models: { hasProviders: true, models: [...selected.models.models, { provider: 'anthropic', model: 'sonnet', platform: 'claudecode' }] },
};

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: Error) => void;
  const promise = new Promise<T>((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}

beforeEach(() => { vi.clearAllMocks(); localStorage.clear(); vi.mocked(api.cachedModels).mockRejectedValue(new Error('nothing cached')); vi.mocked(loadProjectSettings).mockResolvedValue({ models: [], off: false, defaultAgent: '' }); });

describe('independent draft catalogs', () => {
  it.each([undefined, 'local', 'box'])('prepares a saved named-account default on its owner: %s', async (remoteId) => {
    const platform = !remoteId || remoteId === 'local' ? 'cnx_work' : 'r-box:cnx_work';
    vi.mocked(loadProjectSettings).mockResolvedValue({ models: [], off: false, defaultAgent: '', defaults: { model: 'cnx_work:openai/gpt', agent: '', worktree: '' } });
    vi.mocked(api.prepareSession).mockImplementation(async (target) => ({ ...selected, platform: target.platform || 'cnx_home', additionalModels: false }));
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo', remoteId }, 'key', 'request'));
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    expect(api.prepareSession).toHaveBeenLastCalledWith({ directory: '/repo', remoteId, platform, selectedOnly: true }, expect.any(AbortSignal));
    expect(result.current.catalog?.projectDefaultModel).toBe('cnx_work:openai/gpt');
  });

  it('does not turn an optional failure into a submission failure', async () => {
    vi.mocked(api.prepareSession).mockImplementation((target) => target.selectedOnly ? Promise.resolve(selected) : Promise.reject(new Error('sibling offline')));
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo' }, 'key', 'request'));
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    expect(result.current.catalogError).toBe('');
    expect(result.current.catalog?.models.models).toHaveLength(1);
  });

  it('refuses inventory returned for another account even on the same route', async () => {
    vi.mocked(api.prepareSession).mockImplementation((target) => target.selectedOnly ? Promise.resolve(selected)
      : Promise.resolve({ ...full, platform: 'another-account' }));
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo' }, 'key', 'request'));
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    expect(result.current.catalog?.models.models).toHaveLength(1);
    expect(result.current.catalog?.platform).toBe('opencode');
  });

  it('cancels old inventory and refuses late results after changing owner', async () => {
    const old = deferred<PrepareSessionResponse>();
    const next = { ...selected, platform: 'r-box:opencode' };
    vi.mocked(api.prepareSession).mockImplementation((target) => target.remoteId === 'box' ? Promise.resolve(next)
      : target.selectedOnly ? Promise.resolve(selected) : old.promise);
    const { result, rerender } = renderHook(({ owner }) => useDraftCatalog({ directory: '/repo', remoteId: owner }, owner, owner), { initialProps: { owner: 'local' } });
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    const signal = vi.mocked(api.prepareSession).mock.calls[1][1];
    rerender({ owner: 'box' });
    await waitFor(() => expect(result.current.catalog?.platform).toBe('r-box:opencode'));
    await act(async () => old.resolve(full));
    expect(signal?.aborted).toBe(true);
    expect(result.current.catalog?.platform).toBe('r-box:opencode');
    expect(result.current.catalog?.models.models).toHaveLength(1);
  });

  it('ignores stale empty cached catalogs while fetching and does not persist empty model lists', async () => {
    const empty: PrepareSessionResponse = {
      platform: 'cnx_agy', agents: [], commands: [], liveConnection: true,
      models: { hasProviders: true, models: [] },
    };
    cacheNewSessionCatalog('agy-key', empty);
    const pending = deferred<PrepareSessionResponse>();
    vi.mocked(api.prepareSession).mockReturnValueOnce(pending.promise);
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo', platform: 'cnx_agy' }, 'agy-key', 'req-1'));
    // While fetching, a stale empty cache must not masquerade as a ready catalog.
    expect(result.current.catalog).toBeUndefined();
    expect(result.current.catalogReady).toBe(false);

    await act(async () => pending.resolve({ ...empty, additionalModels: false }));
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    expect(result.current.catalog?.models.models).toHaveLength(0);
    // Empty responses are not cached for future opens.
    localStorage.clear();
    const pending2 = deferred<PrepareSessionResponse>();
    vi.mocked(api.prepareSession).mockReturnValueOnce(pending2.promise);
    renderHook(() => useDraftCatalog({ directory: '/repo', platform: 'cnx_agy' }, 'agy-key-2', 'req-2'));
    await act(async () => pending2.resolve({ ...empty, additionalModels: false }));
    await waitFor(() => expect(api.prepareSession).toHaveBeenCalledTimes(2));
    expect(getNewSessionCatalog('agy-key-2')).toBeUndefined();
  });

  it('invalidates previously cached choices when authoritative discovery settles empty', async () => {
    cacheNewSessionCatalog('stale-key', selected);
    const empty: PrepareSessionResponse = {
      platform: 'opencode', agents: [], commands: [], liveConnection: true,
      models: { hasProviders: true, models: [] }, additionalModels: false,
    };
    vi.mocked(api.prepareSession).mockResolvedValueOnce(empty);
    const first = renderHook(() => useDraftCatalog({ directory: '/repo', platform: 'opencode' }, 'stale-key', 'req-1'));
    await waitFor(() => expect(first.result.current.catalogReady).toBe(true));
    expect(getNewSessionCatalog('stale-key')).toBeUndefined();
    first.unmount();

    const pending = deferred<PrepareSessionResponse>();
    vi.mocked(api.prepareSession).mockReturnValueOnce(pending.promise);
    const reopened = renderHook(() => useDraftCatalog({ directory: '/repo', platform: 'opencode' }, 'stale-key', 'req-2'));
    expect(reopened.result.current.catalog).toBeUndefined();
    reopened.unmount();
  });

  it('keeps cached selected models when optional inventory settles empty for the same platform', async () => {
    const optional = deferred<PrepareSessionResponse>();
    const emptyInventory: PrepareSessionResponse = {
      platform: 'opencode', agents: [], commands: [], liveConnection: true,
      models: { hasProviders: true, models: [] },
    };
    vi.mocked(api.prepareSession).mockImplementation((target) => target.selectedOnly ? Promise.resolve(selected) : optional.promise);
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo' }, 'opt-key', 'req-1'));
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    expect(getNewSessionCatalog('opt-key')?.models.models).toHaveLength(1);

    await act(async () => optional.resolve(emptyInventory));
    await waitFor(() => expect(result.current.catalog?.models.models).toHaveLength(0));
    expect(getNewSessionCatalog('opt-key')?.models.models).toHaveLength(1);
  });

});

describe('the cached list shown while a draft is prepared', () => {
  const cachedList = (model: string): PrepareSessionResponse => ({
    platform: 'opencode', agents: [], commands: [], liveConnection: false, defaultModel: '',
    models: { hasProviders: false, models: [{ provider: 'openai', model, platform: 'opencode', isAvailable: false }] },
  });
  const models = (catalog?: PrepareSessionResponse) => catalog?.models.models.map((m) => m.model);

  it('fills the picker without opening the submission gate, and follows a changed list', async () => {
    const preparing = deferred<PrepareSessionResponse>();
    let model = 'cached';
    vi.mocked(api.cachedModels).mockImplementation(async () => cachedList(model));
    let answer = () => Promise.reject<PrepareSessionResponse>(new Error('offline'));
    vi.mocked(api.prepareSession).mockImplementation((target) => target.modelsOnly ? answer() : preparing.promise);
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo' }, 'key', 'request'));
    await waitFor(() => expect(models(result.current.catalog)).toEqual(['cached']));
    expect(result.current.catalog?.models.models[0].isAvailable).toBe(true);
    expect(result.current.catalogReady).toBe(false);
    expect(result.current.defaultCatalog).toBeUndefined();

    model = 'changed';
    act(() => { for (const cb of listeners) cb({ platform: 'opencode', directory: '/elsewhere' }); });
    act(() => { for (const cb of listeners) cb({ platform: 'opencode', directory: '/repo' }); });
    await waitFor(() => expect(models(result.current.catalog)).toEqual(['changed']));

    await act(async () => preparing.resolve({ ...selected, additionalModels: false }));
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    // The cache could not be read again: the newer list stays until it can.
    expect(api.prepareSession).toHaveBeenLastCalledWith(expect.objectContaining({ modelsOnly: true }), expect.any(AbortSignal));
    expect(models(result.current.catalog)).toEqual(['changed']);
    expect(models(result.current.defaultCatalog)).toEqual(['gpt']);

    answer = () => Promise.resolve(cachedList('reread'));
    act(() => { for (const cb of connects) cb(); });
    await waitFor(() => expect(models(result.current.catalog)).toEqual(['reread']));
  });

  it('reads the other platforms again when one of their lists changed', async () => {
    let inventory = selected;
    vi.mocked(api.prepareSession).mockImplementation((target) => Promise.resolve(target.selectedOnly ? selected : inventory));
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo' }, 'key', 'request'));
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    expect(result.current.catalog?.models.models).toHaveLength(1);
    inventory = full;
    act(() => { for (const cb of listeners) cb({ platform: 'claudecode', directory: '/repo' }); });
    await waitFor(() => expect(result.current.catalog?.models.models).toHaveLength(2));
    // Only preparing reads the platforms; the picker reads the backend's cache.
    expect(vi.mocked(api.prepareSession).mock.calls.slice(1).map(([target]) => target)).toEqual([
      { directory: '/repo', platform: 'opencode', modelsOnly: true }, { directory: '/repo', platform: 'opencode', modelsOnly: true },
    ]);
  });

  it('follows a changed list of a prepared named account without changing its defaults', async () => {
    const named = { ...selected, platform: 'cnx_work', additionalModels: false, defaultModel: 'openai/gpt' };
    let list = named;
    vi.mocked(api.prepareSession).mockImplementation(async (target) => target.modelsOnly ? list : named);
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo', platform: 'cnx_work' }, 'key', 'request'));
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    expect(api.prepareSession).toHaveBeenCalledTimes(1);
    const defaults = result.current.defaultCatalog;

    list = { ...named, defaultModel: '', models: { hasProviders: true, models: [{ provider: 'openai', model: 'next' }] } };
    act(() => { for (const cb of listeners) cb({ platform: 'cnx_work', directory: '/repo' }); });
    await waitFor(() => expect(models(result.current.catalog)).toEqual(['next']));
    expect(api.prepareSession).toHaveBeenLastCalledWith({ directory: '/repo', platform: 'cnx_work', modelsOnly: true, selectedOnly: true }, expect.any(AbortSignal));
    expect(result.current.catalog?.defaultModel).toBe('openai/gpt');
    expect(result.current.defaultCatalog).toBe(defaults);
    expect(result.current.catalogReady).toBe(true);

    list = { ...list, models: { hasProviders: true, models: [{ provider: 'openai', model: 'reconnected' }] } };
    act(() => { for (const cb of connects) cb(); });
    await waitFor(() => expect(models(result.current.catalog)).toEqual(['reconnected']));
  });

  it('keeps the newest list when two rereads finish out of order', async () => {
    const reads: ((value: PrepareSessionResponse) => void)[] = [];
    vi.mocked(api.prepareSession).mockImplementation((target) => target.modelsOnly
      ? new Promise((resolve) => { reads.push(resolve); }) : Promise.resolve({ ...selected, additionalModels: false }));
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo' }, 'key', 'request'));
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    for (let i = 0; i < 2; i++) act(() => { for (const cb of listeners) cb({ platform: 'opencode', directory: '/repo' }); });
    await act(async () => reads[1](cachedList('newer')));
    await act(async () => reads[0](cachedList('older')));
    expect(models(result.current.catalog)).toEqual(['newer']);
  });

  it('keeps the reconnect preview when the first one answers later', async () => {
    const reads: ((value: PrepareSessionResponse) => void)[] = [];
    vi.mocked(api.prepareSession).mockReturnValue(new Promise(() => {}));
    vi.mocked(api.cachedModels).mockImplementation(() => new Promise((resolve) => { reads.push(resolve); }));
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo' }, 'key', 'request'));
    act(() => { for (const cb of connects) cb(); });
    await act(async () => reads[1](cachedList('newer')));
    await act(async () => reads[0](cachedList('older')));
    expect(models(result.current.catalog)).toEqual(['newer']);
  });

  it('follows a changed list while a saved setup is prepared again', async () => {
    cacheNewSessionCatalog('key', { ...selected, defaultModel: 'openai/gpt' });
    const settings = deferred<Awaited<ReturnType<typeof loadProjectSettings>>>();
    vi.mocked(loadProjectSettings).mockReturnValue(settings.promise);
    const preparing = deferred<PrepareSessionResponse>();
    vi.mocked(api.prepareSession).mockImplementation((target) => target.modelsOnly ? Promise.resolve(cachedList('changed')) : preparing.promise);
    const { result } = renderHook(() => useDraftCatalog({ directory: '/repo' }, 'key', 'request'));
    expect(models(result.current.catalog)).toEqual(['gpt']);
    act(() => { for (const cb of listeners) cb({ platform: 'opencode', directory: '/repo' }); });
    await waitFor(() => expect(models(result.current.catalog)).toEqual(['changed']));
    expect(api.prepareSession).toHaveBeenLastCalledWith({ directory: '/repo', platform: 'opencode', modelsOnly: true }, expect.any(AbortSignal));
    expect(result.current.catalogReady).toBe(false);
    expect(models(result.current.defaultCatalog)).toEqual(['gpt']);
    expect(result.current.catalog?.defaultModel).toBe('openai/gpt');

    // The platform answered before the change, and finishes preparing after it.
    const reread = deferred<PrepareSessionResponse>();
    vi.mocked(api.prepareSession).mockReturnValue(reread.promise);
    await act(async () => { preparing.resolve({ ...selected, defaultModel: 'openai/prepared', additionalModels: false }); });
    expect(models(result.current.catalog)).toEqual(['changed']);
    await act(async () => { settings.resolve({ models: [], off: false, defaultAgent: '' }); });
    await waitFor(() => expect(result.current.catalogReady).toBe(true));
    expect(models(result.current.catalog)).toEqual(['changed']);
    expect(result.current.catalog?.defaultModel).toBe('openai/prepared');
    expect(models(result.current.defaultCatalog)).toEqual(['gpt']);

    await act(async () => reread.resolve(cachedList('newest')));
    expect(models(result.current.catalog)).toEqual(['newest']);
  });

  it('stays empty when the backend cannot answer', async () => {
    vi.mocked(api.prepareSession).mockReturnValue(new Promise(() => {}));
    const { result, unmount } = renderHook(() => useDraftCatalog({ directory: '/repo' }, 'key', 'request'));
    await act(async () => {});
    expect(result.current.catalog).toBeUndefined();
    unmount();
    expect(listeners.size + connects.size).toBe(0);
  });
});
