/**
 * TanStack Query hooks for shared data fetching.
 *
 * These hooks replace the hand-rolled polling + AbortController patterns
 * in Dashboard, ProjectDetail, and SessionDetail with TanStack Query's
 * built-in dedup, cancellation, stale-while-revalidate, and visibility
 * pausing.
 *
 * The `apiStore` Zustand store remains for mutations, command palette
 * state, sidebar layout, and other non-GET concerns.
 */
import { useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
export * from './factoryQueries';
import { api } from './api';
import { queryClient as appQueryClient } from './queryClient';
import { useActivityScope } from './activityScopes';
import { withDeadline } from './coalescedRefresh';
import { queryEventRefresh } from './queryEventRefresh';
import { pollInterval } from './resilientPolling';
import { readSessionInventory } from './applySessionSnapshot';
import { snapshotPollingDelay } from './snapshotJSON';
import { useBetaFeatures } from './betaFeatures';
import { withoutFactoryInbox } from './betaInbox';
import type {
  Session,
  Project,
  ActivityDay,
  MetricsPerformance,
  AnalyticsOverview,
  DatabaseSizeSample,
  SubscriptionUsageResponse,
  MetricsLog,
  MetricsLogKind,
  PermissionStats,
  ModelUsage,
  HourlyData,
  HourlyTokensByModel,
  InboxResponse,
  InboxItem,
} from './api';

import { INBOX_TIMEOUT_MS, archivedInboxRefresh, setArchivedInboxPin } from './inboxQueries';
import {
  dismissInboxPermission,
  failInboxPermission,
  filterDismissedInbox,
  inboxPermissionKey,
  retireSettledInboxPermissions,
  settleInboxPermission,
  useInboxOptimisticState,
} from './inboxOptimistic';
export { INBOX_TIMEOUT_MS };

export function useInbox(background = false) {
  const factory = useBetaFeatures((s) => s.factory);
  const { dismissed } = useInboxOptimisticState();
  return useQuery<InboxResponse>({
    queryKey: ['inbox'],
    queryFn: async ({ signal }) => {
      const startedAt = Date.now();
      const data = await withDeadline(INBOX_TIMEOUT_MS, (deadline) => api.inbox(deadline), signal);
      retireSettledInboxPermissions(startedAt, data.items);
      return data;
    },
    refetchInterval: pollInterval(10_000),
    refetchIntervalInBackground: background,
    select: (data) => {
      const visible = factory ? data : withoutFactoryInbox(data);
      return filterDismissedInbox(visible, dismissed);
    },
  });
}

/**
 * Refreshes the inbox on server events without cancelling a request in
 * flight: permission ask/resolve pairs arrive milliseconds apart under
 * auto-approve, and the default invalidate aborted each previous fetch
 * (~450 client-cancelled /api/inbox requests a day). A fetch already
 * running (the poll) may predate the event, so it is awaited and followed
 * by one fresh fetch.
 */
export function inboxEventRefresh(client: QueryClient) {
  let schedule = inboxRefreshes.get(client);
  if (!schedule) {
    // The archive has its own bounded refresh instead of replaying every page.
    const active = queryEventRefresh(client, ['inbox'], (query) => query.queryKey[1] !== 'archived').schedule;
    const archive = archivedInboxRefresh(client).schedule;
    schedule = () => { active(); archive(); };
    inboxRefreshes.set(client, schedule);
  }
  return schedule;
}
const inboxRefreshes = new WeakMap<QueryClient, () => void>();

export function useMarkInboxItemRead() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, remoteId }: Pick<InboxItem, 'id' | 'remoteId'>) => api.markInboxItemRead(id, remoteId),
    onMutate: ({ id, remoteId }) => {
      client.setQueryData<InboxResponse>(['inbox'], (data) => data && {
        ...data,
        items: data.items.map((item) => item.id === id && item.remoteId === remoteId ? { ...item, readAt: Date.now() } : item),
      });
    },
    onSettled: inboxEventRefresh(client),
  });
}

function sortInboxItems(items: InboxItem[]): InboxItem[] {
  return [...items].sort((a, b) => Number(Boolean(b.pinned)) - Number(Boolean(a.pinned))
    || (b.pinnedAt ?? 0) - (a.pinnedAt ?? 0)
    || b.createdAt - a.createdAt
    || b.id.localeCompare(a.id)
    || b.remoteId.localeCompare(a.remoteId));
}

