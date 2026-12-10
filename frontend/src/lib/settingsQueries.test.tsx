// @vitest-environment jsdom
import type { ReactNode } from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { api } from './api';
import { useHostCapabilities } from './settingsQueries';
import { usePluginPages } from './pluginPages';
import { usePluginNotices } from './pluginNotices';

let client: QueryClient;
const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;

beforeEach(() => { client = new QueryClient({ defaultOptions: { queries: { retry: false } } }); });
afterEach(() => { vi.restoreAllMocks(); vi.useRealTimers(); });

it('reads only the host entries from the capabilities response', async () => {
  vi.spyOn(api, 'capabilities').mockResolvedValue({ platforms: [] } as never);
  const { result } = renderHook(() => useHostCapabilities(), { wrapper });
  await waitFor(() => expect(result.current.data).toEqual([]));
});

it.each([true, false, null])('keeps discovering remote hosts unless none are enabled (%s)', async (hasEnabledRemotes) => {
  vi.useFakeTimers();
  const capabilities = vi.spyOn(api, 'capabilities').mockResolvedValue({ platforms: [], hasEnabledRemotes });
  renderHook(() => useHostCapabilities(), { wrapper });
  await act(async () => { await vi.advanceTimersByTimeAsync(10_100); });
  expect(capabilities).toHaveBeenCalledTimes(hasEnabledRemotes === false ? 1 : 2);
});

it('stops polling plugin endpoints for a disconnected remote and resumes after rediscovery', async () => {
  vi.useFakeTimers();
  let online = true;
  const requests = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
    const url = new URL(String(input), 'http://localhost');
    const remote = url.searchParams.get('ownerId') === 'remote';
    if (url.pathname === '/api/capabilities') {
      const hosts = (online ? ['local', 'remote'] : ['local']).map(remoteId => ({ remoteId, pluginManagement: true }));
      return Response.json({ platforms: [], hosts, hasEnabledRemotes: true });
    }
    if (remote && !online) return Response.json({}, { status: 503 });
    return Response.json(url.pathname.endsWith('/pages') ? [] : {});
  });
  const count = (endpoint: string, owner: string) => requests.mock.calls.filter(([url]) => url === `/api/plugins/${endpoint}?ownerId=${owner}`).length;
  const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });

  renderHook(() => { usePluginPages(); usePluginNotices(); }, { wrapper });
  await advance(100);
  expect(count('pages', 'remote')).toBe(1);
  expect(count('notices', 'remote')).toBe(1);
  online = false;
  await advance(10_000);
  const paused = ['pages', 'notices'].map(endpoint => count(endpoint, 'remote'));
  const localNotices = count('notices', 'local');
  await advance(31_000);
  expect(['pages', 'notices'].map(endpoint => count(endpoint, 'remote'))).toEqual(paused);
  expect(count('notices', 'local')).toBeGreaterThan(localNotices);
  online = true;
  await advance(10_000);
  expect(count('pages', 'remote')).toBeGreaterThan(paused[0]);
  expect(count('notices', 'remote')).toBeGreaterThan(paused[1]);
});
