import { fetchJSON, postJSON } from './api';
import type { PR, PRChecks, RemoteType, Upstream } from './upstreamApi';

export interface ForgeConnection {
  host: string; provider: RemoteType; source: string; status: string; account?: string; help: string;
}
export interface PRLink {
  platform: string; sessionId: string; remoteId: string; directory: string;
  remote: Upstream; number: number; pr: PR; watching: boolean; backgroundTask?: boolean; lastError?: string;
  metadataUnavailable?: boolean;
  /** Last-known metadata; the fresh result follows as an ocman.pr.metadata event. */
  stale?: boolean;
}
export const prSnapshotMessage = {
  pending: 'Syncing linked pull requests…',
  unsupported: 'The session owner does not support linked PR snapshots.',
};
export interface PRSidebarResponse {
  pullRequests: PRLink[];
  snapshotStatus?: keyof typeof prSnapshotMessage;
}
const target = (id: string) => `/api/session/${encodeURIComponent(id)}`;
const query = (platform: string) => `?platform=${encodeURIComponent(platform)}`;
export const prWorkflowApi = {
  connections: () => fetchJSON<{ connections: ForgeConnection[] }>('/api/source-control'),
  saveCredential: (host: string, provider: RemoteType, token: string) => postJSON<void>('/api/source-control/credentials', { host, provider, token }, { parseJSON: false }),
  recheck: () => postJSON<void>('/api/source-control/refresh', {}, { parseJSON: false }),
  links: (id: string, platform: string, refresh = false) => fetchJSON<PRSidebarResponse>(`${target(id)}/pull-requests${query(platform)}&sidebar=1${refresh ? '&refresh=true' : '&snapshot=true'}`),
  snapshot: (id: string, platform: string, signal: AbortSignal) => fetchJSON<PRSidebarResponse>(`${target(id)}/pull-requests${query(platform)}&sidebar=1&snapshot=true`, signal),
  metadata: (id: string, platform: string, signal?: AbortSignal, limit?: number, revalidate = false) =>
    fetchJSON<PRSidebarResponse>(`${target(id)}/pull-requests${query(platform)}&sidebar=1${limit === undefined ? '' : `&limit=${limit}`}${revalidate ? '&revalidate=true' : ''}`, signal),
  background: (id: string, platform: string, signal: AbortSignal) => fetchJSON<{ pullRequests: PRLink[] }>(`${target(id)}/pull-requests${query(platform)}&background=true`, signal),
  checks: (link: PRLink, signal: AbortSignal, refresh = false) => {
    const q = new URLSearchParams({ sidebar: '1', platform: link.platform, host: link.remote.host, repo: link.remote.repo, number: String(link.number), sha: link.pr.headSha ?? '' });
    if (refresh) q.set('refresh', 'true');
    return fetchJSON<PRChecks>(`${target(link.sessionId)}/pull-request-checks?${q}`, signal);
  },
  change: (id: string, platform: string, input: { action: string; number: number; remote?: string; host?: string; repo?: string; headSha?: string }) => postJSON<PRLink | undefined>(`${target(id)}/pull-requests${query(platform)}`, input, { parseJSON: input.action !== 'unlink' }),
  feedback: (id: string, platform: string, link: PRLink, action: string) => postJSON<{ prompt: string }>(`${target(id)}/pull-request-feedback${query(platform)}`, { action, number: link.number, host: link.remote.host, repo: link.remote.repo }),
};