export function useMarkInboxItemUnread() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, remoteId }: Pick<InboxItem, 'id' | 'remoteId'>) => api.markInboxItemUnread(id, remoteId),
    onMutate: ({ id, remoteId }) => {
      const existing = client.getQueryData<InboxResponse>(['inbox'])?.items.find((item) => item.id === id && item.remoteId === remoteId);
      const prevReadAt = existing?.readAt;
      client.setQueryData<InboxResponse>(['inbox'], (data) => data && {
        ...data,
        items: data.items.map((item) => item.id === id && item.remoteId === remoteId ? { ...item, readAt: undefined } : item),
      });
      return { prevReadAt };
    },
    onError: (_err, { id, remoteId }, ctx) => {
      if (ctx?.prevReadAt === undefined) return;
      client.setQueryData<InboxResponse>(['inbox'], (data) => data && {
        ...data,
        items: data.items.map((item) => item.id === id && item.remoteId === remoteId ? { ...item, readAt: ctx.prevReadAt } : item),
      });
    },
    onSettled: inboxEventRefresh(client),
  });
}

export function usePinInboxItem() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, remoteId, pinned }: Pick<InboxItem, 'id' | 'remoteId'> & { pinned: boolean }) => api.pinInboxItem(id, remoteId, pinned),
    onMutate: ({ id, remoteId, pinned }) => {
      const existing = client.getQueryData<InboxResponse>(['inbox'])?.items.find((item) => item.id === id && item.remoteId === remoteId);
      const prevPinned = existing?.pinned;
      const prevPinnedAt = existing?.pinnedAt;
      setArchivedInboxPin(client, { id, remoteId, pinned });
      client.setQueryData<InboxResponse>(['inbox'], (data) => data && {
        ...data,
        items: sortInboxItems(
          data.items.map((item) => item.id === id && item.remoteId === remoteId ? { ...item, pinned, pinnedAt: pinned ? Date.now() : undefined } : item),
        ),
      });
      return { prevPinned, prevPinnedAt };
    },
    onError: (_err, { id, remoteId, pinned }, ctx) => {
      setArchivedInboxPin(client, { id, remoteId, pinned: !pinned });
      if (!ctx) return;
      client.setQueryData<InboxResponse>(['inbox'], (data) => data && {
        ...data,
        items: sortInboxItems(
          data.items.map((item) => item.id === id && item.remoteId === remoteId ? { ...item, pinned: ctx.prevPinned, pinnedAt: ctx.prevPinnedAt } : item),
        ),
      });
    },
    onSettled: inboxEventRefresh(client),
  });
}

export function useRespondInboxPermission() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ permission, reply }: { permission: NonNullable<InboxItem['permission']>; reply: 'once' | 'always' | 'reject' }) =>
      api.respondPermission(permission.sessionId, permission.permissionId, reply, permission.platform),
    onMutate: ({ permission }) => {
      dismissInboxPermission(inboxPermissionKey(permission));
    },
    onSuccess: (_result, { permission }) => {
      settleInboxPermission(inboxPermissionKey(permission));
    },
    onError: (_err, { permission }) => {
      failInboxPermission(inboxPermissionKey(permission), 'Could not send your response. Please try again.');
    },
    onSettled: inboxEventRefresh(client),
  });
}

export function useArchiveInboxItems() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (items: Pick<InboxItem, 'id' | 'remoteId'>[]) => api.archiveInboxItems(items),
    onMutate: (items) => {
      const current = client.getQueryData<InboxResponse>(['inbox'])?.items ?? [];
      const removed = current.filter((item) => items.some((selected) => selected.id === item.id && selected.remoteId === item.remoteId));
      client.setQueryData<InboxResponse>(['inbox'], (data) => data && {
        ...data,
        items: data.items.filter((item) => !items.some((selected) => selected.id === item.id && selected.remoteId === item.remoteId)),
      });
      return { removed };
    },
    onError: (_err, _vars, ctx) => {
      if (!ctx?.removed?.length) return;
      client.setQueryData<InboxResponse>(['inbox'], (data) => {
        if (!data) return data;
        const missing = ctx.removed.filter((item) => !data.items.some((cur) => cur.id === item.id && cur.remoteId === item.remoteId));
        if (missing.length === 0) return data;
        return { ...data, items: sortInboxItems([...data.items, ...missing]) };
      });
    },
    onSettled: inboxEventRefresh(client),
  });
}

// ---------------------------------------------------------------------------
// Sessions list
// ---------------------------------------------------------------------------

/** The one polling cadence for session lists that poll. */
export const SESSIONS_POLL_MS = 5000;

type SessionsParams = {
  accounting?: boolean;
  /** Absolute lower bound (ms); overrides `sinceHours`. Must be stable across renders. */
  since?: number;
  dir?: string;
  /**
   * Lookback window in hours. Preferred over a raw `since` timestamp
   * because it produces a stable query key (e.g. `12` for "last 12h")
   * instead of a moving `Date.now()` value that would bust the cache
   * on every render.
   */
  sinceHours?: number;
  limit?: number;
  excludePluginSessions?: 1;
};

