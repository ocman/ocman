import { ErrorBoundary } from './ErrorBoundary';
import { lazy, Suspense, useState } from 'react';

import { fetchJSON } from '../lib/api.requests';
import { useVisiblePollingQuery } from '../lib/useVisiblePollingQuery';
import { useBackendStatus } from '../lib/backendStatus';
import { AnchorButton, RouteButton } from './Control';
import { SettingRow } from './SettingRow';

const InstanceHealth = lazy(() => import('../pages/dashboard/InstanceHealth').then((m) => ({ default: m.InstanceHealth })));

interface HistoryHealth {
  status: 'ready' | 'syncing' | 'unavailable';
  sources: number;
  lastCheckedAt?: string;
}

interface BackendHealth {
  state: 'starting' | 'ready' | 'failed';
  phase: string;
}

async function readBackendHealth(signal: AbortSignal): Promise<BackendHealth> {
  const response = await fetch('/api/startup', { cache: 'no-store', signal });
  if (response.status === 404) return { state: 'ready', phase: 'Ready' };
  const health: BackendHealth = await response.json();
  if (!response.ok || !['starting', 'ready', 'failed'].includes(health.state) || typeof health.phase !== 'string') {
    throw new Error('Backend health unavailable');
  }
  return health;
}

export function ApplicationHealthSettings() {
  const [expanded, setExpanded] = useState(false);
  const backend = useBackendStatus();
  const startup = useVisiblePollingQuery({
    queryKey: ['application-health', 'backend'],
    run: readBackendHealth,
    intervalMs: 5_000,
    timeoutMs: 3_000,
  });
  const query = useVisiblePollingQuery({
    queryKey: ['application-health', 'history'],
    intervalMs: 5_000,
    timeoutMs: 10_000,
    run: (signal) => fetchJSON<HistoryHealth>('/api/analytics/history-health', signal),
  });
  const health = query.data;
  const status = query.error
    ? 'Health check unavailable'
    : !health
      ? 'Checking…'
      : health.status === 'ready'
        ? 'Up to date'
        : health.status === 'syncing'
          ? 'Syncing in background'
          : 'Unavailable';
  const connection =
    startup.isError || backend.unreachable
      ? 'Reconnecting'
      : startup.data?.state === 'failed'
        ? 'Startup failed'
        : startup.data?.state === 'starting'
          ? 'Starting'
          : startup.isPending
            ? 'Checking…'
            : 'Connected';
  return (
    <>
      <SettingRow
        label="Backend connection"
        desc="The app stays open during restarts and reconnects automatically."
        detail={
          startup.data?.state === 'failed' || startup.data?.state === 'starting'
            ? startup.data.phase
            : (backend.error ?? undefined)
        }
      >
        <span role="status">{connection}</span>
      </SettingRow>
      <SettingRow
        label="Conversation history"
        desc="History sync retries automatically. Analytics uses already-imported data while sync is incomplete."
        detail={
          health?.lastCheckedAt
            ? `Last successful check: ${new Date(health.lastCheckedAt).toLocaleString()}`
            : undefined
        }
      >
        <span role="status">{status}</span>
      </SettingRow>
      <SettingRow
        label="Background work"
        desc="Inspect history import progress and individual failures without interrupting active sessions."
      >
        <RouteButton to="/background-tasks" size="small" variant="ghost">
          Background tasks
        </RouteButton>
      </SettingRow>
      <SettingRow
        label="Diagnostics report"
        desc="Download recent logs, setup checks and version details to attach to a bug report. Nothing is sent. Known credential formats are removed, but the file can still name projects, sessions and machines, so read it before you share it."
      >
        <AnchorButton href="/api/diagnostics" download size="small" variant="ghost">
          Download report
        </AnchorButton>
      </SettingRow>
      <details onToggle={(event) => setExpanded(event.currentTarget.open)}>
        <summary>Instance health · storage, inventory and foreground usage</summary>
        {expanded && (
          <ErrorBoundary name="instance-health" inline>
            <Suspense fallback="Loading instance health…">
              <InstanceHealth />
            </Suspense>
          </ErrorBoundary>
        )}
      </details>
    </>
  );
}
