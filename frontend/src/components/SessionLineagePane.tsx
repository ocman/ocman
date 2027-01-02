import { useMemo, useRef, useState, type CSSProperties } from 'react';
import { skipToken, useQueries, useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import type { Session } from '../lib/api';
import { useDraftSessionIds } from '../lib/composerDraft';
import { applyForgePRStatus, forgeStatusKey, type ForgeStatus } from '../lib/forgeItemStatus';
import { useConfirmedPRMerges, useLinkedPRVerification } from '../lib/linkedPRState';
import { prBadgeState } from '../lib/prBadgeState';
import { prWorkflowApi, type PRLink } from '../lib/prWorkflowApi';
import { useSessions } from '../lib/queries';
import { lineageKey, sessionLineage } from '../lib/sessionLineage';
import { isTerminalStatus } from '../lib/sessionStatus';
import { useLinkedPRChecks } from '../lib/useLinkedPRChecks';
import { linkedPRKey, useLinkedPRMetadata } from '../lib/useLinkedPRMetadata';
import { useVisibleIn } from '../lib/useVisibleIn';
import { projectRootForDirectory } from '../lib/worktrees';
import { Button } from './Control';
import { EmptyState } from './EmptyState';
import { IconButton } from './IconButton';
import { LoadingState } from './LoadingState';
import { ProjectLabel } from './ProjectLabel';
import { PRStatusBadge } from './PRStatusBadge';
import prStatusStyles from './PRStatusBadge.module.css';
import { StatusBadge } from './StatusBadge';
import './SessionLineagePane.css';

const noSessions: readonly Session[] = [];

export function SessionLineagePane({ session, sessionTree = noSessions, promptPending = false }: {
  session?: Session;
  sessionTree?: readonly Session[];
  /** The open conversation shows a prompt, which its stored row may not know yet. */
  promptPending?: boolean;
}) {
  const catalog = useSessions(undefined, { enabled: !!session });
  const family = useMemo(() => session && sessionLineage(session, sessionTree, catalog.data ?? noSessions), [session, sessionTree, catalog.data]);
  if (!session || !family) return <EmptyState>Lineage is available after the session starts.</EmptyState>;

  const currentKey = lineageKey(session);
  return (
    <section className="oc-lineage" aria-label="Session lineage">
      {catalog.isError && (
        <EmptyState role="alert">
          Could not load the session catalog. Some relatives may be missing.
          <Button variant="ghost" size="small" onClick={() => void catalog.refetch()}>Retry</Button>
        </EmptyState>
      )}
      {catalog.isPending && <LoadingState>Looking up related sessions…</LoadingState>}
      {!catalog.isPending && family.unavailableParent && <p className="oc-lineage-note">Parent session unavailable.</p>}
      <ul className="oc-lineage-tree">
        <LineageNode session={family.root} family={family} currentKey={currentKey} promptPending={promptPending}
          currentProject={projectRootForDirectory(session.directory || '')} depth={0} />
      </ul>
    </section>
  );
}

function LineageNode({ session, family, currentKey, promptPending, currentProject, depth }: {
  session: Session;
  family: ReturnType<typeof sessionLineage>;
  currentKey: string;
  promptPending: boolean;
  currentProject: string;
  depth: number;
}) {
  const key = lineageKey(session);
  const current = key === currentKey;
  const children = family.children.get(key);
  const [expanded, setExpanded] = useState<boolean>();
  const open = expanded ?? family.path.has(key);
  const title = session.title || 'Untitled session';
  const draft = useDraftSessionIds().has(session.id);
  const project = projectRootForDirectory(session.directory || '');
  const prQuery = useQuery({
    queryKey: ['session-lineage-prs', session.platform, session.id],
    queryFn: ({ signal }) => prWorkflowApi.background(session.id, session.platform, signal),
    select: result => result.pullRequests,
    staleTime: 60_000,
    retry: false,
  });
  const savedLinks = prQuery.data ?? [];
  const statuses = useQueries({ queries: savedLinks.map(link => ({
    queryKey: forgeStatusKey('pr', link.remoteId, { ...link.remote, number: link.number }),
    queryFn: skipToken,
  })) });
  const confirmedMerges = useConfirmedPRMerges(savedLinks);
  const pullRequests = savedLinks.map((link, index) => {
    const pr = applyForgePRStatus(link.pr, statuses[index].data as ForgeStatus | undefined);
    return { ...link, pr: confirmedMerges[index] ? { ...pr, status: 'merged' as const, mergeable: undefined } : pr };
  });
  const otherProject = !!project && project !== currentProject;

  return (
    <li>
      <div className="oc-lineage-row" data-current={current || undefined} style={{ '--depth': Math.min(depth, 6) } as CSSProperties}>
        {children ? <IconButton variant="ghost" size="compact"
          icon={open ? 'bi-chevron-down' : 'bi-chevron-right'}
          label={`${open ? 'Collapse' : 'Expand'} ${title}`}
          aria-expanded={open}
          onClick={() => setExpanded(!open)}
        /> : <span className="oc-lineage-leaf" aria-hidden="true" />}
        <StatusBadge
          status={session.status}
          backgroundTaskCount={Math.max(0, (session.backgroundTaskCount ?? 0) - (session.backgroundServiceCount ?? 0))}
          resetsAt={session.resetsAt}
          compact
          // Finished native subagents report to their parent, so they are never unread.
          seen={isTerminalStatus(session.status) && (session.seen || session.sourceChild)}
          pending={(current && promptPending) || session.pendingPermission || session.pendingQuestion}
          draft={draft}
          titleOverride={session.notice?.message}
        />
        <span className="oc-lineage-body">
          <Link className="oc-lineage-session" to={`/session/${encodeURIComponent(session.id)}`} aria-current={current ? 'page' : undefined} title={title}>
            {title}
          </Link>
          {(otherProject || pullRequests.length > 0 || prQuery.isError) && (
            <span className="oc-lineage-details">
              {otherProject && <ProjectLabel className="oc-lineage-project" path={project} />}
              {pullRequests.map(link => (
                <LineagePR key={linkedPRKey(link)} link={link} session={session} savedLinks={savedLinks} />
              ))}
              {prQuery.isError && <IconButton variant="ghost" size="compact" className="oc-lineage-pr-retry"
                icon="bi-exclamation-circle" label={`Could not load PRs for ${title}. Retry`}
                disabled={prQuery.isFetching} onClick={() => void prQuery.refetch()} />}
            </span>
          )}
        </span>
        {session.archived && <span className="oc-lineage-meta">Archived</span>}
      </div>
      {!!children && open && (
        <ul className="oc-lineage-branch">
          {children.map(child => <LineageNode key={lineageKey(child)} session={child} family={family} currentKey={currentKey} promptPending={promptPending} currentProject={currentProject} depth={depth + 1} />)}
        </ul>
      )}
    </li>
  );
}

function LineagePR({ link, session, savedLinks }: { link: PRLink; session: Session; savedLinks: PRLink[] }) {
  const ref = useRef<HTMLAnchorElement>(null);
  const { pr, remote, number } = link;
  const active = pr.status === 'open' || pr.status === 'draft';
  // PRs scrolled out of view or in a hidden pane do not poll CI.
  const reading = useVisibleIn(ref) && active;
  // The session's PRs share one read.
  const metadata = useLinkedPRMetadata(session.id, session.platform, savedLinks, { enabled: reading });
  const [verified] = useLinkedPRVerification([link]);
  // Results from before this view opened do not count. After that the newest
  // read by any view decides, so the Linked PRs panel cannot disagree.
  const confirmed = metadata.isFetchedAfterMount && verified === true;
  const lastKnown = active && !confirmed && (metadata.isFetchedAfterMount || metadata.isPaused);
  const checks = useLinkedPRChecks(link, reading && confirmed);
  const badge = {
    status: pr.status,
    ci: confirmed && checks.loaded ? checks.state : undefined,
    checks: confirmed ? checks.checks : undefined,
    checksPending: active && !lastKnown && (!confirmed || checks.unresolved),
  };
  return (
    <a ref={ref} className={`oc-lineage-pr ${prStatusStyles.tone}`} data-pr-tone={prBadgeState(badge, lastKnown).tone}
      href={pr.url} target="_blank" rel="noreferrer noopener"
      title={`${remote.repo}#${number} ${pr.title} (${pr.status})`}>
      <PRStatusBadge {...badge} checkError={active && confirmed && checks.error}
        mergeable={lastKnown ? undefined : pr.mergeable} verification={lastKnown ? 'status-unverified' : undefined} />#{number}
    </a>
  );
}
