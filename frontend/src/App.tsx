import { ConfirmProvider } from './components/ConfirmDialog';
import { ConnectionOnboarding } from './components/ConnectionOnboarding';
import { useCallback, useEffect, useMemo, useState } from 'react';
import type { ReactNode } from 'react';
import { BrowserRouter, Routes, Route, Outlet, useLocation, useNavigate } from 'react-router-dom';
import { QueryClientProvider } from '@tanstack/react-query';
import { queryClient } from './lib/queryClient';
import { DashboardLayout, LegacyAnalyticsRedirect } from './pages/Dashboard';
import { lazyComponent } from './components/lazyComponent';
import { RootRedirect } from './pages/RootRedirect';
import { onInboxChanged, onProjectsChanged, onSessionChanged } from './lib/useGlobalEvents';
import { createCompactSessionRefresh } from './lib/applySessionSnapshot';
import { HeaderProvider } from './lib/HeaderProvider';
import { AppHeader } from './components/AppHeader';
import { ErrorBoundary } from './components/ErrorBoundary';
import { useFaviconNotify } from './lib/useFaviconNotify';
import { useAppBadge } from './lib/useAppBadge';
import { useBellNotify } from './lib/useBellNotify';
import { useNotificationNotify } from './lib/useNotificationNotify';
import { PromptToastNotify } from './components/PromptToastNotify';
import { McpConfigPrompt } from './components/McpConfigPrompt';
import { HookPluginPrompt } from './components/HookPluginPrompt';
import { SetupPrompt } from './components/SetupPrompt';
import { BackendStatusBanner } from './components/BackendStatusBanner';
import { BuildUpdateNotice } from './components/BuildUpdateNotice';
import { AuthGate } from './components/AuthGate';
import { useUiStore } from './lib/uiStore';
import { api } from './lib/api';
import { useShortcut, useShortcutDispatcher } from './lib/shortcutRegistry';
import { useApiStore } from './lib/apiStore';
import { insertProvisionalSession, inboxEventRefresh } from './lib/queries';
import { queryEventRefresh } from './lib/queryEventRefresh';
import { remoteLog } from './lib/remoteLog';
// Starts the global long-task observer at boot, so main-thread stalls are
// counted on every page.
import './lib/useLongTaskMonitor';
import { installPerfMonitor } from './lib/perfMonitor';
import { ClientActivityReporter } from './lib/ClientActivityReporter';
import { ActivityModal } from './components/ActivityModal';
import { MainNav } from './components/MainNav';
import { ImagePreviewProvider } from './components/ImagePreview';
import { featureRoutes } from './features';
import { isSidebarSessionsKey, noteSidebarEvent, patchSessionLists } from './lib/sessionsCache';
import { isCompactSessionSnapshot } from './lib/sessionEventOrder';
import { BetaFeaturesSync } from './components/BetaFeaturesSync';
import { DeferredCommandPalette } from './components/DeferredCommandPalette';
import { loadSessionDetail } from './pages/loadSessionDetail';

// Analytics (chart.js) loads with its route.
const AnalyticsTab = lazyComponent(() => import('./pages/dashboard/AnalyticsTab').then((m) => m.AnalyticsTab), 'Loading analytics…');

// Secondary pages load with their route so the entry chunk stays small.
const SessionDetail = lazyComponent(() => loadSessionDetail().then((m) => m.SessionDetail));
const WorktreeFormModal = lazyComponent(() => import('./components/WorktreeFormModal').then((m) => m.WorktreeFormModal), 'Loading worktree form…', 'worktree-form');
const KeyboardShortcutsDialog = lazyComponent(() => import('./components/KeyboardShortcutsDialog').then((m) => m.KeyboardShortcutsDialog), 'Loading shortcuts…', 'keyboard-shortcuts');
const SessionsTab = lazyComponent(() => import('./pages/dashboard/SessionsTab').then((m) => m.SessionsTab));
const ProjectsTab = lazyComponent(() => import('./pages/dashboard/ProjectsTab').then((m) => m.ProjectsTab));
const SettingsTab = lazyComponent(() => import('./pages/dashboard/SettingsTab').then((m) => m.SettingsTab), 'Loading settings…');
const WorktreesView = lazyComponent(() => import('./pages/WorktreesView').then((m) => m.WorktreesView));
const ProjectSettingsView = lazyComponent(() => import('./pages/ProjectSettingsView').then((m) => m.ProjectSettingsView));
const ProjectDetail = lazyComponent(() => import('./pages/ProjectDetail').then((m) => m.ProjectDetail));
const ImportSharedConversation = lazyComponent(() => import('./pages/ImportSharedConversation').then((m) => m.ImportSharedConversation));
const NotFound = lazyComponent(() => import('./pages/NotFound').then((m) => m.NotFound));
const Inbox = lazyComponent(() => import('./pages/Inbox').then((m) => m.Inbox), 'Loading inbox…');
const SharedConversationView = lazyComponent(() => import('./pages/SharedConversationView').then((m) => m.SharedConversationView), 'Loading conversation…');

