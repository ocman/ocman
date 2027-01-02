import { create } from 'zustand';
import { reportBackendRecovered } from './pageResume';

/**
 * Global "backend unreachable" flag. While the app shell monitors the backend
 * (startBackendMonitor), only failed liveness probes set it. Before that, a
 * repeated network failure or a gateway 502/504 does. Any answer clears it.
 */
type BackendStatus = {
  unreachable: boolean;
  since: number | null;
  /** Last failure detail, shown under the banner. */
  error: string | null;
};

export const useBackendStatus = create<BackendStatus>(() => ({
  unreachable: false,
  since: null,
  error: null,
}));

export function markBackendUnreachable(error: string): void {
  const s = useBackendStatus.getState();
  if (s.unreachable && s.error === error) return;
  useBackendStatus.setState({ unreachable: true, since: s.since ?? Date.now(), error });
}

// A single failed fetch is weak evidence: Safari fails in-flight requests
// with "Load failed" when the tab is backgrounded or the device wakes, and
// one dropped connection over Tailscale looks the same. Network failures
// therefore only raise the flag when the page is visible, outside a short
// grace window after it became visible again, and on the second failure in
// a row. A gateway 502/504 is a real answer and still flags immediately.
const RESUME_GRACE_MS = 5_000;
const FAILURES_TO_FLAG = 2;
let networkFailures = 0;
let resumedAt = 0;

if (typeof document !== 'undefined') {
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') resumedAt = Date.now();
  });
}

export function reportNetworkFailure(error: string): void {
  if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return;
  if (Date.now() - resumedAt < RESUME_GRACE_MS) return;
  if (++networkFailures < FAILURES_TO_FLAG) return;
  markBackendUnreachable(error);
}

export function markBackendReachable(): void {
  networkFailures = 0;
  failedProbes = 0;
  const recovered = down;
  endOutage();
  if (useBackendStatus.getState().unreachable) useBackendStatus.setState({ unreachable: false, since: null, error: null });
  // Whichever answer ended the outage, streams may be waiting out a long backoff.
  if (recovered) reportBackendRecovered();
}

// Liveness monitor. A failed request or a dropped event stream says little
// about the cause, so it triggers a probe. When the probe fails too, the
// outage starts: reads wait for its end (see fetchResponse) and the probe
// repeats until the backend answers.
const PROBE_INTERVAL_MS = 2_000;
const PROBE_TIMEOUT_MS = 5_000;

let monitors = 0;
let down = false;
let failedProbes = 0;
const outageEndListeners = new Set<() => void>();
let probing: Promise<boolean> | null = null;
let probeTimer: ReturnType<typeof setTimeout> | undefined;

function endOutage(): void {
  clearTimeout(probeTimer);
  if (!down) return;
  down = false;
  for (const cb of [...outageEndListeners]) cb();
}

/** Whether an outage is going on, so reads should wait for onOutageEnd. */
export function isBackendDown(): boolean {
  return down;
}

/** Calls back whenever an outage ends. Returns the unsubscribe function. */
export function onOutageEnd(cb: () => void): () => void {
  outageEndListeners.add(cb);
  return () => { outageEndListeners.delete(cb); };
}

async function requestProbe(): Promise<string | null> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), PROBE_TIMEOUT_MS);
  try {
    // Cheap, needs no login, and answers 503 until the application serves requests.
    const resp = await fetch('/api/auth/me', { cache: 'no-store', signal: controller.signal });
    return resp.status >= 500 ? `HTTP ${resp.status} ${resp.statusText}`.trim() : null;
  } catch {
    return 'Could not connect to ocman.';
  } finally {
    clearTimeout(timer);
  }
}

/** Asks the backend for a sign of life. Concurrent callers share one probe. */
export function probeBackend(): Promise<boolean> {
  probing ??= requestProbe().then((error) => {
    probing = null;
    if (error === null) {
      markBackendReachable();
      return true;
    }
    if (monitors > 0) {
      down = true;
      // Unlike a failed request, a failed probe needs no grace after the page
      // returns: the next one follows soon. A hidden page cannot judge at all.
      if (document.visibilityState !== 'hidden' && ++failedProbes >= FAILURES_TO_FLAG) markBackendUnreachable(error);
      clearTimeout(probeTimer);
      probeTimer = setTimeout(() => void probeBackend(), PROBE_INTERVAL_MS);
    }
    return false;
  });
  return probing;
}

export function isBackendMonitored(): boolean {
  return monitors > 0;
}

/** Keeps the liveness monitor on until the returned function is called. */
export function startBackendMonitor(): () => void {
  monitors += 1;
  let stopped = false;
  return () => {
    if (stopped) return;
    stopped = true;
    monitors -= 1;
    // Nothing probes any more, so let waiting requests fail or succeed by themselves.
    if (monitors === 0) {
      failedProbes = 0;
      endOutage();
    }
  };
}
