import { memo, useState, type CSSProperties } from 'react';
import type { GitInfo, Session } from '../../lib/api';
import { cleanTitle } from '../../lib/format';
import { projectRootForDirectory } from '../../lib/worktrees';
import { isTerminalStatus } from '../../lib/sessionStatus';
import { StatusBadge } from '../../components/StatusBadge';
import { ShortPath, GitStatusLine } from '../../components/SessionTable';
import { remoteLog } from '../../lib/remoteLog';
import { ArchiveButton } from '../../components/ArchiveButton';
import { SnoozeButton } from '../../components/SnoozeButton';
import { SidebarRestoreButton } from './SidebarRestoreButton';
import { HostBadge } from '../../components/HostBadge';
import { useHoverPrefetch } from './sessionPrefetch';
import { SidebarRow } from './SidebarRow';
import { SidebarSessionPreview } from './SidebarSessionPreview';
import { useSessionSwipe } from '../../lib/useSessionSwipe';
import { countRender } from '../../lib/perfMonitor';
import { RelativeTime } from '../../components/RelativeTime';
import '../../components/SessionSwipe.css';

export interface SidebarSessionRowProps {
  session: Session;
  /** Nesting depth for child sessions. */
  depth?: number;
  active: boolean;
  activeId: string | undefined;
  /** SSE-derived status for the active row; the poll value lags it. */
  activeDisplayStatus: Session['status'];
  archiving: boolean;
  draft: boolean;
  syntheticDraft?: boolean;
  debugMode: boolean;
  gitInfo: GitInfo | undefined;
  onNavigateToSession: (id: string, platform?: string) => void;
  onArchiveSession: (e: React.MouseEvent, session: Session) => void;
  onPinSession: (e: React.MouseEvent, session: Session) => void;
}

