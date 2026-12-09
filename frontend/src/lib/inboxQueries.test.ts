// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createElement, type ReactNode } from 'react';
import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider, type InfiniteData } from '@tanstack/react-query';
import { api, type InboxItem, type InboxResponse } from './api';
import { mergeArchivedHead, setArchivedInboxPin, useArchivedInbox, useArchivedInboxRefresh, useInboxItem } from './inboxQueries';
import { inboxEventRefresh } from './queries';
import { useBetaFeatures } from './betaFeatures';

vi.mock('./api', () => ({ api: { inbox: vi.fn(), archivedInbox: vi.fn(), inboxItem: vi.fn() } }));

const row = (id: string, archivedAt: number, remoteId = 'local'): InboxItem => ({ id, title: id, body: 'body', createdAt: 1, archivedAt, remoteId });
type Pages = InfiniteData<InboxResponse, string | undefined>;
const ids = (data?: Pages) => data?.pages.map((page) => page.items.map((item) => item.id));

describe('archived inbox queries', () => {
  let client: QueryClient;
  const wrapper = ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children);
  const pages: Record<string, InboxResponse> = {
    first: { items: [row('d', 4), row('c', 3)], nextCursor: 'c1', unreadTotal: 0 },
    c1: { items: [row('b', 2), row('a', 1)], unreadTotal: 0 },
  };

  beforeEach(() => {
    useBetaFeatures.setState({ factory: true });
    client = new QueryClient({ defaultOptions: { queries: { retry: false, notifyOnChangeProps: 'all' } } });
    vi.mocked(api.archivedInbox).mockImplementation(async (before) => pages[before ?? 'first']);
    vi.mocked(api.inbox).mockResolvedValue({ items: [], unreadTotal: 0 });
  });
  afterEach(() => client.clear());

  async function browseTwoPages() {
    const hook = renderHook(({ enabled }) => useArchivedInbox(enabled), { wrapper, initialProps: { enabled: true } });
    await waitFor(() => expect(hook.result.current.isSuccess).toBe(true));
    await hook.result.current.fetchNextPage();
    await waitFor(() => expect(hook.result.current.data?.pages).toHaveLength(2));
    vi.mocked(api.archivedInbox).mockClear();
    return hook;
  }

  it('refreshes a deeply browsed archive with one request on an inbox event', async () => {
    const { result } = await browseTwoPages();
    vi.mocked(api.archivedInbox).mockResolvedValueOnce({ items: [row('new', 9), row('d', 4, 'local')], nextCursor: 'x', unreadTotal: 0 });
    inboxEventRefresh(client)();
    await waitFor(() => expect(ids(result.current.data)).toEqual([['new', 'd', 'c'], ['b', 'a']]));
    expect(vi.mocked(api.archivedInbox).mock.calls.map(([before]) => before)).toEqual([undefined]);
  });

  it('keeps the loaded rows and reports a failed refresh until one succeeds', async () => {
    const { result } = await browseTwoPages();
    vi.mocked(api.archivedInbox).mockRejectedValueOnce(new Error('offline'));
    inboxEventRefresh(client)();
    await waitFor(() => expect(useArchivedInboxRefresh.getState().failed).toBe(client));
    expect(ids(result.current.data)).toEqual([['d', 'c'], ['b', 'a']]);
    inboxEventRefresh(client)();
    await waitFor(() => expect(useArchivedInboxRefresh.getState().failed).toBeNull());
  });

  it('drops a hidden archive on an inbox event so it reopens at the first page', async () => {
    const { result, rerender } = await browseTwoPages();
    rerender({ enabled: false });
    inboxEventRefresh(client)();
    await waitFor(() => expect(client.getQueryData(['inbox', 'archived'])).toBeUndefined());
    expect(api.archivedInbox).not.toHaveBeenCalled();
    rerender({ enabled: true });
    await waitFor(() => expect(ids(result.current.data)).toEqual([['d', 'c']]));
    expect(api.archivedInbox).toHaveBeenCalledTimes(1);
  });

  it('merges a fresh first page without moving later cursors', () => {
    const data: Pages = { pages: [pages.first, pages.c1], pageParams: [undefined, 'c1'] };
    const merged = mergeArchivedHead(data, { items: [row('e', 5), { ...row('d', 4), pinned: true }, row('c2', 3, 'laptop')], unreadTotal: 0 });
    expect(ids(merged)).toEqual([['e', 'd', 'c2', 'c'], ['b', 'a']]);
    expect(merged.pages[0].items[1].pinned).toBe(true);
    expect(merged.pages[0].nextCursor).toBe('c1');
    expect(mergeArchivedHead(data, { items: [row('d', 4)], unreadTotal: 0 }).pages[0].items).toHaveLength(2);
  });

  it('orders new rows by archive time, then message ID, then machine', () => {
    const data: Pages = { pages: [{ items: [row('m', 5, 'b')], unreadTotal: 0 }], pageParams: [undefined] };
    const fresh = [row('m', 5, 'a'), row('m', 5, 'c'), row('z', 5), row('a', 5), { ...row('none', 0), archivedAt: undefined }];
    const merged = mergeArchivedHead(data, { items: fresh, unreadTotal: 0 });
    expect(merged.pages[0].items.map((item) => `${item.remoteId}:${item.id}`)).toEqual(['local:z', 'c:m', 'b:m', 'a:m', 'local:a', 'local:none']);
  });

  it('restarts browsing when the machines left out of the archive change', () => {
    const partial: Pages = { pages: [{ items: [row('d', 4)], unavailableRemotes: ['laptop'], unreadTotal: 0 }], pageParams: [undefined] };
    const recovered = { items: [row('e', 5, 'laptop'), row('d', 4)], nextCursor: 'r1', unreadTotal: 0 };
    expect(mergeArchivedHead(partial, recovered)).toEqual({ pages: [recovered], pageParams: [undefined] });
    const same = { ...recovered, unavailableRemotes: ['laptop'] };
    expect(mergeArchivedHead(partial, same).pages[0].nextCursor).toBeUndefined();
  });

  it('pins a message on any loaded archive page', () => {
    client.setQueryData<Pages>(['inbox', 'archived'], { pages: [pages.first, pages.c1], pageParams: [undefined, 'c1'] });
    setArchivedInboxPin(client, { id: 'a', remoteId: 'local', pinned: true });
    expect(client.getQueryData<Pages>(['inbox', 'archived'])?.pages[1].items[1]).toMatchObject({ id: 'a', pinned: true });
    setArchivedInboxPin(client, { id: 'a', remoteId: 'local', pinned: false });
    expect(client.getQueryData<Pages>(['inbox', 'archived'])?.pages[1].items[1].pinnedAt).toBeUndefined();
  });

  it('reads one linked message by owner and ID', async () => {
    vi.mocked(api.inboxItem).mockResolvedValue(row('x:y', 1, 'laptop'));
    const { result } = renderHook(() => useInboxItem('laptop:x:y'), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(vi.mocked(api.inboxItem).mock.calls[0].slice(0, 2)).toEqual(['laptop', 'x:y']);
    renderHook(() => useInboxItem(null), { wrapper });
    expect(api.inboxItem).toHaveBeenCalledTimes(1);
  });
});
