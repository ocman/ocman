import { useCallback, useEffect, useRef, useState } from 'react';
import type { ChangesSidebarTab } from '../lib/uiStore';
import { SessionChangesSidebar, type PaneSummary } from './SessionChangesSidebar';
import { WorkingTreeChangesSidebar } from './WorkingTreeChangesSidebar';
import { SessionInfoSidebar } from './SessionInfoSidebar';
import { SessionLineagePane } from './SessionLineagePane';
import { UpstreamPane } from './upstream/UpstreamPane';
import { ErrorBoundary } from './ErrorBoundary';
import type { Session, SessionInfoCommit } from '../lib/api';
import type { MessageBookmark, MessageBookmarkGroup } from '../lib/messageBookmarks';
import { MessageBookmarksPane } from './MessageBookmarksPane';
import { PluginPane } from './PluginPane';
import { ArtifactsPane } from './ArtifactsPane';
import type { PluginPane as PluginPaneDescriptor } from '../lib/pluginPanes';
import type { ProjectTarget } from '../lib/useProjectTarget';
import { PaneHeader } from './RightPanelPaneHeader';
import { LinkPullRequestModal } from './upstream/LinkPullRequestModal';

export interface PaneProps {
  tab: ChangesSidebarTab;
  sessionId: string;
  platformId: string | undefined;
  directory: string | undefined;
  dirtyTick?: number;
  // Forwarded to SessionInfoSidebar's Session section. Other panes
  // ignore it. Tokens and Todos for the same pane come from the
  // /api/session/{id}/info endpoint, not from props.
  session?: Session;
  sessionTree?: readonly Session[];
  promptPending?: boolean;
  messageBookmarkGroups: MessageBookmarkGroup[];
  selectedMessageBookmarkKey: string | null;
  onRemoveMessageBookmark: (bookmark: MessageBookmark) => void;
  onScrollToMessageBookmark: (bookmark: MessageBookmark) => void;
  onNavigateCommit?: (commit: SessionInfoCommit) => void;
  commitSourceStatus?: string | null;
  // Upstream remotes for the current project. Only the 'upstream' pane
  // consumes this; the other panes ignore it. Resolved at RightPanel
  // level so we don't re-detect per pane. upstreamTarget is the project
  // directory/owner they were detected for (pinned across sibling worktrees).
  upstreamTarget: ProjectTarget;
  upstreams: import('../lib/upstreamApi').Upstream[];
  upstreamLoading: boolean;
  upstreamError: string | null;
  refreshUpstreams: () => void;
  pluginPane?: PluginPaneDescriptor;
  tabLabels?: Record<string, string>;
  divider: boolean;
  size: number;
  // When non-null, the pane header doubles as a resize handle for
  // the boundary between pane[resizeAboveIdx] and this pane.
  resizeAboveIdx: number | null;
  openTabs: ChangesSidebarTab[];
  sizes: number[];
  onResize: (idx: number, beforeSize: number, afterSize: number) => void;
}