/**
 * Shared sessions-list query. Multiple components (Dashboard, ProjectDetail,
 * SessionDetail sidebar) can call this with the same params and TanStack
 * deduplicates to a single in-flight request.
 *
 * `sinceHours` is preferred over a raw `since` timestamp because
 * `Date.now()` is impure and would change the query key on every render,
 * defeating TanStack's caching. The actual timestamp is computed inside
 * the `queryFn` at fetch time.
 *
 * @param params  Filter params forwarded to `/api/sessions`.
 * @param options.poll     Poll at the shared SESSIONS_POLL_MS cadence.
 * @param options.enabled  Whether the query should run.
 */
export function useSessions(
  params?: SessionsParams,
  options?: { poll?: boolean; enabled?: boolean },
) {
  useActivityScope(options?.enabled === false ? undefined : 'sessions');
  // Build a stable query key from the params. `sinceHours` is a stable
  // number (e.g. 12, 168) rather than a moving timestamp.
  const key = ['sessions', { dir: params?.dir || undefined, sinceHours: params?.sinceHours, limit: params?.limit, since: params?.since || undefined,
    accounting: params?.accounting || undefined, excludePluginSessions: params?.excludePluginSessions }];

  return useQuery<Session[]>({
    queryKey: key,
    queryFn: ({ signal }) => {
      // Compute the actual `since` timestamp at fetch time so the query
      // key stays stable across renders.
      const since = params?.since ?? (params?.sinceHours
        ? Date.now() - params.sinceHours * 60 * 60 * 1000
        : undefined);
      return readSessionInventory(appQueryClient, key, () => api.sessions({ dir: params?.dir, ...(params?.accounting ? { since } : { sinceHours: params?.sinceHours }), limit: params?.limit, view: params?.accounting ? undefined : 'sidebar', excludePluginSessions: params?.excludePluginSessions }, signal), signal);
    },
    refetchInterval: options?.poll ? () => params?.accounting ? SESSIONS_POLL_MS : snapshotPollingDelay('/api/sessions',
      { dir: params?.dir, sinceHours: params?.sinceHours, limit: params?.limit, view: 'sidebar', excludePluginSessions: params?.excludePluginSessions }, SESSIONS_POLL_MS) : undefined,
    enabled: options?.enabled,
  // Pinned to the app client: every session list lives in one cache that
  // code outside React patches too (lib/sessionsCache).
  }, appQueryClient);
}

export { useRunningSessionCount } from './runningSessionCount';

/**
 * Insert (or replace) a provisional session row into every cached
 * `['sessions', ...]` list so a freshly-created session shows up
 * instantly, before the authoritative refetch that
 * `invalidateQueries(['sessions'])` triggers overwrites it. No-op for
 * lists that don't have data yet (they'll fetch fresh anyway) or that
 * are directory-scoped to a different directory. The sidebar's merged
 * list is reconciled by its own loader and is left alone. The hub also owns
 * filtered palette membership because execution origin can differ from the root.
 */
export function insertProvisionalSession(qc: QueryClient, session: Session): void {
  for (const [key, existing] of qc.getQueriesData<Session[]>({ queryKey: ['sessions'] })) {
    if (!existing) continue; // no data yet → it'll fetch fresh anyway
    const scope = key[1] as { view?: string; dir?: string; excludePluginSessions?: 1 } | undefined;
    if (scope?.view === 'sidebar' || scope?.excludePluginSessions) continue;
    // Respect a directory filter: don't inject a /repo/a session into a
    // list scoped to /repo/b. The dir (when present) lives in the
    // second key segment (see useSessions' queryKey).
    const scopedDir = scope?.dir;
    if (scopedDir && scopedDir !== session.directory) continue;
    if (existing.some((s) => s.id === session.id)) continue;
    qc.setQueryData<Session[]>(key, [session, ...existing]);
  }
}

// ---------------------------------------------------------------------------
// Projects list
// ---------------------------------------------------------------------------

export const projectsQuery = {
  queryKey: ['projects'],
  queryFn: ({ signal }: { signal: AbortSignal }) => api.projects(signal),
  staleTime: 30_000, // projects change rarely
};

export function useProjects(options?: { enabled?: boolean }) {
  useActivityScope(options?.enabled === false ? undefined : 'projects');
  return useQuery<Project[]>({ ...projectsQuery, enabled: options?.enabled });
}

// ---------------------------------------------------------------------------
// Usage tab queries
// ---------------------------------------------------------------------------

