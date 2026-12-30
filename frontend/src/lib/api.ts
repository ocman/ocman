import { fetchJSON, postJSON, queryString } from './api.requests';
import { settingsApi } from './api.settings';
import { sessionApi } from './api.sessions';
import { hostApi } from './api.host';
import { snapshotJSON } from './snapshotJSON';
import type { CachedProjectSettings } from './projectSettingsCache';
import type { UsageDay } from './uiUsage';

/** A change the control session proposed; it runs only when the user confirms. */
import type {
  WebhookDelivery, WebhookInbox, WebhookSubscription, ClientActivity, Stats, MetricsPerformance,
  AnalyticsOverview, DatabaseSizeSample, SubscriptionUsageResponse, MetricsLog, MetricsLogKind,
  PermissionStats, Project, ProjectIdentity, InboxResponse, InboxItem,
  DoctorReport,
  McpConfigStatus, McpConfigInstallResult, ActivityDay, ModelUsage, FavoriteEntry, HourlyData,
  HourlyTokensByModel, CapabilitiesResponse, Routine, RoutineInput, RoutineRun, SystemStats, AuthMe,
  ProviderAccount, HookPluginStatus,
} from './api.types';

// Keep existing consumers on the same public module.
export type * from './api.types';
export interface SessionConcurrency {
  bucketMs: number;
  series: { timestamp: number; sessions: number }[];
}
export { APIError, AuthError, BackendUnavailableError, fetchJSON, postJSON,
  registerAuthErrorHandler, raiseAuthError } from './api.requests';

export function sessionExportMarkdownUrl(id: string): string {
  return `/api/session/${encodeURIComponent(id)}/export.md`;
}

export function sharedExportMarkdownUrl(token: string): string {
  return `/api/share/${encodeURIComponent(token)}/export.md`;
}

