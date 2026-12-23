import { onPageResume } from './pageResume';
import { backoffDelay } from './resilientPolling';
import { onSseConnect } from './useGlobalEvents';

/**
 * Reconcile visible UI without background polling or overlapping reads. A
 * rejected `load` backs off; returning or a reopened event stream retries at once.
 */
export function startVisiblePolling(load: () => Promise<unknown>, interval: number): () => void {
  let active = true;
  let running = false;
  let reconcile = false;
  let failures = 0;
  let retry = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const clear = () => { clearTimeout(timer); timer = undefined; };
  const refresh = () => {
    if (!active || document.hidden || running) return;
    clear();
    reconcile = false;
    retry = false;
    running = true;
    void load().then(() => { failures = 0; }, () => { failures += 1; /* Callers own error reporting. */ }).finally(() => {
      running = false;
      if (!active || document.hidden) return;
      if (reconcile || (retry && failures > 0)) refresh();
      else timer = setTimeout(refresh, backoffDelay(interval, failures));
    });
  };
  const visibility = () => {
    clear();
    if (document.hidden) return;
    // A read started before hiding may not include changes made while away.
    if (running) reconcile = true;
    else refresh();
  };
  document.addEventListener('visibilitychange', visibility);
  // A failing read in flight may be stuck in the outage: if it fails too,
  // follow it with a fresh one instead of waiting out the backoff.
  const recover = () => {
    if (running) retry = failures > 0;
    else refresh();
  };
  const reconnected = () => { if (failures > 0) recover(); };
  window.addEventListener('focus', recover);
  // Not `recover`: a read's own network failure fires this and would loop.
  const stopResume = onPageResume(refresh);
  const stopConnect = onSseConnect(reconnected);
  refresh();
  return () => {
    active = false;
    clear();
    stopResume();
    stopConnect();
    document.removeEventListener('visibilitychange', visibility);
    window.removeEventListener('focus', recover);
  };
}
