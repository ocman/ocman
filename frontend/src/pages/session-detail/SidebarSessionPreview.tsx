import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type ReactElement, type ReactNode } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { RelativeTime } from '../../components/RelativeTime';
import { StatusBadge } from '../../components/StatusBadge';
import { SessionIdCopy } from '../../components/SessionIdCopy';
import { PRStatusBadge } from '../../components/PRStatusBadge';
import { Skeleton } from '../../components/Skeleton';
import { Tooltip } from '../../components/Tooltip';
import type { Session } from '../../lib/api';
import { formatExactDate } from '../../lib/format';
import { useModelLabel } from '../../lib/turnStats';
import { usePlatformName } from '../../lib/useCapabilities';
import { ModelLabel } from '../../components/ModelLogo';
import { prSnapshotMessage, prWorkflowApi, type PRLink } from '../../lib/prWorkflowApi';
import { useLinkedPRChecks } from '../../lib/useLinkedPRChecks';
import { useVisibleIn } from '../../lib/useVisibleIn';
import { beginLinkedPRRead, useLinkedPRState } from '../../lib/linkedPRState';
import './SidebarSessionPreview.css';

const PREVIEW_DELAY_MS = 350;
const HANDOFF_GRACE_MS = 300;
const PreviewGroup = createContext<{
  openId: string | null;
  changeOpen: (id: string, open: boolean) => void;
  recordExit: (id: string) => void;
  canHandoffTo: (id: string) => boolean;
} | null>(null);

export function SidebarSessionPreviewGroup({ children }: { children: ReactNode }) {
  const [openId, setOpenId] = useState<string | null>(null);
  const lastExit = useRef<{ id: string; until: number } | null>(null);
  const changeOpen = useCallback((id: string, open: boolean) => {
    if (open) lastExit.current = null;
    setOpenId(current => open ? id : current === id ? null : current);
  }, []);
  const group = useMemo(() => ({
    openId,
    changeOpen,
    recordExit(id: string) {
      // Crossing a drawer header can close the card before the next row is reached.
      if (openId === id) lastExit.current = { id, until: Date.now() + HANDOFF_GRACE_MS };
    },
    canHandoffTo(id: string) {
      if (openId !== null) return openId !== id;
      const exit = lastExit.current;
      return exit !== null && exit.id !== id && Date.now() < exit.until;
    },
  }), [openId, changeOpen]);
  return <PreviewGroup.Provider value={group}>{children}</PreviewGroup.Provider>;
}

function PreviewTime({ value, relative }: { value: number; relative?: boolean }) {
  const iso = value > 0 && new Date(value).toJSON();
  if (!iso) return '—';
  const exact = formatExactDate(value);
  return <time dateTime={iso}>
    {relative ? <><RelativeTime iso={iso} /> <span className="session-preview-exact">({exact})</span></> : exact}
  </time>;
}

function PreviewModel({ platform, model }: { platform: string; model?: string }) {
  const platformName = usePlatformName(platform);
  const modelLabel = useModelLabel(model ?? '');
  if (!model) return platformName || '—';
  return <>
    {platformName && <>{platformName} · </>}
    <ModelLabel model={model} muted><span title={model}>{modelLabel}</span></ModelLabel>
  </>;
}

const PR_SNAPSHOT_RETRY_MS = 5_000;
// Active PRs first, merged last; the sort is stable so link order holds within a status.
const STATUS_RANK: Record<PRLink['pr']['status'], number> = { open: 0, draft: 1, closed: 2, merged: 3 };
const prKey = ({ remote, number }: PRLink) => `${remote.host}/${remote.repo}#${number}`;

