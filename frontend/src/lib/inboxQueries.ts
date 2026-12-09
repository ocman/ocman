import { useInfiniteQuery, useQuery, type InfiniteData, type QueryClient } from '@tanstack/react-query';
import { create } from 'zustand';
import { api, type InboxItem, type InboxResponse } from './api';
import { withDeadline } from './coalescedRefresh';
import { eventRefresh } from './eventRefresh';
import { useBetaFeatures } from './betaFeatures';
import { withoutFactoryInbox } from './betaInbox';

/** Bounds one inbox request so a stalled fetch cannot freeze later refreshes. */
export const INBOX_TIMEOUT_MS = 20_000;

const archivedKey = ['inbox', 'archived'];
type ArchivePages = InfiniteData<InboxResponse, string | undefined>;
const itemKey = (item: InboxItem) => `${item.remoteId}:${item.id}`;
const newestFirst = (a: InboxItem, b: InboxItem) => (b.archivedAt ?? 0) - (a.archivedAt ?? 0)
  || (a.id === b.id ? 0 : a.id < b.id ? 1 : -1)
  || (a.remoteId === b.remoteId ? 0 : a.remoteId < b.remoteId ? 1 : -1);

/** The client whose last event refresh of a shown archive failed; its rows stay as last loaded. */
export const useArchivedInboxRefresh = create<{ failed: QueryClient | null }>(() => ({ failed: null }));
const settleRefresh = (client: QueryClient, failed: boolean) => useArchivedInboxRefresh.setState((state) =>
  failed ? { failed: client } : { failed: state.failed === client ? null : state.failed });

/**
 * Archived messages, most recently archived first, read one page at a time. The archive grows without
 * bound (every resolved permission lands here), so it is never fetched
 * whole, and nothing refetches every loaded page: see archivedInboxRefresh.
 */
export function useArchivedInbox(enabled: boolean) {
  const factory = useBetaFeatures((s) => s.factory);
  return useInfiniteQuery<InboxResponse, Error, ArchivePages, string[], string | undefined>({
    queryKey: archivedKey,
    queryFn: ({ pageParam, signal }) => withDeadline(INBOX_TIMEOUT_MS, (deadline) => api.archivedInbox(pageParam, deadline), signal),
    initialPageParam: undefined,
    getNextPageParam: (page) => page.nextCursor || undefined,
    enabled,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    select: factory ? undefined : (data) => ({ ...data, pages: data.pages.map(withoutFactoryInbox) }),
  });
}

/**
 * Inbox events cost one request however deep the archive was browsed. Items
 * are archived once and listed by archive time, so new ones only appear at
 * the start: a shown archive merges a fresh first page into the loaded rows,
 * and a hidden one is dropped so showing it again starts from the first page.
 */
export function archivedInboxRefresh(client: QueryClient) {
  return eventRefresh(async () => {
    const query = client.getQueryCache().find({ queryKey: archivedKey, exact: true });
    if (!query?.state.data) return;
    if (!query.isActive()) {
      await client.resetQueries({ queryKey: archivedKey, exact: true });
      settleRefresh(client, false);
      return;
    }
    await query.promise?.catch(() => {});
    let fresh: InboxResponse;
    try {
      fresh = await withDeadline(INBOX_TIMEOUT_MS, (deadline) => api.archivedInbox(undefined, deadline));
    } catch {
      settleRefresh(client, true);
      return;
    }
    // A page appended meanwhile was built from older data; merge after it.
    await query.promise?.catch(() => {});
    client.setQueryData<ArchivePages>(archivedKey, (data) => data && mergeArchivedHead(data, fresh));
    settleRefresh(client, false);
  });
}

/**
 * The fresh first page holds only new arrivals and rows of the loaded first
 * page, so new rows join that page and the later cursors stay valid. When the
 * machines left out of the archive change, the loaded pages describe another
 * set of owners, so browsing restarts from the fresh page and its cursor.
 */
export function mergeArchivedHead(data: ArchivePages, fresh: InboxResponse): ArchivePages {
  const omitted = (pages: InboxResponse[]) => [...new Set(pages.flatMap((page) => page.unavailableRemotes ?? []))].sort().join('\n');
  if (omitted(data.pages) !== omitted([fresh])) return { pages: [fresh], pageParams: [undefined] };
  const latest = new Map(fresh.items.map((item) => [itemKey(item), item]));
  const pages = data.pages.map((page) => ({ ...page, items: page.items.map((item) => latest.get(itemKey(item)) ?? item) }));
  const loaded = new Set(pages.flatMap((page) => page.items.map(itemKey)));
  const added = fresh.items.filter((item) => !loaded.has(itemKey(item)));
  if (added.length && pages[0]) pages[0] = { ...pages[0], items: [...added, ...pages[0].items].sort(newestFirst) };
  return { ...data, pages };
}

/** Applies a pin change to every loaded archive page. */
export function setArchivedInboxPin(client: QueryClient, { id, remoteId, pinned }: Pick<InboxItem, 'id' | 'remoteId'> & { pinned: boolean }) {
  client.setQueryData<ArchivePages>(archivedKey, (data) => data && {
    ...data,
    pages: data.pages.map((page) => ({
      ...page,
      items: page.items.map((item) => item.id === id && item.remoteId === remoteId ? { ...item, pinned, pinnedAt: pinned ? Date.now() : undefined } : item),
    })),
  });
}

/**
 * One message by its `remoteId:id` key, for a link to an archived message
 * that is not on a loaded page.
 */
export function useInboxItem(key: string | null) {
  const split = key?.indexOf(':') ?? -1;
  return useQuery<InboxItem>({
    queryKey: ['inbox', 'item', key],
    queryFn: ({ signal }) => withDeadline(INBOX_TIMEOUT_MS, (deadline) => api.inboxItem(key!.slice(0, split), key!.slice(split + 1), deadline), signal),
    enabled: split > 0,
    retry: false,
  });
}
