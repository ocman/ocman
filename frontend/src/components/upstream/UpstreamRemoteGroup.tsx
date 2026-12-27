import { useEffect, useRef } from 'react';
import { useUpstreamList, type UseUpstreamListResult } from '../../lib/useUpstreamList';
import type { PR, Issue, StateFilter, Upstream } from '../../lib/upstreamApi';
import { UpstreamApiError } from '../../lib/upstreamApi';
import { useForgeUser } from '../../lib/useForgeUser';
import { PRRow } from './PRRow';
import { IssueRow } from './IssueRow';
import { RemoteErrorBanner } from './RemoteErrorBanner';
import { Pagination } from '../Pagination';
import './UpstreamRemoteGroup.css';

interface ReconciliationEntry { numbers: string; complete: boolean; attempts: number }
export type LinkedPRReconciliation = Map<string, ReconciliationEntry>;

export interface UpstreamRemoteGroupProps {
  kind: 'prs' | 'issues';
  /** Sorted, comma-separated numbers linked to this owner and repository. */
  linkedPRNumbers?: string;
  checkedLinks?: LinkedPRReconciliation;
  upstream: Upstream;
  directory: string;
  /** Where row actions launch; undefined disables them. */
  launchDirectory: string | undefined;
  remoteId: string;
  state: StateFilter;
  mine: boolean;
  registerRefresh: (fn: (fresh?: boolean) => void) => () => void;
  onLoadingChange: (loading: boolean) => void;
  showHeader: boolean;
  currentBranch?: string;
}

export function UpstreamRemoteGroup({
  kind,
  linkedPRNumbers = '',
  checkedLinks,
  upstream,
  directory,
  launchDirectory,
  remoteId,
  state,
  mine,
  registerRefresh,
  onLoadingChange,
  showHeader,
  currentBranch,
}: UpstreamRemoteGroupProps) {
  // Resolve the "mine" identity for this remote's host. null means
  // the forge has no credential — disable the mine toggle visually
  // and don't send the filter parameter.
  const identity = useForgeUser(mine ? directory : undefined, mine ? upstream.remote : undefined, remoteId);
  const mineFilter = mine && identity.login ? identity.login : undefined;
  const enabled = !mine || (identity.ready && !!identity.login);

  const list = useUpstreamList<PR | Issue>({
    kind,
    dir: directory,
    remoteId,
    remote: upstream.remote,
    state,
    mine: mineFilter,
    enabled,
  });

  const linkKey = JSON.stringify([upstream.remote, upstream.host, upstream.repo]);
  useLinkedPRListRefresh(kind === 'prs' && enabled, linkedPRNumbers, list, linkKey, checkedLinks);

  // Push our refresh callback up; unregister on unmount.
  useEffect(() => {
    const unregister = registerRefresh(list.refresh);
    return unregister;
  }, [registerRefresh, list.refresh]);

  // Refocus the PR for the checked-out branch when it (or the list) changes.
  const sectionRef = useRef<HTMLElement>(null);
  useEffect(() => scrollToCurrentBranch(sectionRef.current), [currentBranch, list.items]);

  // Mirror loading flag up.
  useEffect(() => {
    if (!list.loading) return;
    onLoadingChange(true);
    return () => onLoadingChange(false);
  }, [list.loading, onLoadingChange]);

  return (
    <section ref={sectionRef} className="oc-upstream-group" data-testid={`upstream-group-${upstream.host}`}>
      {showHeader && (
        <header className="oc-upstream-group-header">
          <span className="oc-upstream-group-host">{upstream.host}</span>
          <span className="oc-upstream-group-repo">{upstream.repo}</span>
        </header>
      )}
      {list.error ? (
        <RemoteErrorBanner error={list.error} onRetry={list.refresh} />
      ) : null}
      {list.rateLimit.limited ? (
        <RemoteErrorBanner
          error={
            new UpstreamApiError(
              {
                error: {
                  code: 'rate_limited',
                  message: 'Rate limited',
                  retryAfter: list.rateLimit.resetAt,
                },
              },
              429,
            )
          }
          onRetry={list.refresh}
        />
      ) : null}
      {mine && identity.loading ? (
        <div className="oc-upstream-empty">Resolving forge identity…</div>
      ) : mine && identity.ready && !identity.login ? (
        <div className="oc-upstream-empty">Mine requires forge authentication.</div>
      ) : !list.error && list.items.length === 0 && !list.loading ? (
        <div className="oc-upstream-empty">No {kind === 'prs' ? 'pull requests' : 'issues'}{list.pagination.hasMore && ' on this page'}.</div>
      ) : null}
      <ul className="oc-upstream-list" data-testid={`upstream-${kind}-list`}>
        {list.items.map((item) => {
          if (kind === 'prs') {
            return (
              <PRRow
                key={`${remoteId}/${item.number}`}
                pr={item as PR}
                directory={launchDirectory}
                checksDirectory={directory}
                remoteId={remoteId}
                remote={upstream.remote}
                currentBranch={currentBranch}
              />
            );
          }
          return (
            <IssueRow
              key={`${remoteId}/${item.number}`}
              issue={item as Issue}
              directory={launchDirectory}
              remoteId={remoteId}
              remote={upstream.remote}
            />
          );
        })}
      </ul>
      {(list.page !== 1 || list.pagination.hasMore) && (
        <Pagination
          className="oc-upstream-pagination"
          previousLabel="‹ Prev"
          nextLabel="Next ›"
          previousDisabled={list.page <= 1}
          nextDisabled={!list.pagination.hasMore}
          onPrevious={() => list.setPage(Math.max(1, list.page - 1))}
          onNext={() => list.setPage(list.page + 1)}
          previousTestId="upstream-page-prev"
          nextTestId="upstream-page-next"
        >
          <span className="oc-upstream-pagination-page">page {list.page}</span>
        </Pagination>
      )}
    </section>
  );
}