/** Sidebar card, compact for nested native agents. */
export const SidebarSessionRow = memo(function SidebarSessionRow({
  session: sib,
  depth = 0,
  active,
  activeId,
  activeDisplayStatus,
  archiving,
  draft,
  syntheticDraft,
  debugMode,
  gitInfo: currentGitInfo,
  onNavigateToSession,
  onArchiveSession,
  onPinSession,
}: SidebarSessionRowProps) {
  countRender('SidebarSessionRow');
  const gitInfo = currentGitInfo ?? (sib.branch ? { branch: sib.branch, ahead: 0, behind: 0, dirty: false } : undefined);
  const activityAt = sib.lastMessageAt || sib.timeUpdated;
  // Independent subsessions keep their own project/branch card. Native agents
  // remain compact. Keep nesting inside SidebarRow so selection covers the gutter.
  const flat = depth === 0 || !sib.sourceChild;
  const [snoozeOpen, setSnoozeOpen] = useState(false);
  const [snoozing, setSnoozing] = useState(false);
  const swipe = useSessionSwipe({ disabled: archiving || snoozeOpen || snoozing,
    onArchive: event => onArchiveSession(event, sib), onSnooze: () => setSnoozeOpen(true) });
  // For the currently-viewed session we trust the SSE-derived status
  // over the last poll (OpenCode's DB can lag SSE by several seconds;
  // using the poll value here would leave the sidebar pulse running
  // after the composer has already gone idle).
  const displayStatus = active ? activeDisplayStatus : sib.status;
  const prefetch = useHoverPrefetch(sib.id, sib.platform);
  const projectRoot = projectRootForDirectory(sib.directory || '');
  const title = cleanTitle(sib.title) || 'Untitled';
  const isWorktree = !!sib.directory && sib.directory !== projectRoot;
  const statusBadge = (
    <StatusBadge
      status={displayStatus}
      backgroundTaskCount={Math.max(0, (sib.backgroundTaskCount ?? 0) - (sib.backgroundServiceCount ?? 0))}
      resetsAt={sib.resetsAt}
      compact
      seen={isTerminalStatus(displayStatus) && sib.seen}
      pending={sib.pendingPermission || sib.pendingQuestion}
      draft={draft}
      titleOverride={sib.notice?.message}
    />
  );
  const row = (
    <SidebarRow
      {...swipe}
      aria-busy={archiving || snoozing}
      data-perf="session-row"
      data-session-key={`recent:${sib.platform}:${sib.id}`}
      active={active}
      ignoreNestedTooltipHover
      archiving={archiving}
      flat={flat}
      className={`session-swipe-row${depth > 0 ? ' session-sidebar-item-child' : ''}`}
      onPointerEnter={active ? undefined : prefetch.onPointerEnter}
      onRowPointerLeave={active ? undefined : prefetch.onPointerLeave}
      onBlur={active ? undefined : prefetch.onBlur}
      onFocus={(event) => {
        // Nested pin/snooze/archive controls and git hints keep their own focus behavior.
        if (event.target !== event.currentTarget) event.preventDefault();
        if (!active) prefetch.onFocus();
      }}
      onClick={() => {
        if (debugMode) {
          remoteLog.info('[ocman:nav] sidebar click', {
            from: activeId,
            to: sib.id,
            at: performance.now(),
          });
        }
        onNavigateToSession(sib.id, sib.platform);
      }}
      // Middle click archives the row. preventDefault on mousedown stops
      // the browser's middle-click autoscroll from kicking in.
      onMouseDown={(e) => { if (e.button === 1) e.preventDefault(); }}
      onAuxClick={(e) => {
        if (e.button !== 1) return;
        e.preventDefault();
        onArchiveSession(e, sib);
      }}
      onKeyDown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          if (debugMode) {
            remoteLog.info('[ocman:nav] sidebar key', {
              from: activeId,
              to: sib.id,
              at: performance.now(),
            });
          }
          onNavigateToSession(sib.id, sib.platform);
        }
      }}
    >
      {depth > 0 && (
        <span
          className="session-child-branch"
          style={{ '--depth': depth } as CSSProperties}
          aria-hidden="true"
        >
          &#9492;&#9472;
        </span>
      )}
      {!flat && statusBadge}
      <span className="session-sidebar-item-body">
        {flat && (
          <span className="session-sidebar-project">
            {statusBadge}
            <span className="session-sidebar-project-path">
              <ShortPath path={isWorktree ? projectRoot : sib.directory} />
            </span>
            <HostBadge showIcon alwaysShow={!!sib.remoteId && sib.remoteId !== 'local'}
              remoteId={sib.remoteId} remoteName={sib.remoteName} stale={sib.stale} />
            <span className="session-sidebar-time" title={new Date(activityAt).toLocaleString()}>
              <RelativeTime iso={new Date(activityAt).toJSON() ?? ''} compact />
            </span>
          </span>
        )}
        <span className="session-sidebar-title">
          {title}
        </span>
        {flat && (
          <span className="session-sidebar-git-slot">
            <GitStatusLine info={gitInfo} icon={isWorktree ? 'worktree' : 'branch'} pending={{ stale: !!sib.stale }} />
          </span>
        )}
      </span>
      <span className="session-sidebar-meta">
        {!flat && (
          <span className="session-sidebar-time" title={new Date(activityAt).toLocaleString()}>
            <RelativeTime iso={new Date(activityAt).toJSON() ?? ''} compact />
          </span>
        )}
        <span className="session-sidebar-actions">
          <SnoozeButton session={sib} disabled={archiving} open={snoozeOpen} onOpenChange={setSnoozeOpen} onBusyChange={setSnoozing} />
          <button
            type="button"
            className={`session-pin-btn session-sidebar-pin-btn${sib.pinned ? ' pinned' : ''}`}
            onClick={(e) => onPinSession(e, sib)}
            title={sib.pinned ? 'Unpin session' : 'Pin session'}
            aria-label={sib.pinned ? 'Unpin session' : 'Pin session'}
          >
            <i className={`bi ${sib.pinned ? 'bi-pin-fill' : 'bi-pin'}`} aria-hidden="true" />
          </button>
          {sib.archived || sib.snoozedUntil ? <SidebarRestoreButton session={sib} disabled={archiving || snoozing} onBusyChange={setSnoozing} /> :
            <ArchiveButton className="session-sidebar-archive-btn" label="Archive session"
              onClick={(e) => onArchiveSession(e, sib)} disabled={archiving} />}
        </span>
      </span>
    </SidebarRow>
  );
  return <SidebarSessionPreview session={sib} title={title} projectRoot={projectRoot}
    branch={gitInfo?.branch} status={displayStatus} activityAt={activityAt} draft={draft} syntheticDraft={syntheticDraft}>
    {row}
  </SidebarSessionPreview>;
});
