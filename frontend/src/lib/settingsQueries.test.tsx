// @vitest-environment jsdom
import type { ReactNode } from 'react';
import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { api } from './api';
import { useHostCapabilities } from './settingsQueries';

let client: QueryClient;
const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;

beforeEach(() => { client = new QueryClient({ defaultOptions: { queries: { retry: false } } }); });
afterEach(() => vi.restoreAllMocks());

it('reads only the host entries from the capabilities response', async () => {
  vi.spyOn(api, 'capabilities').mockResolvedValue({ platforms: [] } as never);
  const { result } = renderHook(() => useHostCapabilities(), { wrapper });
  await waitFor(() => expect(result.current.data).toEqual([]));
});
