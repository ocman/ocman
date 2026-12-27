import { useEffect } from 'react';
import './SessionChangesSidebar.css';
import './SessionInfoSidebar.css';
import { usePlatformCapabilities } from '../lib/useCapabilities';
import { useSessionInfo } from '../lib/useSessionInfo';
import { useGitInfo } from '../lib/useGitInfo';
import { useSidebarCallbacks } from '../lib/useSidebarCallbacks';
import { onSessionChanged } from '../lib/useGlobalEvents';
import type { PaneSummary } from './SessionChangesSidebar';
import { TodoList } from './TodoList';
import { MarkdownContent } from './assistant/MarkdownText';
import { PreviewOwnerContext } from '../lib/previews';
import { Button } from './Control';
import { SessionSection, TokensSection, CommitsSection, LiveSection } from './SessionInfoSections';
import type { Session, SessionInfoCommit } from '../lib/api';
import type { TodoItem } from '../lib/todos';

// SessionInfoSidebar mirrors the structure of SessionChangesSidebar /
// WorkingTreeChangesSidebar so RightPanel can hold all three panes
// uniformly (same summary/refresh
// callbacks). Sections, in render order:
//
//   - Session: cross-platform metadata sourced from the `session`
//     prop (branch, status, message count, duration, lifetime
//     changes summary, estimated cost). Always rendered when
//     `session` is provided — no live port required. This section
//     replaces most of the page-header `stats` strip that used to
//     surface the same numbers. The project path stays in the page
//     header itself (rendered next to the breadcrumb) so it remains
//     visible regardless of which right-panel pane is active.
//   - Todo: most-recent todowrite tool call from the loaded `parts`,
//     rendered as a checklist. Hidden when no todo state exists yet.
//     Cross-platform (matches both `todowrite` and `TodoWrite`).
//   - Tokens: input / output / cache read / cache write totals,
//     summed from the loaded `messages`. Cross-platform.
//   - Context: tokens used + % of model context window.
//     Live-only (OpenCode with a port).
//   - MCP: configured MCP servers + status. Live-only.
//   - LSP: configured LSPs + status. Live-only.
//
// The "Modified Files" section seen in the OpenCode TUI is
// intentionally omitted: it duplicates the Session changes / Working
// tree panes that already live below this one in the right panel.

interface SessionInfoSidebarProps {
  sessionId: string;
  // Platform ID for the current session. Used to look up capability
  // flags (sessionInfo). When undefined (loading) the live sections
  // render a loading skeleton. AD-12a: never branched on directly.
  platformId: string | undefined;
  // Increments whenever the parent observes a new edit/write part
  // arriving via SSE, prompting a debounced re-fetch.
  dirtyTick?: number;
  // The currently-rendered session, supplying the cross-platform
  // metadata for the Session section. Undefined while the parent
  // page is still loading.
  session?: Session;
  // Accepted for API parity with the other two sidebars but never
  // emitted: the changes panes' "N files +A -D" header layout doesn't
  // map cleanly onto this pane's mixed metric / list / checklist
  // content.
  onSummaryChange?: (summary: PaneSummary) => void;
  // Called once with a stable refresh callback so embedded parents
  // (RightPanel) can render their own refresh button in the pane
  // header.
  onRefresh?: (refresh: () => void) => void;
  // Called whenever the underlying request's loading flag flips.
  onLoadingChange?: (loading: boolean) => void;
  onNavigateCommit?: (commit: SessionInfoCommit) => void;
  commitSourceStatus?: string | null;
}