// Top-level boundary keyed on the current pathname so navigating away from
// a crashed route auto-recovers without forcing the user to reload. Inner
// boundaries (RightPanel panes, AssistantThread, Composer, Dashboard tabs)
// catch crashes more locally so a single broken view doesn't blank the
// whole app.
function RoutesBoundary({ children }: { children: ReactNode }) {
  const location = useLocation();
  return (
    <ErrorBoundary name="app:routes" resetKey={location.pathname}>
      {children}
    </ErrorBoundary>
  );
}

export { MainNav };

export function GlobalHotkeys() {
  const worktreeFormOpen = useUiStore((s) => s.worktreeFormOpen);
  const shortcutsOpen = useUiStore((s) => s.shortcutsOpen);
  const toggleShortcuts = useUiStore((s) => s.toggleShortcuts);
  const closeShortcuts = useUiStore((s) => s.closeShortcuts);
  const navigate = useNavigate();

  // Single dispatcher for every shortcut registered via useShortcut.
  useShortcutDispatcher();

  // Alt+Shift+N — reopen the most recently closed (archived) session.
  // Pops the closed-session stack, unarchives it on the server, flips the
  // optimistic flag in the recent-sessions list, then navigates to it.
  const reopenClosedSession = useCallback(() => {
    const { popClosedSession } = useApiStore.getState();
    const closed = popClosedSession();
    if (!closed) return;
    api.archiveSession(closed.platform, closed.id, closed.timeUpdated, false).catch((err) => {
      remoteLog.error('Failed to reopen closed session', err);
    });
    patchSessionLists(closed.id, { archived: false }, closed.platform);
    navigate(`/session/${closed.id}`);
  }, [navigate]);

  const scrollHalfPage = useCallback((direction: 1 | -1) => {
    let el: Element | null = document.activeElement;
    let scroller: Element | null = null;
    while (el && el !== document.documentElement) {
      const style = getComputedStyle(el);
      const overflow = style.overflowY;
      if ((overflow === 'auto' || overflow === 'scroll') && el.scrollHeight > el.clientHeight) {
        scroller = el;
        break;
      }
      el = el.parentElement;
    }
    if (!scroller) scroller = document.querySelector('.oc-thread-viewport') ?? document.documentElement;

    const amount = scroller.clientHeight / 2;
    scroller.scrollBy({ top: direction * amount, behavior: 'smooth' });
  }, []);

  const toggleShortcutsShortcut = useMemo(() => ({
    id: 'site.toggle-shortcuts',
    scope: 'site' as const,
    description: 'Open keyboard shortcuts',
    handler: toggleShortcuts,
  }), [toggleShortcuts]);

  const scrollDownShortcut = useMemo(() => ({
    id: 'site.scroll-down',
    scope: 'site' as const,
    description: 'Scroll down half a page',
    handler: () => scrollHalfPage(1),
  }), [scrollHalfPage]);

  const scrollUpShortcut = useMemo(() => ({
    id: 'site.scroll-up',
    scope: 'site' as const,
    description: 'Scroll up half a page',
    handler: () => scrollHalfPage(-1),
  }), [scrollHalfPage]);

  const commandPaletteShortcut = useMemo(() => ({
    id: 'site.command-palette',
    scope: 'site' as const,
    description: 'Open command palette',
    handler: () => {
      useUiStore.getState().openPalette('command');
    },
    runInEditable: true,
  }), []);

  const searchPaletteShortcut = useMemo(() => ({
    id: 'site.search-palette',
    scope: 'site' as const,
    description: 'Search sessions',
    handler: () => useUiStore.getState().openPalette('search'),
    runInEditable: true,
  }), []);

  const projectPaletteShortcut = useMemo(() => ({
    id: 'site.project-palette',
    scope: 'site' as const,
    description: 'Create new session in project',
    handler: () => useUiStore.getState().openPalette('project-session'),
    runInEditable: true,
  }), []);

  const reopenClosedShortcut = useMemo(() => ({
    id: 'site.reopen-closed-session',
    scope: 'site' as const,
    description: 'Reopen last closed session',
    enabled: () => useApiStore.getState().closedSessionStack.length > 0,
    handler: reopenClosedSession,
    runInEditable: true,
  }), [reopenClosedSession]);

  const inboxShortcut = useMemo(() => ({
    id: 'site.open-inbox',
    scope: 'site' as const,
    description: 'Open inbox',
    handler: () => navigate('/inbox'),
    runInEditable: true,
  }), [navigate]);

  useShortcut(toggleShortcutsShortcut);
  useShortcut(scrollDownShortcut);
  useShortcut(scrollUpShortcut);
  useShortcut(commandPaletteShortcut);
  useShortcut(searchPaletteShortcut);
  useShortcut(projectPaletteShortcut);
  useShortcut(reopenClosedShortcut);
  useShortcut(inboxShortcut);

  return (
    <>
      <DeferredCommandPalette />
      {worktreeFormOpen && <WorktreeFormModal />}
      {shortcutsOpen && <KeyboardShortcutsDialog open onClose={closeShortcuts} />}
    </>
  );
}

