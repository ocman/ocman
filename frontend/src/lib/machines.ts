import { useQuery } from '@tanstack/react-query';
import { fetchJSON } from './api.requests';

export interface MachineStats {
  timestamp: number;
  hostname: string;
  os?: string;
  uptimeSeconds?: number;
  cpuPercent: number;
  cores?: number;
  load?: number[];
  memoryUsed: number;
  memoryTotal: number;
  memoryAvailable?: number;
  swapUsed?: number;
  swapTotal?: number;
  managed?: { cpuPercent: number; memoryBytes: number; processes: number };
}

export interface Machine {
  remoteId: string;
  name: string;
  local?: boolean;
  online: boolean;
  lastSeen?: number;
  stats?: MachineStats;
  error?: string;
}

export const MACHINES_POLL_MS = 5_000;

export function machines(signal?: AbortSignal) {
  return fetchJSON<Machine[]>('/api/machines', signal);
}

/** Polls machine usage while the document is visible. */
export function useMachines() {
  return useQuery({
    queryKey: ['machines'],
    queryFn: ({ signal }) => machines(signal),
    refetchInterval: MACHINES_POLL_MS,
  });
}

const GIB = 1024 ** 3;

/** "21.4G": compact gigabytes for the sidebar row. */
export function formatGigabytes(bytes: number, suffix = 'G') {
  return `${(bytes / GIB).toFixed(1)}${suffix}`;
}

export function memoryPercent(stats: MachineStats) {
  return stats.memoryTotal > 0 ? Math.min(100, (stats.memoryUsed / stats.memoryTotal) * 100) : 0;
}

/** "12d", "5h", "42m": the largest whole unit of an uptime. */
export function formatUptime(seconds: number) {
  if (seconds >= 86_400) return `${Math.floor(seconds / 86_400)}d`;
  if (seconds >= 3_600) return `${Math.floor(seconds / 3_600)}h`;
  return `${Math.max(1, Math.floor(seconds / 60))}m`;
}
