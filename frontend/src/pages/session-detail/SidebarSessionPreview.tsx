import { createContext, useCallback, useContext, useEffect, useId, useMemo, useRef, useState, type ReactElement, type ReactNode } from 'react';
import { RelativeTime } from '../../components/RelativeTime';
import { StatusBadge } from '../../components/StatusBadge';
import { Tooltip } from '../../components/Tooltip';
import type { Session } from '../../lib/api';
import { formatExactDate } from '../../lib/format';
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