export function Pane({
  tab,
  sessionId,
  platformId,
  directory,
  dirtyTick,
  session,
  sessionTree,
  promptPending,
  messageBookmarkGroups,
  selectedMessageBookmarkKey,
  onRemoveMessageBookmark,
  onScrollToMessageBookmark,
  onNavigateCommit,
  commitSourceStatus,
  upstreamTarget,
  upstreams,
  upstreamLoading,
  upstreamError,
  refreshUpstreams,
  pluginPane,
  tabLabels,
  divider,
  size,
  resizeAboveIdx,
  openTabs,
  sizes,
  onResize,
}: PaneProps) {
  // Children push their summary up via onSummaryChange so we can
  // render it next to the title without coupling RightPanel to
  // each view's data hook.
  const [summary, setSummary] = useState<PaneSummary>({ files: 0, additions: 0, deletions: 0 });
  // useCallback keeps the function reference stable across renders
  // so the child's effect doesn't loop (it depends on
  // onSummaryChange identity).
  const handleSummary = useCallback((s: PaneSummary) => setSummary(s), []);

  // Refresh callback exposed by the embedded sidebar. Held in a ref
  // so re-renders don't reset it; surfaced through state only so the
  // refresh button knows when the callback is actually wired up.
  const refreshRef = useRef<(() => void) | null>(null);
  const [hasRefresh, setHasRefresh] = useState(false);
  const handleRefresh = useCallback((fn: () => void) => {
    refreshRef.current = fn;
    setHasRefresh(true);
  }, []);
  const onRefreshClick = useCallback(() => {
    refreshRef.current?.();
  }, []);
  const previousUpstreamSession = useRef<{ id: string; owner: string; directory: string | undefined } | null>(null);
  useEffect(() => {
    if (tab !== 'upstream' || session?.id !== sessionId) return;
    const previous = previousUpstreamSession.current;
    // ponytail: new projects already fetch; only refresh a retained list.
    if (previous && previous.id !== sessionId && previous.owner === upstreamTarget.remoteId && previous.directory === upstreamTarget.directory) {
      refreshRef.current?.();
    }
    previousUpstreamSession.current = { id: sessionId, owner: upstreamTarget.remoteId, directory: upstreamTarget.directory };
  }, [tab, session?.id, sessionId, upstreamTarget.remoteId, upstreamTarget.directory]);
  // Mirror the embedded sidebar's loading flag so the refresh button
  // in the pane header can spin its icon while a request is in flight.
  const [loading, setLoading] = useState(false);
  const handleLoadingChange = useCallback((next: boolean) => setLoading(next), []);
  const [linkTarget, setLinkTarget] = useState<string | null>(null);
  const [linksVersion, setLinksVersion] = useState(0);
  const sessionKey = `${platformId}:${sessionId}`;

  // Same ref+flag dance as refresh, for the pane's fullscreen diff
  // browser. Only the diff panes wire it up; the rest never set the
  // flag so no button appears.
  const fullscreenRef = useRef<(() => void) | null>(null);
  const [hasFullscreen, setHasFullscreen] = useState(false);
  const handleFullscreen = useCallback((fn: () => void) => {
    fullscreenRef.current = fn;
    setHasFullscreen(true);
  }, []);
  const onFullscreenClick = useCallback(() => {
    fullscreenRef.current?.();
  }, []);

  return (
    <>
      <PaneHeader
        tab={tab}
        tabLabels={tabLabels}
        pluginPane={pluginPane}
        divider={divider}
        summary={summary}
        hasRefresh={hasRefresh}
        loading={loading}
        onRefreshClick={onRefreshClick}
        hasFullscreen={hasFullscreen}
        onFullscreenClick={onFullscreenClick}
        resizeAboveIdx={resizeAboveIdx}
        openTabs={openTabs}
        sizes={sizes}
        onResize={onResize}
      />
      <div className="oc-right-panel-pane" style={{ flexGrow: size, flexBasis: 0 }}>
        {/* Each pane gets its own boundary so a crash in one (bad diff
            payload, broken markdown, etc.) doesn't take the other panes
            down. resetKey on sessionId clears stale crashes when the user
            switches sessions. */}
        <ErrorBoundary name={`right-panel:${tab}`} inline resetKey={sessionId}>
          {tab === 'info' && (
            <SessionInfoSidebar
              sessionId={sessionId}
              platformId={platformId}
              dirtyTick={dirtyTick}
              session={session}
              onSummaryChange={handleSummary}
              onRefresh={handleRefresh}
              onLoadingChange={handleLoadingChange}
              onNavigateCommit={onNavigateCommit}
              commitSourceStatus={commitSourceStatus}
            />
          )}
          {tab === 'lineage' && (
            <SessionLineagePane key={sessionKey} session={session?.id === sessionId ? session : undefined} sessionTree={sessionTree} promptPending={promptPending} />
          )}
          {tab === 'session' && (
            <SessionChangesSidebar
              sessionId={sessionId}
              platformId={platformId}
              dirtyTick={dirtyTick}
              onSummaryChange={handleSummary}
              onRefresh={handleRefresh}
              onLoadingChange={handleLoadingChange}
              onFullscreen={handleFullscreen}
            />
          )}
          {tab === 'working-tree' && (
            <WorkingTreeChangesSidebar
              directory={directory}
              remoteId={session?.remoteId || upstreamTarget.remoteId}
              dirtyTick={dirtyTick}
              onSummaryChange={handleSummary}
              onRefresh={handleRefresh}
              onLoadingChange={handleLoadingChange}
              onFullscreen={handleFullscreen}
            />
          )}
          {tab === 'bookmarks' && (
            <MessageBookmarksPane
              groups={messageBookmarkGroups}
              selectedKey={selectedMessageBookmarkKey}
              onRemove={onRemoveMessageBookmark}
              onScrollToMessage={onScrollToMessageBookmark}
            />
          )}
          {tab === 'upstream' && upstreamError && (
            <div role="alert">
              {upstreamError} <button type="button" onClick={refreshUpstreams}>Retry</button>
            </div>
          )}
          {tab === 'upstream' && (
            <UpstreamPane
              sessionId={sessionId}
              directory={upstreamTarget.directory}
              linksVersion={linksVersion}
              onLinkPullRequest={session?.id === sessionId && platformId ? () => setLinkTarget(sessionKey) : undefined}
              projectId={upstreamTarget.projectId}
              currentDirectory={directory}
              sessionBranch={session?.id === sessionId ? session?.branch : undefined}
              actionsEnabled={session?.id === sessionId && !!directory}
              remoteId={upstreamTarget.remoteId} launchPlatform={platformId}
              upstreams={upstreams}
              upstreamLoading={upstreamLoading}
              upstreamsReady={!upstreamLoading && !upstreamError}
              onSummaryChange={handleSummary}
              onRefresh={handleRefresh}
              onLoadingChange={handleLoadingChange}
            />
          )}
          {pluginPane && (
            <PluginPane
              pane={pluginPane}
              directory={directory}
              onRefresh={handleRefresh}
              onLoadingChange={handleLoadingChange}
            />
          )}
          {tab === 'artifacts' && (
            <ArtifactsPane sessionId={session?.id === sessionId ? session.id : undefined} platformId={platformId} directory={directory} remoteId={session?.remoteId || upstreamTarget.remoteId} />
          )}
        </ErrorBoundary>
      </div>
      {tab === 'upstream' && linkTarget === sessionKey && platformId && <LinkPullRequestModal
        key={sessionKey}
        sessionId={sessionId}
        platform={platformId}
        upstreams={upstreams}
        onClose={() => setLinkTarget(null)}
        onLinked={() => { setLinksVersion((value) => value + 1); setLinkTarget(null); }}
      />}
    </>
  );
}
