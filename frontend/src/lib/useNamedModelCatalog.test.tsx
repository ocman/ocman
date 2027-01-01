// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { api } from './api';
import { useMachinePlatforms } from './useCapabilities';
import { useNamedModelCatalog } from './useNamedModelCatalog';
import { queryClient } from './queryClient';

vi.mock('./api', () => ({ api: { cachedModels: vi.fn() } }));
const { listeners, connects } = vi.hoisted(() => ({ listeners: new Set<(change: { platform: string; directory?: string }) => void>(), connects: new Set<() => void>() }));
vi.mock('./useGlobalEvents', () => ({ onSessionModelsChanged: (cb: (change: { platform: string; directory?: string }) => void) => {
  listeners.add(cb);
  return () => listeners.delete(cb);
}, onSseConnect: (cb: () => void) => {
  connects.add(cb);
  return () => connects.delete(cb);
} }));
vi.mock('./useCapabilities', () => ({ useMachinePlatforms: vi.fn() }));

beforeEach(() => { vi.resetAllMocks(); queryClient.clear(); });

function catalog() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  return renderHook(() => useNamedModelCatalog('/repo', 'box', [{ provider: 'p', model: 'legacy' }]), { wrapper });
}

it('loads each named account without merging identical model IDs or using a native-kind fallback', async () => {
  vi.mocked(useMachinePlatforms).mockReturnValue([
    { id: 'r-box:cnx_work', kind: 'opencode', displayName: 'Work', available: true, capabilities: { modelCatalog: true } },
    { id: 'r-box:cnx_home', kind: 'opencode', displayName: 'Home', available: true, capabilities: { modelCatalog: true } },
    { id: 'r-box:cnx_off', kind: 'opencode', available: false, capabilities: { modelCatalog: true } },
  ] as never);
  vi.mocked(api.cachedModels).mockResolvedValue({ models: { hasProviders: true, models: [
    { platform: 'opencode', provider: 'p', model: 'same' },
    { provider: 'p', model: 'hidden', hidden: true },
    { provider: 'p', model: 'offline', isAvailable: false },
  ] } } as never);
  const { result } = catalog();
  await waitFor(() => expect(result.current.loading).toBe(false));
  expect(result.current.entries.map(({ platform, platformName, model }) => ({ platform, platformName, model }))).toEqual([
    { platform: 'cnx_work', platformName: 'Work', model: 'same' },
    { platform: 'cnx_home', platformName: 'Home', model: 'same' },
  ]);
  expect(api.cachedModels).toHaveBeenCalledTimes(2);
  expect(api.cachedModels).toHaveBeenCalledWith({ directory: '/repo', remoteId: 'box', platform: 'r-box:cnx_work' }, expect.any(AbortSignal));
});

it('keeps legacy catalogs when the owner has no named platforms', () => {
  vi.mocked(useMachinePlatforms).mockReturnValue([]);
  expect(catalog().result.current.entries).toEqual([{ provider: 'p', model: 'legacy' }]);
  expect(api.cachedModels).not.toHaveBeenCalled();
});


it('reads only the account again whose list changed', async () => {
  vi.mocked(useMachinePlatforms).mockReturnValue([
    { id: 'r-box:cnx_work', kind: 'opencode', displayName: 'Work', available: true, capabilities: { modelCatalog: true } },
    { id: 'r-box:cnx_home', kind: 'opencode', displayName: 'Home', available: true, capabilities: { modelCatalog: true } },
  ] as never);
  vi.mocked(api.cachedModels).mockResolvedValue({ models: { hasProviders: true, models: [{ provider: 'p', model: 'old' }] } } as never);
  const { result, unmount } = catalog();
  await waitFor(() => expect(result.current.entries).toHaveLength(2));
  vi.mocked(api.cachedModels).mockResolvedValue({ models: { hasProviders: true, models: [{ provider: 'p', model: 'new' }] } } as never);
  act(() => { for (const cb of listeners) cb({ platform: 'r-box:cnx_work', directory: '/repo' }); });
  await waitFor(() => expect(result.current.entries.map((entry) => entry.model)).toEqual(['new', 'old']));

  // A change announced while the event stream was down is not sent again.
  act(() => { for (const cb of connects) cb(); });
  await waitFor(() => expect(result.current.entries.map((entry) => entry.model)).toEqual(['new', 'new']));
  unmount();
  expect(listeners.size + connects.size).toBe(0);
});