export const api = {
  resolveProjectIdentities: (checkouts: Array<{ directory: string; remoteId?: string }>, signal?: AbortSignal) =>
    postJSON<ProjectIdentity[]>('/api/projects/resolve', { checkouts }, { signal }),
  ...settingsApi(fetchJSON, postJSON),
  ...sessionApi,
  ...hostApi,
  clientActivity: (activity: ClientActivity) =>
    postJSON<void, ClientActivity>('/api/client-activity', activity, { parseJSON: false }),
  stats: (signal?: AbortSignal) => fetchJSON<Stats>('/api/stats', signal),
  metrics: (params?: { agent?: string; model?: string; days?: number; dir?: string }, signal?: AbortSignal) =>
    fetchJSON<MetricsPerformance>(`/api/metrics/performance${queryString(params)}`, signal),
  analyticsOverview: (signal?: AbortSignal) => fetchJSON<AnalyticsOverview>('/api/analytics/overview', signal),
  sessionConcurrency: (params?: { days?: number; dir?: string }, signal?: AbortSignal) =>
    fetchJSON<SessionConcurrency>(`/api/analytics/session-concurrency${queryString(params)}`, signal),
  databaseSizes: (params?: { days?: number }, signal?: AbortSignal) =>
    fetchJSON<DatabaseSizeSample[]>(`/api/analytics/database-sizes${queryString(params)}`, signal),
  uiUsage: (days: number, signal?: AbortSignal) =>
    fetchJSON<UsageDay[]>(`/api/analytics/ui-usage${queryString({ days })}`, signal),
  agentRunHours: (params: { days?: number; dir?: string }, signal?: AbortSignal) =>
    fetchJSON<{ timestamp: number; minutes: number; bucketHours?: number }[]>(`/api/analytics/agent-run-hours${queryString(params)}`, signal),
  subscriptionUsage: (signal?: AbortSignal) => fetchJSON<SubscriptionUsageResponse>('/api/provider-usage', signal),
  providerAccounts: (signal?: AbortSignal) => fetchJSON<{ accounts: ProviderAccount[] }>('/api/provider-accounts', signal),
  hookPlugin: (signal?: AbortSignal) => fetchJSON<HookPluginStatus>('/api/hook-plugin', signal),
  setHookPlugin: (install: boolean) => postJSON<HookPluginStatus>(`/api/hook-plugin/${install ? 'install' : 'uninstall'}`, undefined),
  metricLogs: (params: { kind: MetricsLogKind; search?:string; machineId?:string; order?:string; from?:string; to?:string; agent?: string; model?: string; days?: number; limit?: number; offset?: number; sessionLimit?: number; sessionOffset?: number; projectLimit?: number; projectOffset?: number; dir?: string }, signal?: AbortSignal) =>
    fetchJSON<MetricsLog>(`/api/metric-logs${queryString(params)}`, signal),
  permissionStats: (params?: { days?: number; dir?: string }, signal?: AbortSignal) =>
    fetchJSON<PermissionStats>(`/api/permission-stats${queryString(params)}`, signal),
  projects: (signal?: AbortSignal) => fetchJSON<Project[]>('/api/projects', signal),
  mergeProjects: (source: Pick<Project, 'directory' | 'remoteId'>, target: Pick<Project, 'directory' | 'remoteId'>) =>
    postJSON<{ ok: boolean }, { source: typeof source; target: typeof target }>('/api/project/merge', { source, target }),
  inbox: (signal?: AbortSignal) => snapshotJSON<InboxResponse>('/api/inbox', signal),
  /** One page of archived messages, newest first; `before` is the previous page's `nextCursor`. */
  archivedInbox: (before?: string, signal?: AbortSignal, limit = 50) =>
    fetchJSON<InboxResponse>(`/api/inbox${queryString({ archived: 'true', limit, before })}`, signal),
  inboxItem: (remoteId: string, id: string, signal?: AbortSignal) =>
    fetchJSON<InboxItem>(`/api/inbox/item${queryString({ remoteId, id })}`, signal),
  markInboxItemRead: (id: string, remoteId: string) =>
    postJSON<void, { id: string; remoteId: string }>('/api/inbox/open', { id, remoteId }, { parseJSON: false }),
  markInboxItemUnread: (id: string, remoteId: string) =>
    postJSON<void, { id: string; remoteId: string }>('/api/inbox/unread', { id, remoteId }, { parseJSON: false }),
  pinInboxItem: (id: string, remoteId: string, pinned: boolean) =>
    postJSON<void, { id: string; remoteId: string; pinned: boolean }>('/api/inbox/pin', { id, remoteId, pinned }, { parseJSON: false }),
  archiveInboxItems: (items: Pick<InboxItem, 'id' | 'remoteId'>[]) =>
    postJSON<void, { items: Pick<InboxItem, 'id' | 'remoteId'>[] }>('/api/inbox/archive', { items }, { parseJSON: false }),
  getDoctor: (signal?: AbortSignal) => fetchJSON<DoctorReport>('/api/doctor', signal),
  getMcpConfig: (signal?: AbortSignal) => fetchJSON<McpConfigStatus>('/api/mcp/config', signal),
  installMcpConfig: () => postJSON<McpConfigInstallResult>('/api/mcp/config/install', undefined),
  webhookInboxes: {
    list: (signal?: AbortSignal) => fetchJSON<WebhookInbox[]>('/api/webhook-inboxes', signal),
    create: (input: { name: string; enrollmentToken?: string; secret?: string; secretHeader?: string }) => postJSON<WebhookInbox>('/api/webhook-inboxes', input),
    update: (id: string, input: { name?: string; secret?: string; secretHeader?: string }) => postJSON<WebhookInbox>(`/api/webhook-inboxes/${encodeURIComponent(id)}`, input, { method: 'PATCH' }),
    rotate: (id: string, input: { reset: boolean }) => postJSON<{ keyVersion: number }>(`/api/webhook-inboxes/${encodeURIComponent(id)}`, input, { method: 'PUT' }),
    revoke: (id: string) => postJSON<void>(`/api/webhook-inboxes/${encodeURIComponent(id)}`, undefined, { method: 'DELETE', parseJSON: false }),
    deliveries: (id: string, signal?: AbortSignal, delivery?: string) => fetchJSON<WebhookDelivery[]>(`/api/webhook-inboxes/${encodeURIComponent(id)}/deliveries${delivery ? `?${new URLSearchParams({ delivery })}` : ''}`, signal),
    subscribe: (id: string, input: { routineId: string; headerPredicates: string; jsonPredicates: string; projectPointer?: string }) => postJSON<WebhookSubscription>(`/api/webhook-inboxes/${encodeURIComponent(id)}/subscriptions`, input, { method: 'PUT' }),
    redeliver: (id: string, deliveryId: string) => postJSON<{ deliveryId: string }>(`/api/webhook-inboxes/${encodeURIComponent(id)}/redeliver`, { deliveryId }),
    unsubscribe: (id: string, routineId: string) => postJSON<void>(`/api/webhook-inboxes/${encodeURIComponent(id)}/subscriptions`, { routineId }, { method: 'DELETE', parseJSON: false }),
  },
  // Project ownership accompanies archives to avoid mutating the hub's copy.
  archiveProject: (directory: string, archived = true, remoteId?: string) => postJSON<{ ok: boolean }>('/api/project/archive', { directory, archived, remoteId }),
  calcCost: (req: { modelID: string; input: number; output: number; cacheRead: number; cacheWrite: number }) => postJSON<{ cost: number; known: boolean }>('/api/cost/calc', req),
  activity: (params?: { days?: number; model?: string; dir?: string; machineId?: string }, signal?: AbortSignal) => fetchJSON<ActivityDay[]>(`/api/activity${queryString(params)}`, signal),
  models: (params?: { days?: number; dir?: string }, signal?: AbortSignal) => fetchJSON<ModelUsage[]>(`/api/models${queryString(params)}`, signal),
  projectSettings: (dir: string, signal?: AbortSignal, remoteId = 'local') => fetchJSON<CachedProjectSettings>(`/api/project/settings${queryString({ dir, remoteId })}`, signal),
  setProjectSettings: (directory: string, models: string[], off: boolean, remoteId = 'local') => postJSON<{ ok: boolean }>('/api/project/settings', { directory, models, off, remoteId }),
  listFavorites: (platform: string) => fetchJSON<FavoriteEntry[]>(`/api/favorites?platform=${encodeURIComponent(platform)}`),
  addFavorite: (platform: string, provider: string, model: string) => postJSON<void>('/api/favorites', { platform, provider, model }, { parseJSON: false }),
  removeFavorite: (platform: string, provider: string, model: string) => postJSON<void>('/api/favorites', { platform, provider, model }, { method: 'DELETE', parseJSON: false }),
  hourly: (params?: { days?: number; dir?: string }, signal?: AbortSignal) => fetchJSON<HourlyData[]>(`/api/hourly${queryString(params)}`, signal),
  hourlyTokens: (params?: { days?: number; model?: string; dir?: string }, signal?: AbortSignal) => fetchJSON<HourlyTokensByModel[]>(`/api/hourly-tokens${queryString(params)}`, signal),
  capabilities: (signal?: AbortSignal) => fetchJSON<CapabilitiesResponse>('/api/capabilities', signal),
  routines: {
    get: (id: string, signal?: AbortSignal) => fetchJSON<Routine>(`/api/routines/${encodeURIComponent(id)}`, signal),
    stats: (id: string, signal?: AbortSignal) => fetchJSON<RoutineStatsData>(`/api/routines/${encodeURIComponent(id)}/stats`, signal),
    list: (signal?: AbortSignal) => fetchJSON<Routine[]>('/api/routines', signal),
    create: (input: RoutineInput) => postJSON<Routine, RoutineInput>('/api/routines', input),
    update: (id: string, input: RoutineInput) => postJSON<Routine, RoutineInput>(`/api/routines/${encodeURIComponent(id)}`, input, { method: 'PUT' }),
    remove: (id: string) => postJSON<void, undefined>(`/api/routines/${encodeURIComponent(id)}`, undefined, { method: 'DELETE', parseJSON: false }),
    run: (id: string, project?: string) => postJSON<RoutineRun>(`/api/routines/${encodeURIComponent(id)}/run`, project ? { project } : undefined),
    history: (id: string, page: { limit: number; before?: Pick<RoutineRun, 'createdAt' | 'id'> }, signal?: AbortSignal) => {
      const query = new URLSearchParams({ limit: String(page.limit) });
      if (page.before) { query.set('beforeCreatedAt', String(page.before.createdAt)); query.set('beforeId', page.before.id); }
      return fetchJSON<RoutineRun[]>(`/api/routines/${encodeURIComponent(id)}/history?${query}`, signal);
    },
  },
  // Best-effort logging must never interrupt the caller.
  debugLog: async (level: 'debug' | 'info' | 'warn' | 'error', message: string, data?: unknown, source?: { build: string; page: string }): Promise<void> => {
    try {
      await fetch('/api/debug/log', { method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ level, message, data, ...source }), keepalive: true });
    } catch { /* Deliberately ignored. */ }
  },
  async systemStats(signal?: AbortSignal): Promise<SystemStats> { return fetchJSON<SystemStats>('/api/system/stats', signal); },
  authMe: () => fetchJSON<AuthMe>('/api/auth/me'),
  authLogin: (password: string) => postJSON<{ ok: boolean }, { password: string }>('/api/auth/login', { password }),
  authLogout: () => postJSON<void, Record<string, never>>('/api/auth/logout', {}, { parseJSON: false }),
  getPromptSections: () => fetchJSON<Array<{ title: string; content: string; enabled?: boolean }>>('/api/settings/prompt-sections'),
  setPromptSections: (sections: Array<{ title: string; content: string; enabled?: boolean }>): Promise<void> => postJSON<void>('/api/settings/prompt-sections', sections, { parseJSON: false }),
  getJudgeDelay: () => fetchJSON<{ delayMs: number }>('/api/settings/judge-delay').then((r) => r.delayMs),
  getAutoApproveDefault: () => fetchJSON<{ enabled: boolean }>('/api/settings/auto-approve').then((r) => r.enabled),
  setAutoApproveDefault: (enabled: boolean) => postJSON<void>('/api/settings/auto-approve', { enabled }, { parseJSON: false }),
  setJudgeDelay: (delayMs: number): Promise<void> => postJSON<void>('/api/settings/judge-delay', { delayMs }, { parseJSON: false }),
  getJudgeModel: () => fetchJSON<{ model: string }>('/api/settings/judge-model').then((r) => r.model),
  setJudgeModel: (model: string): Promise<void> => postJSON<void>('/api/settings/judge-model', { model }, { parseJSON: false }),
  getJudgeModelOptions: (signal?: AbortSignal) => fetchJSON<{ models: string[]; entries?: import('./api.types').SessionModelEntry[]; default: string }>('/api/settings/judge-model/options', signal),
};

export type RoutineStatsData = {
  totalRuns: number; states: Record<string, number>; averageDurationMs: number | null;
  totalCost: number; totalEstCost: number; costSessions: number; missingSessions: number;
};