function FaviconNotify() {
  useFaviconNotify();
  useAppBadge();
  return null;
}

function BellNotify() {
  useBellNotify();
  return null;
}

function NotificationNotify() {
  useNotificationNotify();
  return null;
}

// Listens for `ocman:navigate` messages posted by the service worker
// when the user clicks a notification. The SW prefers postMessage over
// a hard navigation so we keep the SPA's client-side routing (and
// don't blow away unsaved Composer drafts on the way to a session).
function ServiceWorkerNavListener() {
  const navigate = useNavigate();
  useEffect(() => {
    if (typeof navigator === 'undefined' || !navigator.serviceWorker) return;
    function onMessage(event: MessageEvent) {
      const data = event.data as { type?: string; url?: string } | null;
      if (!data || data.type !== 'ocman:navigate' || typeof data.url !== 'string') return;
      navigate(data.url);
    }
    navigator.serviceWorker.addEventListener('message', onMessage);
    return () => navigator.serviceWorker.removeEventListener('message', onMessage);
  }, [navigate]);
  return null;
}

// Installs `window.__ocmanPerf` so operators can inspect recent API
// call timings from the browser devtools console:
//
//   __ocmanPerf.summary()        // grouped per-endpoint percentiles
//   console.table(__ocmanPerf.entries())
//   __ocmanPerf.clear()          // start fresh before reproducing a stall
//
// The ring is populated by every fetchJSON / postJSON call (see
// lib/api.ts), so it works as soon as the app has made at least one
// request. With `?debug` or localStorage `ocman:perf=1` it also adds
// interaction metrics (`__ocmanPerf.metrics()`, see lib/perfMonitor.ts).
function PerfDevHandle() {
  useEffect(() => {
    installPerfMonitor();
  }, []);
  return null;
}

// Refresh the session list the moment a session is created/changed
// upstream, instead of waiting for the next poll tick. Registered at
// module scope so it's wired once for the app's lifetime; the
// EventSource itself is opened by useGlobalEvents() mounted at the root.
// The sidebar list is left out: useSidebarEvents patches its rows in place and
// schedules its own read for sessions and events it cannot apply.
const sessionsEventRefresh = queryEventRefresh(queryClient, ['sessions'], (query) => !isSidebarSessionsKey(query.queryKey));
const compactSessionRefresh = createCompactSessionRefresh(queryClient);
onSessionChanged((sessionId, session, patch, platform) => {
  noteSidebarEvent();
  // Archive changes received off-detail must reach the warm cache, even when
  // the hidden sidebar is not listening. Leave navigation to the open detail.
  const archived = patch?.archived;
  if (platform && archived !== undefined) {
    useApiStore.getState().updateCachedSession(sessionId, cached => cached.session.platform === platform
      ? { ...cached, session: { ...cached.session, archived, snoozedUntil: archived ? patch?.snoozedUntil ?? cached.session.snoozedUntil : 0 } }
      : cached);
  }
  if (isCompactSessionSnapshot(session, patch)) { compactSessionRefresh(session); return; }
  // Insert the provisional row first so a freshly-created session shows
  // up instantly, then invalidate so the authoritative list overwrites
  // it on the next fetch.
  if (session) insertProvisionalSession(queryClient, session);
  sessionsEventRefresh.schedule();
});