export function SessionInfoSidebar({
  sessionId,
  platformId,
  dirtyTick,
  session,
  onSummaryChange,
  onRefresh,
  onLoadingChange,
  onNavigateCommit,
  commitSourceStatus,
}: SessionInfoSidebarProps) {
  const caps = usePlatformCapabilities(platformId);
  // Commit observations are owner-state data, independent of the
  // platform's live SessionInfo capability. Fetch once the owning
  // platform is known; the backend returns a compatible unsupported
  // payload when live context data is unavailable.
  const liveEnabled = caps.sessionInfo;
  const { data, loading, error, refresh, refreshSoon } = useSessionInfo(sessionId, {
    enabled: !!platformId,
    dirtyTick,
    platformId,
  });

  // Per-session git info now comes from /api/git/info, fetched
  // on-demand here while the sidebar is mounted, instead of being
  // attached to every /api/sessions response by the backend (which
  // produced fork-pressure pauses; see docs/other/profiling.md).
  //
  // useGitInfo internally normalises the input list to a stable
  // query param so this fresh array literal on every render is
  // fine — the hook's effect dep is the param string, not the
  // array identity.
  const dir = session?.directory;
  const { infos: gitInfos } = useGitInfo(dir ? [dir] : [], session?.remoteId || 'local');
  const gitInfo = dir ? gitInfos[dir] : undefined;

  const ctx = data?.context;
  const ctxTokens = ctx?.tokens ?? 0;
  const ctxLimit = ctx?.limit ?? 0;
  // % of model context window. Hidden when the limit is unknown (0)
  // so the panel never displays a fabricated percentage.
  const pct = ctxLimit > 0 ? Math.min(100, Math.round((ctxTokens / ctxLimit) * 100)) : null;

  const tokenTotals = data?.tokens;
  const todos: TodoItem[] = (data?.todos ?? []) as TodoItem[];

  // Suppress the changes-panes-style summary block in the parent's
  // pane header — see the prop comment for rationale.
  useEffect(() => {
    if (!onSummaryChange) return;
    onSummaryChange({ files: 0, additions: 0, deletions: 0 });
  }, [onSummaryChange]);

  useSidebarCallbacks({ refresh, loading, onRefresh, onLoadingChange });

  useEffect(() => onSessionChanged((changedId) => {
    if (changedId === sessionId) refreshSoon();
  }), [sessionId, refreshSoon]);

  // Session section: cross-platform metadata. Renders whenever a
  // session is available, regardless of caps.sessionInfo. Branch is
  // shown when gitInfo is populated; the changes summary uses the
  // session's lifetime additions/deletions which the backend already
  // computes from the per-edit filediffs. The Messages row prefers
  // the user/assistant breakdown from /api/session/{id}/info when
  // it's available and falls back to the legacy `messageCount` (all
  // messages) otherwise — this keeps the panel useful for Claude
  // Code sessions, where the SessionInfo endpoint isn't implemented.
  //
  // Project intentionally lives in the page header (not here) so it
  // stays visible regardless of which right-panel pane is open.
  const msgBreakdown = data?.messages;
  const hasMsgBreakdown = !!msgBreakdown
    && (msgBreakdown.user > 0 || msgBreakdown.assistant > 0);
  // Cost / Est are two independent rows:
  //
  //  - Cost: what the platform recorded as billed (sum of
  //    `data.cost` across assistant messages). Falls back to
  //    `session.totalCost` (same source, SQL-summed) when the
  //    SessionInfo endpoint hasn't loaded yet or doesn't exist.
  //  - Est: token-derived estimate from the pricing table, computed
  //    server-side. Falls back to the stored session estimate when
  //    live info is unavailable. We hide the Est row when it's 0 to
  //    avoid a duplicate-looking "$0.00" line on platforms that don't
  //    emit one.
  //
  // Showing both side-by-side makes subscription-plan sessions
  // ($0 Cost + non-zero Est) obvious, and gives a sanity-check on
  // API-priced sessions (large Cost vs Est mismatches usually mean
  // an unrecognised model name).
  const displayCost = data?.context.cost && data.context.cost > 0
    ? data.context.cost
    : (session?.totalCost ?? 0);
  const displayEst = data?.context.estCost && data.context.estCost > 0
    ? data.context.estCost
    : (session?.totalEstCost ?? 0);
  const sessionSection = session ? (
    <SessionSection
      session={session}
      branch={gitInfo?.branch}
      branchDirty={!!gitInfo?.dirty}
      hasMsgBreakdown={hasMsgBreakdown}
      msgUser={msgBreakdown?.user ?? 0}
      msgAssistant={msgBreakdown?.assistant ?? 0}
      displayCost={displayCost}
      displayEst={displayEst}
      reportedCost={data?.reportedCost}
    />
  ) : null;

  // Todo section: only renders when there's an active todo list to
  // show. The empty state would be visual noise — every session that
  // hasn't run todowrite would otherwise render a "no tasks" line.
  // Sourced from /api/session/{id}/info.todos so the latest list is
  // always visible regardless of how many messages are currently
  // paginated into the view.
  const todoSection = todos.length > 0 ? (
    <section className="oc-info-section">
      <header className="oc-info-section-header">Todo</header>
      <TodoList todos={todos} />
    </section>
  ) : null;

  // Tokens section: cross-platform lifetime totals. Sourced from the
  // server which sums every message's tokens.{input,output,cache.{read,write}}.
  // Hidden until the response arrives so we don't render a flash of
  // zeroes during the initial fetch.
  const hasTokenData = tokenTotals
    && (tokenTotals.input > 0 || tokenTotals.output > 0
      || tokenTotals.cacheRead > 0 || tokenTotals.cacheWrite > 0);
  const tokensSection = hasTokenData && tokenTotals ? (
    <TokensSection
      input={tokenTotals.input}
      output={tokenTotals.output}
      cacheRead={tokenTotals.cacheRead}
      cacheWrite={tokenTotals.cacheWrite}
    />
  ) : null;

  // Context / MCP / LSP section group. Gated on the live capability
  // flag and the supported flag from the wire response. When the
  // platform doesn't support live data we render a single muted
  // "Live data unavailable" line instead of three separate empty
  // states — the cross-platform sections above already give the user
  // useful information.
  const liveDataUnavailable = (!liveEnabled || (data && !data.supported)) && ctxLimit <= 0;
  const liveSection = liveEnabled || ctxLimit > 0 ? (
    <LiveSection loading={loading} data={data} ctxTokens={ctxTokens} pct={pct} />
  ) : null;

  const Body = (
    <div className="oc-changes-sidebar-body oc-info-body">
      {sessionSection}
      {error && <section className="oc-info-section">
        <p role="alert" className="oc-changes-sidebar-error">Failed to load session info: {error}</p>
        <Button size="small" onClick={refresh}>Retry</Button>
      </section>}
      {liveEnabled && loading && !data ? (
        <section className="oc-info-section"><div className="oc-info-empty">Loading commits...</div></section>
      ) : null}
      {data?.commitCaptureSupported ? (
        <CommitsSection commits={data.commits ?? []} onNavigateCommit={onNavigateCommit} sourceStatus={commitSourceStatus} />
      ) : null}
      {todoSection}
      {data?.plans?.map((plan) => {
        if (plan.kind === 'items' && !plan.entries?.length) return null;
        return <section className="oc-info-section" key={plan.id}>
          <header className="oc-info-section-header">Plan</header>
          {plan.kind === 'markdown'
            ? <PreviewOwnerContext.Provider value={session?.remoteId || 'local'}>
                <div className="oc-md"><MarkdownContent text={plan.markdown ?? ''} factoryCards={false} /></div>
              </PreviewOwnerContext.Provider>
            : <TodoList todos={(plan.entries ?? []) as TodoItem[]} />}
        </section>;
      })}
      {tokensSection}
      {liveSection}
      {liveDataUnavailable && (
        <section className="oc-info-section">
          <div className="oc-info-empty">
            Live context, MCP and LSP data unavailable for this session.
          </div>
        </section>
      )}
    </div>
  );

  return <div className="oc-changes-sidebar-embedded">{Body}</div>;
}
