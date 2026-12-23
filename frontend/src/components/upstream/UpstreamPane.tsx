import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import './UpstreamPane.css';
import type { StateFilter, Upstream } from '../../lib/upstreamApi';
import type { PaneSummary } from '../SessionChangesSidebar';
import { useGitInfo } from '../../lib/useGitInfo';
import { ProjectLabel } from '../ProjectLabel';
import { UpstreamRemoteGroup, type LinkedPRReconciliation } from './UpstreamRemoteGroup';
import { LaunchPlatformContext } from './launchPlatform';
import { clearPRChecksCache } from '../../lib/prChecksCache';
import { useUpstreamPreferences } from '../../lib/upstreamPreferences';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '../Tabs';
import { UpstreamFilters } from './UpstreamFilters';
import { onGitCommand } from '../../lib/useGlobalEvents';
import { Spinner } from '../Spinner';
import { SessionPullRequests } from './SessionPullRequests';
import { IconButton } from '../IconButton';
import type { PRLink } from '../../lib/prWorkflowApi';

const EMPTY_LINKS: PRLink[] = [];

function UpstreamDetectionStatus() {
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    // ponytail: delay only the status; upstream detection still starts immediately.
    const timeout = setTimeout(() => setVisible(true), 200);
    return () => clearTimeout(timeout);
  }, []);
  return visible ? <div className="oc-upstream-empty" role="status" aria-label="Loading upstreams"><Spinner /></div> : null;
}

interface UpstreamPaneProps {
  sessionId?: string;
  linksVersion?: number;
  onLinkPullRequest?: () => void;
  launchPlatform?: string;
  /** Project directory the upstreams were detected for; keys the lists. */
  directory: string | undefined;
  projectId?: string;
  /**
   * The session's own checkout (e.g. a sibling worktree). Drives the
   * current-branch highlight and where row actions launch. Defaults to
   * `directory`. Changing it alone never reloads the lists.
   */
  currentDirectory?: string;
  sessionBranch?: string;
  /**
   * False while the active session is unresolved: the retained list stays
   * visible but launches are disabled so they can't target the previous
   * checkout or owner.
   */
  actionsEnabled?: boolean;
  remoteId: string;
  upstreams: Upstream[];
  upstreamLoading?: boolean;
  /** Hide controls only after detection confirms there are no supported upstreams. */
  upstreamsReady?: boolean;
  // RightPanel API parity. PaneSummary isn't meaningful for the
  // upstream view (no +/- diff counts) so we emit zeros once on
  // mount; the parent renders no numbers next to the title.
  onSummaryChange?: (summary: PaneSummary) => void;
  onRefresh?: (refresh: () => void) => void;
  onLoadingChange?: (loading: boolean) => void;
}

type Tab = 'prs' | 'issues';

/**
 * UpstreamPane renders the PR & Issue browser inside the RightPanel.
 *
 * Layout:
 *
 *   [Linked PRs | PRs | Issues]   ← Linked PRs appears only when the session has links
 *   ─────────────
 *   <filters: open|closed|all + mine toggle>
 *   <per-remote group(s)>
 *     <header: github.com / forgejo host (only shown when >1 remote)>
 *     <list of rows>
 *     <pagination (prev / next)>
 *
 * State scoped per-tab so flipping between PRs and Issues doesn't
 * reset filters or pagination of the other tab.
 */
