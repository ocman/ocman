import { fetchJSON, queryString } from './api.requests';

export type BackgroundTaskStatus = 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'interrupted';

export interface BackgroundTask {
  id: string;
  kind: string;
  key?: string;
  title: string;
  scope?: string;
  ownerId: string;
  status: BackgroundTaskStatus;
  progress: {
    phase: string;
    completed: number;
    total: number | null;
    unit?: string;
    counters: Record<string, number>;
  };
  createdAt: number;
  startedAt?: number;
  updatedAt: number;
  finishedAt?: number;
  error?: string;
  schedule?: {
    intervalMillis: number;
    nextRunAt?: number;
    runs: number;
    /** Completes "Runs ..." for on-demand jobs, whose interval is only a retry delay. */
    trigger?: string;
  };
}

export function backgroundTasks(status: BackgroundTaskStatus | '', signal?: AbortSignal, remoteId?: string) {
  return fetchJSON<BackgroundTask[]>(`/api/background-tasks${queryString({ status: status || undefined, limit: 200, remoteId })}`, signal);
}

export function backgroundTaskCount(signal?: AbortSignal) {
  return fetchJSON<{ count: number }>('/api/background-tasks?view=active-count', signal);
}
