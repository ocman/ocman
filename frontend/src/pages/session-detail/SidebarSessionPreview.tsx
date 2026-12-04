import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type ReactElement, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { RelativeTime } from '../../components/RelativeTime';
import { StatusBadge } from '../../components/StatusBadge';
import { Tooltip } from '../../components/Tooltip';
import type { Session } from '../../lib/api';
import { formatExactDate } from '../../lib/format';
import { prWorkflowApi, type PRLink } from '../../lib/prWorkflowApi';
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

const MAX_PREVIEW_PRS = 4;
const PR_STATUS_ICON: Record<PRLink['pr']['status'], string> = {
  open: 'bi-signpost-split',
  draft: 'bi-pencil',
  merged: 'bi-check2-circle',
  closed: 'bi-x-circle',
};

function PreviewPullRequests({ id, platform }: Pick<Session, 'id' | 'platform'>) {
  const { data, isPending, isError } = useQuery({
    queryKey: ['sidebar-session-preview-prs', platform, id],
    queryFn: ({ signal }) => prWorkflowApi.snapshot(id, platform, signal),
    retry: false,
  });
  const links = data?.pullRequests ?? [];
  if (!links.length && !isPending && !isError) return null;

  return <div className="session-preview-prs">
    <div className="session-preview-label">Linked pull requests{links.length > 0 && ' (last known)'}</div>
    {isPending && <div>Loading pull requests…</div>}
    {isError && <div>{links.length ? 'Pull request status may be outdated.' : 'Pull requests unavailable.'}</div>}
    {links.length > 0 && <ul>
      {links.slice(0, MAX_PREVIEW_PRS).map(({ number, pr, remote }) => <li key={`${remote.host}/${remote.repo}#${number}`}>
        <i className={`bi ${PR_STATUS_ICON[pr.status]} session-preview-pr-icon session-preview-pr-icon-${pr.status}`} aria-hidden="true" />
        <span className="session-preview-pr-title">#{number} {pr.title}</span>
        <span className="session-preview-pr-status">{pr.status}</span>
      </li>)}
      {links.length > MAX_PREVIEW_PRS && <li>+{links.length - MAX_PREVIEW_PRS} more in the session</li>}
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
    <div className="session-preview-title">{title}</div>
    <dl className="session-preview-properties">
      <dt>Project</dt><dd>{project || '—'}</dd>
      <dt>Branch</dt><dd>{branch || '—'}</dd>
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
    arrow
    open={group ? group.openId === id : undefined}
    instantHover={group ? () => group.canHandoffTo(id) : undefined}
    onTriggerPointerLeave={group ? () => group.recordExit(id) : undefined}
    onOpenChange={changeOpen && (open => changeOpen(id, open))}
    contentTestId="sidebar-session-preview"
    content={<PreviewContent {...details} />}
  >
    {children}
  </Tooltip>;
}
