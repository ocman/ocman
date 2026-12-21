// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { api, type SessionModelsResponse } from '../../lib/api';
import { clearModelCatalogCache } from '../../lib/modelCatalogCache';
import { queryClient } from '../../lib/queryClient';
import { useModelCatalog } from './useModelCatalog';

const { listeners } = vi.hoisted(() => ({ listeners: new Set<(sessionId: string) => void>() }));
vi.mock('../../lib/api', () => ({ api: { models: vi.fn(), sessionModels: vi.fn(), addFavorite: vi.fn(), removeFavorite: vi.fn() } }));
vi.mock('../../lib/useGlobalEvents', () => ({
  onSessionModelsChanged: (cb: (sessionId: string) => void) => {
    listeners.add(cb);
    return () => listeners.delete(cb);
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
});
