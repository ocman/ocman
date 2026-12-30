import { fetchJSON, postJSON } from './api.requests';

/** ocman-plugin.yaml, as far as an installation review shows it. */
export interface PluginManifest {
  id: string;
  name: string;
  description: string;
  executable: string;
  grants: string[] | null;
  homepage?: string;
  license?: string;
  build?: { command: string[]; output: string; requires?: string[] };
}

/** A checkout is built in place in a directory on the host. */
export type PluginInstallMethod = 'release' | 'source' | 'checkout';

export interface PluginInstallPlan {
  source: string;
  manifest: PluginManifest;
  version: string;
  commit: string;
  method: PluginInstallMethod;
  checksum?: string;
  /** Why the plugin is built from source instead of downloaded. */
  fallback?: string;
  /** Ties an installation to exactly what was reviewed. */
  review: string;
  missingTools?: string[];
}

/** One installation attempt. An attempt the host no longer knows is idle. */
export interface PluginInstallStatus {
  id: string;
  status: 'idle' | 'running' | 'done' | 'failed';
  phase?: string;
  source?: string;
  pluginId?: string;
  needsReview?: boolean;
  error?: string;
  log?: string;
}

export interface PluginUpdate {
  pluginId: string;
  source: string;
  method: PluginInstallMethod;
  version: string;
  commit: string;
  installedAt: number;
  /** The executable was replaced by hand since ocman installed it. */
  modified?: boolean;
  latest?: string;
  available: boolean;
  error?: string;
  checkedAt: number;
}

function url(owner: string, path: string) {
  return `/api/plugins/${path}?ownerId=${encodeURIComponent(owner)}`;
}

export const pluginInstall = {
  preview: (owner: string, source: string) =>
    postJSON<{ plan?: PluginInstallPlan; error?: string }>(url(owner, 'install/preview'), { source }),
  start: (owner: string, source: string, review: string) =>
    postJSON<PluginInstallStatus>(url(owner, 'install'), { source, review }),
  /** Reads one attempt, or the host's latest without an ID. */
  status: (owner: string, attempt = '', signal?: AbortSignal) =>
    fetchJSON<PluginInstallStatus>(`${url(owner, 'install')}&attempt=${encodeURIComponent(attempt)}`, signal),
  /** Reads recent answers; the host asks each repository at most hourly. */
  updates: (owner: string, signal?: AbortSignal) => fetchJSON<PluginUpdate[]>(url(owner, 'updates'), signal),
  checkUpdates: (owner: string) => postJSON<PluginUpdate[]>(url(owner, 'updates'), {}),
};

export const pluginUpdatesKey = (owner: string) => ['plugin-updates', owner];
