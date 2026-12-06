import { useState } from 'react';
import { Link } from 'react-router-dom';
import type { CIState, PR } from '../../lib/upstreamApi';
import { fetchPRChecks } from '../../lib/upstreamApi';
import { prChecksCacheKey } from '../../lib/prChecksCache';
import { CI_LABEL, usePRChecks } from '../../lib/usePRChecks';
import { usePRMergeability } from '../../lib/usePRMergeability';
import type { ChecksState } from '../../lib/usePRChecks';
import { ExpandableRow } from './ExpandableRow';
import { PRStatusBadge } from '../PRStatusBadge';
import './PRRow.css';

interface PRRowProps {
  pr: PR;
  /** Where launches run; undefined disables them. */
  directory: string | undefined;
  /**
   * Directory the CI checks are fetched for. Defaults to `directory`; pinned
   * to the project so a sibling-worktree switch keeps loaded checks.
   */
  checksDirectory?: string;
  remoteId: string;
  remote: string;
  /**
   * The branch currently checked out in the project's working tree.
   * When this matches the PR's source branch (and the PR isn't from
   * a fork), the row is highlighted so the user can quickly spot the
   * PR that corresponds to whatever they're working on locally.
   * Undefined when git info is still loading or unavailable.
   */
  currentBranch?: string;
}

/**
 * PRRow renders a single PR row with an inline-expand affordance.
 *
 * Click anywhere on the collapsed row (except the link) to expand.
 * Click the title/header again to collapse. Only one row is expanded
 * at a time within a list — collapse is opt-in here, the parent
 * doesn't enforce single-expansion in v1 (matches the "best-effort"
 * note in FR-7; can be tightened later).
 */
export function PRRow({ pr, directory, checksDirectory = directory ?? '', remoteId, remote, currentBranch }: PRRowProps) {
  const [visible, setVisible] = useState(false);
  const sha = pr.headSha ?? '';
  const loadChecks = (signal: AbortSignal, refresh: boolean) => fetchPRChecks({ dir: checksDirectory, remoteId, remote, sha, signal, refresh });
  const checks = usePRChecks(prChecksCacheKey(pr.host, pr.repo, sha), `${remoteId}\0${checksDirectory}\0${remote}\0${sha}`, visible && !!sha, loadChecks);
  const { mergeable, approved } = usePRMergeability(pr, checksDirectory, remoteId, remote, visible);
  const active = pr.status === 'open' || pr.status === 'draft';
  const unmergeable = active && (pr.status === 'draft' || mergeable === false);
  const mergeLabel = active ? (unmergeable ? 'Not mergeable' : mergeable === true ? 'Mergeable' : 'Mergeability unknown') : undefined;

  // Cross-fork PRs share their head branch name with the user's
  // local tree by coincidence at best (different repo entirely), so
  // skip the match in that case to avoid false positives.
  const isCurrentBranch =
    !pr.crossFork && !!currentBranch && pr.branch === currentBranch;

  // The CI dot is always rendered for PRs (grey/unknown until the
  // fetch, which starts once the row is visible, resolves). We can only *fetch* a status when the forge
  // reported a head SHA, so gate the fetch — not the dot — on that.
  // This keeps the indicator visible (and its absence meaningful)
  // even when a forge omits the SHA.
  const canFetchCI = !!pr.headSha;

  return (
    <ExpandableRow
      type="pr"
      number={pr.number}
      title={pr.title}
      body={pr.body}
      author={pr.author}
      status={pr.status}
      updatedAt={pr.updatedAt}
      labels={pr.labels}
      assignees={pr.assignees}
      url={pr.url}
      host={pr.host}
      repo={pr.repo}
      directory={directory}
      remoteId={remoteId}
      remote={remote}
      crossFork={pr.crossFork}
      className={isCurrentBranch ? 'current-branch' : undefined}
      onVisibleChange={setVisible}
      summaryStatus={<>
        <PRStatusBadge status={pr.status} ci={checks.error || !canFetchCI ? undefined : checks.state} mergeable={mergeable} showLabel />
        <CIDot state={canFetchCI ? checks.state : 'unknown'} prNumber={pr.number} mergeLabel={mergeLabel} approved={approved === true} />
      </>}
      summarySuffix={<>
        {pr.sessions?.map(session => (
          <Link
            key={`${session.platform}:${session.sessionId}`}
            className="oc-upstream-session-link"
            to={`/session/${encodeURIComponent(session.sessionId)}?platform=${encodeURIComponent(session.platform)}`}
            title={`${session.platform}: ${session.sessionId}`}
          >
            {(pr.sessions?.length ?? 0) > 1 ? `Open session ${session.sessionId}` : 'Open session'}
          </Link>
        ))}
        {isCurrentBranch ? (
          <span
            className="oc-upstream-row-current-branch"
            title={`Matches your current branch: ${pr.branch}`}
            data-testid={`pr-row-${pr.number}-current-branch`}
          >
            current
          </span>
        ) : undefined}
      </>}
      detailBeforeBody={pr.crossFork ? (
        <div className="oc-upstream-row-fork-note">
          Cross-fork PR — worktree launch will fetch the PR ref.
        </div>
      ) : undefined}
      detailAfterBody={canFetchCI ? <CIChecks checks={checks} prNumber={pr.number} /> : undefined}
    />
  );
}

function CIDot({ state, prNumber, mergeLabel, approved }: { state: CIState; prNumber: number; mergeLabel?: string; approved: boolean }) {
  const label = [CI_LABEL[state], mergeLabel, approved ? 'Approved' : undefined].filter(Boolean).join(' · ');
  return (
    <span
      className={`oc-upstream-ci-dot oc-upstream-ci-dot-${state}`}
      title={label}
      aria-label={label}
      role="img"
      data-testid={`pr-row-${prNumber}-ci`}
    >
      {approved && <svg className="oc-upstream-ci-approved" width="9" height="9" viewBox="0 0 12 12" aria-hidden="true" data-testid={`pr-row-${prNumber}-approved`}>
        <path d="m2 6 3 3 5-6" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
      </svg>}
    </span>
  );
}

function CIChecks({ checks, prNumber }: { checks: ChecksState; prNumber: number }) {
  if (checks.loading && !checks.loaded) {
    return <div className="oc-upstream-ci-checks oc-upstream-ci-loading">Loading checks…</div>;
  }
  if (checks.error) {
    return <div className="oc-upstream-ci-checks oc-upstream-ci-error">Failed to load checks.</div>;
  }
  if (!checks.loaded || checks.checks.length === 0) {
    return <div className="oc-upstream-ci-checks oc-upstream-ci-empty">No CI checks.</div>;
  }
  return (
    <ul className="oc-upstream-ci-checks" data-testid={`pr-detail-${prNumber}-checks`}>
      {checks.checks.map((c, i) => (
        <li key={`${c.name}-${i}`} className="oc-upstream-ci-check">
          <span className={`oc-upstream-ci-dot oc-upstream-ci-dot-${c.state}`} aria-hidden="true" />
          {c.url ? (
            <a href={c.url} target="_blank" rel="noreferrer noopener" className="oc-upstream-ci-check-name">
              {c.name || '(unnamed check)'}
            </a>
          ) : (
            <span className="oc-upstream-ci-check-name">{c.name || '(unnamed check)'}</span>
          )}
          <span className="oc-upstream-ci-check-state">{c.state}</span>
        </li>
      ))}
    </ul>
  );
}
