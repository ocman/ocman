import type { Query, QueryClient } from '@tanstack/react-query';
import { withDeadline } from './coalescedRefresh';

/** Bounds one background poll, so an overloaded backend is not left holding abandoned work. */
export const POLL_TIMEOUT_MS = 30_000;
/** Longest wait between polls while every request fails. */
export const MAX_POLL_BACKOFF_MS = 60_000;

/** The normal interval up to the first failure, then doubled per further failure up to the cap. */
export function backoffDelay(intervalMs: number, failures: number): number {
  if (failures < 2) return intervalMs;
  return Math.max(intervalMs, Math.min(MAX_POLL_BACKOFF_MS, intervalMs * 2 ** (failures - 1)));
}

type AnyQuery = Pick<Query, 'state'>;

// React Query only counts failures over a query's lifetime, so remember the
// count at the last success.
const lastSuccess = new WeakMap<AnyQuery, { successes: number; errors: number }>();

function consecutiveFailures(query: AnyQuery): number {
  const { dataUpdateCount: successes, errorUpdateCount: errors, status } = query.state;
  let base = lastSuccess.get(query);
  if (!base || base.successes !== successes || errors < base.errors) {
    base = { successes, errors: status === 'error' ? errors - 1 : errors };
    lastSuccess.set(query, base);
  }
  return errors - base.errors;
}

/** A `refetchInterval` that backs off while the query keeps failing. */
export function pollInterval(intervalMs: number) {
  return (query: { state: unknown }) => backoffDelay(intervalMs, consecutiveFailures(query as AnyQuery));
}

/** Query options for a background poll with a deadline and failure backoff. */
export function pollingQuery<T>(run: (signal: AbortSignal) => Promise<T>, intervalMs: number, timeoutMs = POLL_TIMEOUT_MS) {
  return {
    queryFn: ({ signal }: { signal: AbortSignal }) => withDeadline(timeoutMs, run, signal),
    refetchInterval: pollInterval(intervalMs),
  };
}

/**
 * Refetches the mounted polls that are failing, without waiting out their
 * backoff. Called when the backend may be back; healthy polls are untouched.
 */
export function retryFailingPolls(client: QueryClient): void {
  // Showing the tab again refetches them.
  if (document.hidden) return;
  const failing = (query: Query) => lastSuccess.has(query) && consecutiveFailures(query) > 0;
  for (const query of client.getQueryCache().findAll({ type: 'active', predicate: failing })) {
    // A request already in flight may be stuck in the outage: let it settle first.
    void Promise.resolve(query.promise).catch(() => {}).then(() => {
      if (document.hidden) return;
      return client.refetchQueries(
        { queryKey: query.queryKey, exact: true, type: 'active', predicate: failing }, { cancelRefetch: false });
    });
  }
}