export function UpstreamPane({
  sessionId,
  linksVersion,
  onLinkPullRequest,
  directory,
  projectId,
  currentDirectory = directory,
  sessionBranch,
  actionsEnabled = true,
  remoteId,
  launchPlatform,
  upstreams,
  upstreamLoading = false,
  upstreamsReady = true,
  onRefresh,
  onLoadingChange,
  onSummaryChange,
}: UpstreamPaneProps) {
  const { infos: gitInfos } = useGitInfo(remoteId === 'local' && currentDirectory && upstreams.length > 0 ? [currentDirectory] : [], remoteId);
  const currentBranch = (currentDirectory && gitInfos[currentDirectory]?.branch) || sessionBranch;
  const launchDirectory = actionsEnabled ? currentDirectory : undefined;
  const linkScope = JSON.stringify([launchPlatform, sessionId]);
  const [loadedLinks, setLoadedLinks] = useState({ scope: '', links: EMPTY_LINKS });
  const [browseScope, setBrowseScope] = useState<string>();
  const onLinksLoaded = useCallback((links: PRLink[]) => {
    setLoadedLinks({ scope: linkScope, links });
    if (links.length === 0) setBrowseScope(undefined);
  }, [linkScope]);
  const linkedPRs = loadedLinks.scope === linkScope ? loadedLinks.links : EMPTY_LINKS;
  const hasLinks = linkedPRs.length > 0;
  const canBrowse = !upstreamsReady || upstreams.length > 0;
  // Keep the reconciliation guard, not the list or its queries, alive across tabs.
  const checkedLinks = useMemo<LinkedPRReconciliation>(() => new Map(), [remoteId, directory]); // eslint-disable-line react-hooks/exhaustive-deps -- Reset for a different project checkout.

  const { tab, prState, issueState, prMine, issueMine } = useUpstreamPreferences((state) => state.preferences);
  const setPreferences = useUpstreamPreferences((state) => state.setPreferences);
  const activeTab = hasLinks && (!canBrowse || browseScope !== linkScope) ? 'linked' : tab;
  const [refreshVersion, setRefreshVersion] = useState(0);
  const registerRefresh = useCallback((refresh: () => void) => {
    onRefresh?.(() => {
      clearPRChecksCache();
      setRefreshVersion((version) => version + 1);
      refresh();
    });
  }, [onRefresh]);
  useEffect(() => {
    if (!canBrowse || activeTab === 'linked') {
      registerRefresh(() => {});
      onLoadingChange?.(false);
    }
  }, [registerRefresh, onLoadingChange, canBrowse, activeTab]);

  // Tell the parent we have no diff summary to contribute. Done once
  // because the value never changes.
  useEffect(() => {
    onSummaryChange?.({ files: 0, additions: 0, deletions: 0 });
  }, [onSummaryChange]);

  const showLinkedContent = !hasLinks || activeTab === 'linked';
  return (
    <LaunchPlatformContext.Provider value={launchPlatform}>
    <Tabs value={activeTab} onValueChange={(value) => {
      setBrowseScope(hasLinks && value !== 'linked' ? linkScope : undefined);
      if (value === 'prs' || value === 'issues') setPreferences({ tab: value });
    }} className="oc-upstream-pane" data-testid="upstream-pane">
      {(hasLinks || canBrowse || onLinkPullRequest) && <div className="oc-upstream-tabs-row">
        {(hasLinks || canBrowse) && <TabsList aria-label="Pull requests and issues">
          {hasLinks && <TabsTrigger value="linked">Linked PRs</TabsTrigger>}
          {canBrowse && <TabsTrigger value="prs" data-testid="upstream-tab-prs">PRs</TabsTrigger>}
          {canBrowse && <TabsTrigger value="issues" data-testid="upstream-tab-issues">Issues</TabsTrigger>}
        </TabsList>}
        {onLinkPullRequest && <IconButton variant="ghost" icon="bi-paperclip" label="Link pull request" onClick={onLinkPullRequest} />}
      </div>}

      {/* Keep membership reads alive on every tab. Before links are known,
          show loading and retry feedback without exposing an empty tab. */}
      {sessionId && launchPlatform && <SessionPullRequests sessionId={sessionId} platform={launchPlatform} linksVersion={linksVersion}
        refreshVersion={refreshVersion} onLinksLoaded={onLinksLoaded} visible={showLinkedContent}
        renderPanel={(content) => <TabsContent value="linked" hidden={!showLinkedContent} className={hasLinks ? 'oc-upstream-panel' : undefined}
          forceMount {...(!hasLinks && { role: undefined, 'aria-labelledby': undefined, tabIndex: undefined })}>
          {content}
        </TabsContent>} />}
      {!canBrowse && !hasLinks && <NoUpstreamMessage directory={directory} />}
      {canBrowse && <TabsContent value="prs" className="oc-upstream-panel">
        <UpstreamTabContent
          key="prs"
          kind="prs"
          checkedLinks={checkedLinks}
          linkedPRs={linkedPRs}
          directory={directory}
          projectId={projectId}
          launchDirectory={launchDirectory}
          remoteId={remoteId}
          upstreams={upstreams}
          upstreamLoading={upstreamLoading}
          state={prState}
          onStateChange={(prState) => setPreferences({ prState })}
          mine={prMine}
          onMineChange={(prMine) => setPreferences({ prMine })}
          onRefresh={registerRefresh}
          onLoadingChange={onLoadingChange}
          currentBranch={currentBranch}
        />
      </TabsContent>}
      {canBrowse && <TabsContent value="issues" className="oc-upstream-panel">
        <UpstreamTabContent
          key="issues"
          kind="issues"
          directory={directory}
          projectId={projectId}
          launchDirectory={launchDirectory}
          remoteId={remoteId}
          upstreams={upstreams}
          upstreamLoading={upstreamLoading}
          state={issueState}
          onStateChange={(issueState) => setPreferences({ issueState })}
          mine={issueMine}
          onMineChange={(issueMine) => setPreferences({ issueMine })}
          onRefresh={registerRefresh}
          onLoadingChange={onLoadingChange}
          currentBranch={currentBranch}
        />
      </TabsContent>}
    </Tabs>
    </LaunchPlatformContext.Provider>
  );
}

interface UpstreamTabContentProps {
  kind: Tab;
  checkedLinks?: LinkedPRReconciliation;
  linkedPRs?: PRLink[];
  directory: string | undefined;
  projectId?: string;
  launchDirectory: string | undefined;
  remoteId: string;
  upstreams: Upstream[];
  upstreamLoading: boolean;
  state: StateFilter;
  onStateChange: (s: StateFilter) => void;
  mine: boolean;
  onMineChange: (m: boolean) => void;
  onRefresh?: (refresh: () => void) => void;
  onLoadingChange?: (loading: boolean) => void;
  currentBranch?: string;
}

