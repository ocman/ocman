import { createContext, useContext, useEffect, useId, useMemo, useState, type Dispatch, type ReactElement, type ReactNode, type SetStateAction } from 'react';
import { RelativeTime } from '../../components/RelativeTime';
import { StatusBadge } from '../../components/StatusBadge';
import { Tooltip } from '../../components/Tooltip';
import type { Session } from '../../lib/api';
import { formatExactDate } from '../../lib/format';
import './SidebarSessionPreview.css';

const PREVIEW_DELAY_MS = 350;
const PreviewGroup = createContext<{
  openId: string | null;
  setOpenId: Dispatch<SetStateAction<string | null>>;
} | null>(null);

export function SidebarSessionPreviewGroup({ children }: { children: ReactNode }) {
  const [openId, setOpenId] = useState<string | null>(null);
  const group = useMemo(() => ({ openId, setOpenId }), [openId]);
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
  const setOpenId = group?.setOpenId;
  useEffect(() => () => {
    setOpenId?.(current => current === id ? null : current);
  }, [id, setOpenId]);

  // Keep each tooltip's own pointer grace area so entering a sibling row
  // doesn't get mistaken for a move toward the previous card.
  return <Tooltip
    side="right"
    delayDuration={PREVIEW_DELAY_MS}
    contentClassName="session-preview"
    arrow
    open={group ? group.openId === id : undefined}
    instantHover={!!group?.openId && group.openId !== id}
    onOpenChange={setOpenId && (open => setOpenId(current => open ? id : current === id ? null : current))}
    contentTestId="sidebar-session-preview"
    content={<PreviewContent {...details} />}
  >
    {children}
  </Tooltip>;
}
