import { useInfiniteQuery, type InfiniteData } from '@tanstack/react-query';
import { api, type InboxResponse } from './api';
import { withDeadline } from './coalescedRefresh';
import { useBetaFeatures } from './betaFeatures';
import { withoutFactoryInbox } from './betaInbox';
import { INBOX_TIMEOUT_MS } from './queries';

/**
 * Archived messages, read one page at a time. The archive grows without
 * bound (every resolved permission lands here), so it is never fetched
 * whole and does not poll; inbox events refresh the loaded pages.
 */
export function useArchivedInbox(enabled: boolean) {
  const factory = useBetaFeatures((s) => s.factory);
  return useInfiniteQuery<InboxResponse, Error, InfiniteData<InboxResponse, string | undefined>, string[], string | undefined>({
    queryKey: ['inbox', 'archived'],
    queryFn: ({ pageParam, signal }) => withDeadline(INBOX_TIMEOUT_MS, (deadline) => api.archivedInbox(pageParam, deadline), signal),
    initialPageParam: undefined,
    getNextPageParam: (page) => page.nextCursor || undefined,
    enabled,
    select: factory ? undefined : (data) => ({ ...data, pages: data.pages.map(withoutFactoryInbox) }),
  });
}