function UpstreamTabContent({
  kind,
  checkedLinks,
  linkedPRs = EMPTY_LINKS,
  directory,
  projectId,
  launchDirectory,
  remoteId,
  upstreams,
  upstreamLoading,
  state,
  onStateChange,
  mine,
  onMineChange,
  onRefresh,
  onLoadingChange,
  currentBranch,
}: UpstreamTabContentProps) {
  // Always render the filter strip + per-remote groups. Each group
  // owns its own fetch hook (via UpstreamRemoteGroup below) so a
  // failure in one host doesn't block the other.
  const groupRefreshers = useMemo<Array<(fresh?: boolean) => void>>(() => [], []);
  const refreshTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

  // Compose a single refresh callback that fans out to every group.
  const refreshAll = useCallback(() => {
    for (const r of groupRefreshers) r();
  }, [groupRefreshers]);

  useEffect(() => {
    const unsubscribe = onGitCommand((hint) => {
      if (hint.remoteId !== remoteId) return;
      const sameProject = projectId && projectId !== 'global' && hint.projectId === projectId;
      if (!sameProject && hint.directory !== directory && hint.directory !== launchDirectory) return;
      clearTimeout(refreshTimer.current);
      // Automatic hints re-read cached data; only the Refresh button spends GitHub quota.
      refreshTimer.current = setTimeout(() => {
        for (const refresh of groupRefreshers) refresh(false);
      }, 750);
    });
    return unsubscribe;
  }, [directory, launchDirectory, projectId, remoteId, upstreams, groupRefreshers]);

  // The retained list owns the timer, not the active sibling checkout.
  useEffect(() => () => clearTimeout(refreshTimer.current), [directory, remoteId]);

  useEffect(() => {
    onRefresh?.(refreshAll);
  }, [refreshAll, onRefresh]);

  // Loading is "any group still loading" — UpstreamRemoteGroup
  // pushes its loading state up through onLoadingChange below.
  const [loadingCount, setLoadingCount] = useState(0);
  useEffect(() => {
    onLoadingChange?.(loadingCount > 0);
  }, [loadingCount, onLoadingChange]);
  const handleGroupLoading = useCallback((loading: boolean) => {
    setLoadingCount((n) => (loading ? n + 1 : Math.max(0, n - 1)));
  }, []);

  const showGroupHeader = upstreams.length > 1;

  // Upstreams can still be loading when this tab first opens.
  return (
    <div className="oc-upstream-tab-content">
      <UpstreamFilters
        kind={kind}
        state={state}
        onStateChange={onStateChange}
        mine={mine}
        onMineChange={onMineChange}
      />
      {upstreamLoading && <UpstreamDetectionStatus key={`${remoteId}\0${directory}`} />}
      {upstreams.map((u) => (
        <UpstreamRemoteGroup
          key={`${remoteId}/${directory}/${u.host}/${u.remote}`}
          kind={kind}
          checkedLinks={checkedLinks}
          linkedPRNumbers={linkedPRs
            .filter((link) => link.remoteId === remoteId && link.remote.host === u.host && link.remote.repo === u.repo)
            .map((link) => link.number).sort((a, b) => a - b).join(',')}
          upstream={u}
          directory={directory!}
          launchDirectory={launchDirectory}
          remoteId={remoteId}
          state={state}
          mine={mine}
          registerRefresh={(fn) => {
            groupRefreshers.push(fn);
            return () => {
              const i = groupRefreshers.indexOf(fn);
              if (i >= 0) groupRefreshers.splice(i, 1);
            };
          }}
          onLoadingChange={handleGroupLoading}
          showHeader={showGroupHeader}
          currentBranch={currentBranch}
        />
      ))}
    </div>
  );
}

/**
 * NoUpstreamMessage renders when the project has no GitHub/Forgejo
 * remote. Kept informational rather than apologetic — the user
 * intentionally opened the pane, so spell out what *would* make it
 * work.
 */
function NoUpstreamMessage({ directory }: { directory: string | undefined }) {
  return (
    <div className="oc-upstream-no-upstream" data-testid="upstream-no-upstream">
      <p className="oc-upstream-no-upstream-title">No supported upstream detected</p>
      <p>
        Ocman looks for git remotes pointing at <strong>github.com</strong> or a
        Forgejo host configured in <code>~/.config/tea/config.yml</code>.
      </p>
      {directory ? (
        <p className="oc-upstream-no-upstream-hint">
          Current project: <code><ProjectLabel path={directory} /></code>
        </p>
      ) : null}
      <p className="oc-upstream-no-upstream-hint">
        To enable this pane, add a remote (<code>git remote add origin …</code>)
        or run <code>tea login add</code> for your Forgejo server.
      </p>
    </div>
  );
}
