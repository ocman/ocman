// @vitest-environment jsdom
import { describe, it, expect, vi, afterEach } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { api, type InboxItem, type InboxResponse } from './api';
import { useArchiveInboxItems, usePinInboxItem } from './queries';

function makeItem(id: string, overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id,
    remoteId: 'local',
    kind: 'notice',
    title: `Item ${id}`,
    body: 'body',
    createdAt: 1000,
    ...overrides,
  } as InboxItem;
}

describe('Inbox surgical optimistic rollback', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('does not restore an archived item when an overlapping pin mutation fails', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    // Keep the inbox query fresh so onSettled invalidation doesn't race a real fetch.
    const invalidateSpy = vi.spyOn(client, 'invalidateQueries').mockResolvedValue();
    client.setQueryData<InboxResponse>(['inbox'], {
      items: [
        makeItem('a', { pinned: false, createdAt: 2000 }),
        makeItem('b', { pinned: false, createdAt: 1000 }),
      ],
      unreadCount: 2,
    });

    let rejectPin!: (err: Error) => void;
    vi.spyOn(api, 'pinInboxItem').mockImplementation(
      () => new Promise((_, reject) => { rejectPin = reject; }),
    );
    vi.spyOn(api, 'archiveInboxItems').mockResolvedValue({ ok: true });

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => ({
      pin: usePinInboxItem(),
      archive: useArchiveInboxItems(),
    }), { wrapper });

    // Start pinning item 'a' (optimistically pinned).
    act(() => {
      result.current.pin.mutate({ id: 'a', remoteId: 'local', pinned: true });
    });
    expect(client.getQueryData<InboxResponse>(['inbox'])?.items.find((i) => i.id === 'a')?.pinned).toBe(true);

    // Meanwhile, archive item 'b' succeeds and removes 'b' from the cache.
    await act(async () => {
      await result.current.archive.mutateAsync([{ id: 'b', remoteId: 'local' }]);
    });
    expect(client.getQueryData<InboxResponse>(['inbox'])?.items.map((i) => i.id)).toEqual(['a']);

    // Now the pin on 'a' fails: 'a' must roll back to unpinned, while 'b' stays archived!
    await act(async () => {
      rejectPin(new Error('network error'));
      await Promise.resolve();
    });

    const finalItems = client.getQueryData<InboxResponse>(['inbox'])?.items ?? [];
    expect(finalItems.map((i) => i.id)).toEqual(['a']);
    expect(finalItems[0].pinned).toBe(false);
    invalidateSpy.mockRestore();
  });
});
