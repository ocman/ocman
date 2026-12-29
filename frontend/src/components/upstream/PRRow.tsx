import { useState } from 'react';
import { Link } from 'react-router-dom';
import type { PR } from '../../lib/upstreamApi';
import { fetchPRChecks } from '../../lib/upstreamApi';
import { useCurrentForgePR } from '../../lib/forgeItemStatus';
import { prChecksCacheKey } from '../../lib/prChecksCache';
import { usePRChecks } from '../../lib/usePRChecks';
import { usePRMergeability } from '../../lib/usePRMergeability';
import type { ChecksState } from '../../lib/usePRChecks';
import { ExpandableRow } from './ExpandableRow';
import { SessionList } from '../PullRequestSessions';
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
export function PRRow({ pr: snapshot, directory, checksDirectory = directory ?? '', remoteId, remote, currentBranch }: PRRowProps) {
  const pr = useCurrentForgePR(remoteId, snapshot);
  const [visible, setVisible] = useState(false);
  const sha = pr.headSha ?? '';
  const loadChecks = (signal: AbortSignal, refresh: boolean) => fetchPRChecks({ dir: checksDirectory, remoteId, remote, sha, signal, refresh });
  const checks = usePRChecks(prChecksCacheKey(pr.host, pr.repo, sha), `${remoteId}\0${checksDirectory}\0${remote}\0${sha}`, visible && !!sha, loadChecks);
  const { mergeable, approved } = usePRMergeability(pr, checksDirectory, remoteId, remote, visible);

  // Cross-fork PRs share their head branch name with the user's
  // local tree by coincidence at best (different repo entirely), so
  // skip the match in that case to avoid false positives.
  const isCurrentBranch =
    !pr.crossFork && !!currentBranch && pr.branch === currentBranch;

  const checksPending = !!sha && !checks.loaded && !checks.error;
  const ci = checksPending || (checks.error && !checks.loaded) ? undefined : checks.state;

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
      summaryDescription={isCurrentBranch ? 'Matches current branch' : undefined}
      onVisibleChange={setVisible}
      summaryStatus={<PRStatusBadge status={pr.status} ci={ci} checks={checks.checks} checksPending={checksPending} checkError={checks.error} mergeable={mergeable} approved={approved} showLabel />}
      sessionLinks={<PRRowSessions sessions={pr.sessions ?? []} label={`PR #${pr.number}`} />}
      detailBeforeBody={pr.crossFork ? (
        <div className="oc-upstream-row-fork-note">
          Cross-fork PR — worktree launch will fetch the PR ref.
        </div>
      ) : undefined}
      detailAfterBody={sha ? <CIChecks checks={checks} prNumber={pr.number} /> : undefined}
    />
  );
}

function PRRowSessions({ sessions, label }: { sessions: NonNullable<PR['sessions']>; label: string }) {
  if (sessions.length === 0) return null;
  if (sessions.length > 1) {
    return <SessionList iconOnly label={label} sessions={sessions.map((session) => ({
      ...session, title: session.title || session.sessionId, directory: session.directory ?? '',
    }))} />;
  }
  const [{ platform, sessionId }] = sessions;
  return (
    <Link
      className="oc-upstream-session-icon"
      to={`/session/${encodeURIComponent(sessionId)}?platform=${encodeURIComponent(platform)}`}
      aria-label="Open session"
      title={`Open session: ${platform}: ${sessionId}`}
    >
      <i className="bi bi-chat-left-text" aria-hidden="true" />
    </Link>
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