function PreviewPRTitle({ number, pr }: PRLink) {
  const title = `#${number} ${pr.title}`;
  if (!/^https?:\/\//i.test(pr.url)) return <span className="session-preview-pr-title" tabIndex={0}>{title}</span>;
  return <a className="session-preview-pr-title" href={pr.url} target="_blank" rel="noopener noreferrer">{title}</a>;
}

function PreviewPRRow({ link, current, pending }: { link: PRLink; current: boolean; pending: boolean }) {
  const ref = useRef<HTMLLIElement>(null);
  const [focused, setFocused] = useState(false);
  // Rows scrolled out of the list keep their status but do not poll CI.
  const visible = useVisibleIn(ref, '.session-preview-prs ul');
  const merged = link.pr.status === 'merged';
  const checkResult = useLinkedPRChecks(link, !merged && current && visible);
  const checks = merged ? undefined : checkResult;
  const unverified = !current ? 'status' : checks?.error || checks?.rateLimited ? 'checks' : undefined;
  return <li ref={ref} aria-busy={pending || undefined} onFocus={() => setFocused(true)} onBlur={() => setFocused(false)}>
    <PreviewPRTitle {...link} />
    {pending && <Skeleton className="session-preview-pr-skeleton" />}
    {!pending && <PRStatusBadge status={link.pr.status} ci={!unverified && checks?.loaded ? checks.state : undefined}
        checks={unverified ? undefined : checks?.checks} mergeable={current ? link.pr.mergeable : undefined}
        unverified={unverified} describeChecks showLabel={focused} showCheckLabel={focused} />}
  </li>;
}

function PreviewPullRequests({ id, platform }: Pick<Session, 'id' | 'platform'>) {
  const queryClient = useQueryClient();
  const savedKey = ['sidebar-session-preview-prs', platform, id];
  const saved = useQuery({
    queryKey: savedKey,
    queryFn: ({ signal }) => prWorkflowApi.snapshot(id, platform, signal),
    retry: false,
    refetchInterval: ({ state }) => state.status === 'success' && state.data?.snapshotStatus === 'pending' ? PR_SNAPSHOT_RETRY_MS : false,
  });
  const links = saved.data?.pullRequests ?? [];
  const snapshotStatus = saved.isSuccess ? saved.data.snapshotStatus : undefined;
  const shared = useLinkedPRState(links.map(link => ({ ...link, sessionId: id, platform })));
  const metadata = useQuery({
    queryKey: ['sidebar-session-preview-pr-metadata', platform, id, links.map(prKey)],
    queryFn: async ({ signal }) => {
      const publish = beginLinkedPRRead(queryClient);
      const result = await prWorkflowApi.metadata(id, platform, signal, undefined, true);
      if (!signal.aborted && !result.snapshotStatus) publish(result.pullRequests);
      // Metadata can discover a reconnect even when saved membership is still
      // fresh in the browser cache. Re-read membership; it alone drives retries.
      if (result.snapshotStatus && !signal.aborted) {
        void queryClient.invalidateQueries({ queryKey: savedKey, exact: true });
      }
      return result;
    },
    enabled: saved.isSuccess && links.length > 0,
    staleTime: 0,
    refetchOnMount: 'always',
    retry: false,
  });
  if (!links.length && !saved.isPending && !saved.isError && !snapshotStatus) return null;

  // React Query retains the previous head during revalidation.
  const verified = metadata.isSuccess && metadata.isFetchedAfterMount && metadata.fetchStatus === 'idle' && !metadata.data.snapshotStatus;
  const confirmed = new Set(verified ? metadata.data.pullRequests.filter(link => !link.metadataUnavailable).map(prKey) : []);
  const lastKnown = links.some(link => !confirmed.has(prKey(link)));
  // Until this preview's first live read settles, saved or cached statuses can
  // be stale (an "Open" that is already merged), so show a skeleton instead.
  // A merge is terminal, so a cached merged status is safe to show early.
  // A paused (offline) read is not in flight, so it falls back to last known.
  const firstRead = !metadata.isFetchedAfterMount && metadata.isFetching;
  const outdated = saved.isError || metadata.isError || (verified && lastKnown);

  return <div className="session-preview-prs">
    <div className="session-preview-label">Linked pull requests{links.length > 0 && !firstRead && (lastKnown || outdated) && ' (last known)'}</div>
    {saved.isPending && <div>Loading pull requests…</div>}
    {snapshotStatus && <div role="status">{prSnapshotMessage[snapshotStatus]}</div>}
    {outdated && <div>{links.length ? 'Pull request status may be outdated.' : 'Pull requests unavailable.'}</div>}
    {links.length > 0 && <ul>
      {links.map((savedLink, index) => ({ savedLink, link: shared[index] }))
        .sort((a, b) => STATUS_RANK[(a.link ?? a.savedLink).pr.status] - STATUS_RANK[(b.link ?? b.savedLink).pr.status])
        .map(({ savedLink, link }) => {
          const key = prKey(savedLink);
          return <PreviewPRRow key={key} link={link ?? savedLink} current={!!link && confirmed.has(key)} pending={firstRead ? link?.pr.status !== 'merged' : !link && metadata.isFetching} />;
        })}
    </ul>}
  </div>;
}

interface Props {
  session: Session;
  title: string;
  projectRoot: string;
  branch?: string;
  status: Session['status'];
  activityAt: number;
  draft: boolean;
  syntheticDraft?: boolean;
  children: ReactElement;
}

function PreviewContent({ session, title, projectRoot, branch, status, activityAt, draft, syntheticDraft }: Omit<Props, 'children'>) {
  const project = projectRoot.split('/').filter(Boolean).at(-1);
  const host = session.remoteName || (session.remoteId && session.remoteId !== 'local' ? 'Remote' : 'Local');

  return <>
    <div className="session-preview-header">
      <span className="session-preview-label">{draft ? 'Unsent draft' : 'Session details'}</span>
      <StatusBadge status={status} pending={session.pendingPermission || session.pendingQuestion} resetsAt={session.resetsAt} />
    </div>
    <div className="session-preview-title"><span>{title}</span><SessionIdCopy id={session.id} /></div>
    <dl className="session-preview-properties">
      <dt>Project</dt><dd>{project || '—'}</dd>
      <dt>Branch</dt><dd>{branch || '—'}</dd>
      <dt>Model</dt><dd><PreviewModel platform={session.platform} model={session.lastModel} /></dd>
      <dt>Host</dt><dd>{host}{session.stale ? ' (offline)' : ''}</dd>
      <dt>{syntheticDraft ? 'Draft created' : 'Started'}</dt><dd><PreviewTime value={session.timeCreated} /></dd>
      <dt>Last active</dt><dd><PreviewTime value={activityAt} relative /></dd>
    </dl>
    {!syntheticDraft && session.id && session.platform && <PreviewPullRequests id={session.id} platform={session.platform} />}
  </>;
}

export function SidebarSessionPreview({ children, ...details }: Props) {
  const id = useId();
  const group = useContext(PreviewGroup);
  const [standaloneOpen, setStandaloneOpen] = useState(false);
  const changeOpen = group?.changeOpen;
  useEffect(() => () => {
    changeOpen?.(id, false);
  }, [id, changeOpen]);

  // Keep each tooltip's own pointer grace area so entering a sibling row
  // doesn't get mistaken for a move toward the previous card.
  return <Tooltip
    side="right"
    delayDuration={PREVIEW_DELAY_MS}
    contentClassName="session-preview"
    interactiveLabel="Session preview"
    arrow
    open={group ? group.openId === id : standaloneOpen}
    instantHover={group ? () => group.canHandoffTo(id) : undefined}
    onTriggerPointerLeave={group ? () => group.recordExit(id) : undefined}
    onOpenChange={changeOpen ? open => changeOpen(id, open) : setStandaloneOpen}
    contentTestId="sidebar-session-preview"
    content={<PreviewContent {...details} />}
  >
    {children}
  </Tooltip>;
}