onProjectsChanged(() => {
  void queryClient.invalidateQueries({ queryKey: ['projects'] });
});

onInboxChanged(inboxEventRefresh(queryClient));

export default function App() {
  return (
    <BrowserRouter>
      <QueryClientProvider client={queryClient}>
        <ImagePreviewProvider>
          <Routes>
            {/* Public, unauthenticated read-only conversation view. */}
            <Route path="/v/:token" element={<SharedConversationView relay />} />
            {/* Everything else is the authenticated app. */}
            <Route path="*" element={<AuthenticatedApp />} />
          </Routes>
        </ImagePreviewProvider>
      </QueryClientProvider>
    </BrowserRouter>
  );
}

function AuthenticatedApp() {
  return (
    <AuthGate>
      <HeaderProvider>
        <ConfirmProvider>
          <ConnectionOnboarding><AuthenticatedShell /></ConnectionOnboarding>
        </ConfirmProvider>
      </HeaderProvider>
    </AuthGate>
  );
}

function AuthenticatedShell() {
  const [mobileNavOpen, setMobileNavOpen] = useState(false);

  return (
    <>
      <ClientActivityReporter />
      <BetaFeaturesSync />
      <FaviconNotify />
      <BellNotify />
      <NotificationNotify />
      <PromptToastNotify />
      <McpConfigPrompt />
      <HookPluginPrompt />
      <SetupPrompt />
      <ServiceWorkerNavListener />
      <PerfDevHandle />
      <GlobalHotkeys />
      <ActivityModal />
      <div className="app-shell">
        <MainNav
          mobileOpen={mobileNavOpen}
          onMobileClose={() => setMobileNavOpen(false)}
        />
        <div className="container">
          <BackendStatusBanner />
          <BuildUpdateNotice />
          <AppHeader onOpenNav={() => setMobileNavOpen(true)} />
          <div className="content">
            <RoutesBoundary>
              <AppRoutes />
            </RoutesBoundary>
          </div>
        </div>
      </div>
    </>
  );
}

export function AppRoutes() {
  return (
    <Routes>
      {/* The one owner of page padding and scrolling. Inbox and sessions
          are full-bleed workspaces, so they sit outside it. */}
      <Route element={<div className="page-content" data-testid="page-content"><Outlet /></div>}>
        <Route element={<DashboardLayout />}>
          <Route path="/" element={<RootRedirect />} />
          <Route path="/sessions" element={<SessionsTab />} />
          <Route path="/projects" element={<ProjectsTab />} />
          <Route path="/analytics/:section?" element={<AnalyticsTab />} />
          <Route path="/stats" element={<LegacyAnalyticsRedirect section="performance" />} />
          <Route path="/usage" element={<LegacyAnalyticsRedirect section="overview" />} />
          {featureRoutes('dashboard').map((r) => <Route key={r.path} path={r.path} element={r.element} />)}
          <Route path="/settings" element={<SettingsTab />} />
        </Route>
        <Route path="/project/:dir/worktrees" element={<WorktreesView />} />
        <Route path="/project/:dir/settings" element={<ProjectSettingsView />} />
        {featureRoutes('page').map((r) => <Route key={r.path} path={r.path} element={r.element} />)}
        <Route path="/project/:dir" element={<ProjectDetail />} />
        <Route path="/import-share" element={<ImportSharedConversation />} />
        <Route path="*" element={<NotFound />} />
      </Route>
      <Route path="/inbox" element={<Inbox />} />
      <Route path="/session/:id" element={<SessionDetail />} />
    </Routes>
  );
}