export function useActivity(
  params?: { days?: number; model?: string; dir?: string; machineId?: string },
  options?: { enabled?: boolean },
) {
  useActivityScope(options?.enabled === false ? undefined : 'metrics');
  return useQuery<ActivityDay[]>({
    queryKey: ['activity', params],
    queryFn: ({ signal }) => api.activity(params, signal),
    enabled: options?.enabled,
  });
}

export function useSessionConcurrency(params: { days?: number; dir?: string }) {
  useActivityScope('metrics');
  return useQuery({
    queryKey: ['sessionConcurrency', params],
    queryFn: ({ signal }) => api.sessionConcurrency(params, signal),
  });
}

export function useUIUsage(days: number) {
  return useQuery({
    queryKey: ['uiUsage', days],
    queryFn: ({ signal }) => api.uiUsage(days, signal),
    refetchInterval: 60_000,
  });
}

export function useAgentRunHours(params: { days?: number; dir?: string }) {
  useActivityScope('metrics');
  return useQuery({
    queryKey: ['agentRunHours', params],
    queryFn: ({ signal }) => api.agentRunHours(params, signal),
    refetchInterval: 60_000,
  });
}

export function useModels(
  params?: { days?: number; dir?: string },
  options?: { enabled?: boolean },
) {
  useActivityScope(options?.enabled === false ? undefined : 'metrics');
  return useQuery<ModelUsage[]>({
    queryKey: ['models', params],
    queryFn: ({ signal }) => api.models(params, signal),
    enabled: options?.enabled,
  });
}

export function useHourly(
  params?: { days?: number; dir?: string },
  options?: { enabled?: boolean },
) {
  useActivityScope(options?.enabled === false ? undefined : 'metrics');
  return useQuery<HourlyData[]>({
    queryKey: ['hourly', params],
    queryFn: ({ signal }) => api.hourly(params, signal),
    enabled: options?.enabled,
  });
}

export function useHourlyTokens(
  params?: { days?: number; model?: string; dir?: string },
  options?: { enabled?: boolean },
) {
  useActivityScope(options?.enabled === false ? undefined : 'metrics');
  return useQuery<HourlyTokensByModel[]>({
    queryKey: ['hourlyTokens', params],
    queryFn: ({ signal }) => api.hourlyTokens(params, signal),
    enabled: options?.enabled,
  });
}

// ---------------------------------------------------------------------------
// Metrics (Stats tab)
// ---------------------------------------------------------------------------

type MetricsParams = {
  retries?: number; machineId?: string;
  from?: string; to?: string; group?: string; search?: string; order?: string;
  agent?: string;
  model?: string;
  days?: number;
  dir?: string;
};

export function useMetrics(
  params?: MetricsParams,
  options?: { enabled?: boolean },
) {
  useActivityScope(options?.enabled === false ? undefined : 'metrics');
  return useQuery<MetricsPerformance>({
    queryKey: ['metrics', params],
    queryFn: ({ signal }) => api.metrics(params, signal),
    enabled: options?.enabled,
  });
}

export function useAnalyticsOverview() {
  useActivityScope('metrics');
  return useQuery<AnalyticsOverview>({
    queryKey: ['analyticsOverview'],
    queryFn: ({ signal }) => api.analyticsOverview(signal),
  });
}

export function useDatabaseSizes(params?: { days?: number }) {
  return useQuery<DatabaseSizeSample[]>({
    queryKey: ['databaseSizes', params],
    queryFn: ({ signal }) => api.databaseSizes(params, signal),
  });
}

export function useSubscriptionUsage() {
  // Cached for a minute: reopening the panel reuses it, and the server
  // caps upstream calls at one a minute regardless of Refresh clicks.
  return useQuery<SubscriptionUsageResponse>({
    queryKey: ['subscriptionUsage'],
    queryFn: ({ signal }) => api.subscriptionUsage(signal),
    refetchOnWindowFocus: false,
    staleTime: 60_000,
    gcTime: Infinity,
  });
}

export function useMetricLogs(
  params: MetricsParams & {
    kind: MetricsLogKind;
    limit?: number;
    offset?: number;
    sessionLimit?: number;
    sessionOffset?: number;
    projectLimit?: number;
    projectOffset?: number;
  },
) {
  useActivityScope('metrics');
  return useQuery<MetricsLog>({
    queryKey: ['metricLogs', params],
    queryFn: ({ signal }) => api.metricLogs(params, signal),
  });
}

export function usePermissionStats(
  params?: { days?: number; dir?: string },
  options?: { enabled?: boolean },
) {
  useActivityScope(options?.enabled === false ? undefined : 'metrics');
  return useQuery<PermissionStats>({
    queryKey: ['permissionStats', params],
    queryFn: ({ signal }) => api.permissionStats(params, signal),
    enabled: options?.enabled,
  });
}