function useLinkedPRListRefresh(enabled: boolean, numbers: string, list: UseUpstreamListResult<PR | Issue>, key: string, saved?: LinkedPRReconciliation) {
  const { loading, items, rateLimit, error, refresh } = list;
  const local = useRef<LinkedPRReconciliation>(new Map());
  const attemptedHere = useRef<ReconciliationEntry>(null);
  const rateLimited = rateLimit.limited || (error instanceof UpstreamApiError && error.envelope?.error.code === 'rate_limited');
  useEffect(() => {
    if (!enabled || loading) return;
    const checkedLinks = saved ?? local.current;
    if (!numbers) {
      checkedLinks.delete(key);
      return;
    }
    const previous = checkedLinks.get(key);
    const entry = previous?.numbers === numbers ? previous : { numbers, complete: false, attempts: 0 };
    checkedLinks.set(key, entry);
    if (rateLimited || entry.complete || entry.attempts >= 2 || attemptedHere.current === entry) return;
    // Linked PRs are authoritative evidence that a cached list may be stale.
    // Retry an unsuccessful forced read only once, on a later mount.
    const alreadyChecked = previous?.complete ? previous.numbers.split(',') : [];
    const missing = numbers.split(',').some((number) =>
      !alreadyChecked.includes(number) && !items.some((item) => item.number === Number(number)));
    if (!missing && !error) {
      entry.complete = true;
    } else if (missing) {
      attemptedHere.current = entry;
      entry.attempts++;
      void refresh(true).then((success) => { if (success) entry.complete = true; });
    }
  }, [enabled, numbers, loading, items, error, rateLimited, refresh, saved, key]);
}

// jsdom has no scrollIntoView, hence the optional call.
function scrollToCurrentBranch(section: HTMLElement | null) {
  section?.querySelector('.current-branch')?.scrollIntoView?.({ block: 'nearest' });
}
