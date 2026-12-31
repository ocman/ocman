// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { SessionSidebar, type SidebarProjectGroup } from './SessionSidebar';
import type { GitInfo, Session } from '../../lib/api';
import { visibleSidebarSessions } from '../../lib/sidebarHelpers';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { rememberConversationDraft, useNewConversationDrafts } from '../../lib/newConversationDrafts';
import { useBackendConversationDrafts } from '../../lib/backendConversationDrafts';
import { fetchJSON, postJSON } from '../../lib/api.requests';
import { KEYBINDINGS_QUERY_KEY } from '../../lib/keybindings';
import { queryClient } from '../../lib/queryClient';
import { countRender } from '../../lib/perfMonitor';

vi.mock('../../lib/api.requests', async (original) => ({ ...await original<typeof import('../../lib/api.requests')>(), fetchJSON: vi.fn(async () => []), postJSON: vi.fn(async () => undefined) }));
import { cloneElement } from 'react';
import type { SessionSidebarProps } from './SessionSidebar';

vi.mock('../../lib/perfMonitor', () => ({ countRender: vi.fn() }));


vi.mock('../../lib/queries', () => ({
}));
const multiHost = vi.fn(() => false);
vi.mock('../../lib/useCapabilities', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../lib/useCapabilities')>()),
  useMultiHost: () => multiHost(),
}));

function session(overrides: Partial<Session> = {}): Session {
  return {
    id: 's', platform: 'opencode', projectId: 'p', title: 'Fix thing', directory: '/repo',
    timeCreated: 0, timeUpdated: 1, summaryAdditions: null, summaryDeletions: null,
    summaryFiles: null, shareUrl: null, messageCount: 0, durationMs: 0,
    activeDurationMs: 0, totalInputTokens: 0, totalOutputTokens: 0, totalCost: 0,
    status: 'done', liveConnection: false, pendingPermission: false,
    pendingQuestion: false, archived: false, seen: true, pinned: false,
    pinnedAt: 0, seenTimeUpdated: 0, unreadCount: 0, ...overrides,
  };
}


function renderSidebar(
  group: SidebarProjectGroup,
  infos: Record<string, GitInfo>,
  {
    onArchiveSession = vi.fn(), setShowArchivedRecent = vi.fn(), onNewSession = vi.fn(),
    groups = [group], showArchivedRecent = false, activeId = 's', activePlatform, path = '/',
    onPinSession = vi.fn(), onNavigateToSession = vi.fn(),
  }: Partial<Pick<SessionSidebarProps, 'onArchiveSession' | 'setShowArchivedRecent' | 'onNewSession' | 'showArchivedRecent' | 'activeId' | 'activePlatform' | 'onPinSession' | 'onNavigateToSession'>> & {
    groups?: SidebarProjectGroup[];
    path?: string;
  } = {},
) {
  function Location() { const location = useLocation(); return <output data-testid="sidebar-location">{location.pathname}</output>; }
  const element = <SessionSidebar
      activeId={activeId}
      activePlatform={activePlatform}
      sidebarWidth={300}
      showArchivedRecent={showArchivedRecent}
      setShowArchivedRecent={setShowArchivedRecent}
      recentSessionsLoad="ready"
      onRetrySessions={vi.fn()}
      recentSessions={group.sessions}
      sidebarProjectGroups={groups}
      archivingSessionIds={new Set()}
      siblingGitInfos={infos}
      activeDisplayStatus="done"
      debugMode={false}
      pendingTmuxSession={null}
      pickerPos={null}
      pickerRef={{ current: null }}
      tmux={{
        available: false,
        isLocal: true,
        sessions: [],
        clients: [],
        switchSession: vi.fn(),
        findSession: vi.fn(),
        launchOpencode: vi.fn(),
      }}
      onNavigateToSession={onNavigateToSession}
      onArchiveSession={onArchiveSession}
      onPinSession={onPinSession}
      onNewSession={onNewSession}
      onClientSelect={vi.fn()}
    />;
  const tree = (updates: Partial<SessionSidebarProps> = {}) => <MemoryRouter initialEntries={[path]}><Location />{cloneElement(element, updates)}</MemoryRouter>;
  const queryClient = new QueryClient();
  const view = render(tree(), {
    wrapper: ({ children }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>,
  });
  return { ...view, update: (updates: Partial<SessionSidebarProps>) => view.rerender(tree(updates)) };
}

describe('SessionSidebar', () => {
  // Relies on the React Compiler, which vitest.config.ts enables for this file.
  it('keeps its rows and published order when an unrelated prop changes', () => {
    const rows = [session(), session({ id: 'other' })];
    const view = renderSidebar({ directory: '/repo', sessions: rows }, {});
    const published = visibleSidebarSessions.current;
    expect(published).toHaveLength(2);
    vi.mocked(countRender).mockClear();

    view.update({ sidebarWidth: 340 });

    expect(screen.getByTestId('session-sidebar')).toHaveStyle({ width: '340px' });
    expect(visibleSidebarSessions.current).toBe(published);
    expect(countRender).not.toHaveBeenCalledWith('SidebarSessionRow');
  });

  it('offers the same new session action as the toolbar and shows the configured shortcut', () => {
    queryClient.setQueryData(KEYBINDINGS_QUERY_KEY, { 'site.project-palette': [{ code: 'KeyZ', alt: true }] });
    const onNewSession = vi.fn();
    const view = renderSidebar({ directory: '/repo', sessions: [] }, {}, { onNewSession });
    const empty = screen.getByRole('region', { name: 'No sessions yet' });

    expect(empty).toHaveTextContent('Choose a project to start a conversation.');
    expect(within(empty).getByText(/Z$/, { selector: 'kbd' })).toBeVisible();
    fireEvent.click(within(empty).getByRole('button', { name: 'New session' }));
    expect(onNewSession).toHaveBeenCalledOnce();

    view.update({ recentSessions: [session()] });
    expect(screen.queryByRole('region', { name: 'No sessions yet' })).not.toBeInTheDocument();
  });

  it('offers Retry instead of a skeleton or the empty state when the first load fails', () => {
    const onRetrySessions = vi.fn();
    const view = renderSidebar({ directory: '/repo', sessions: [] }, {});
    view.update({ recentSessionsLoad: 'loading' });
    expect(screen.getByLabelText('Loading sessions')).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();

    view.update({ recentSessionsLoad: 'failed', onRetrySessions });
    const failure = screen.getByRole('alert', { name: 'Could not load sessions' });
    expect(screen.queryByLabelText('Loading sessions')).not.toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'No sessions yet' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: /new session/i })).toBeEnabled();
    fireEvent.click(within(failure).getByRole('button', { name: 'Retry' }));
    expect(onRetrySessions).toHaveBeenCalledOnce();

    view.update({ recentSessionsLoad: 'retrying' });
    expect(within(failure).getByRole('button', { name: 'Retry' })).toBeDisabled();
    expect(failure).toHaveTextContent('Trying again');

    view.update({ recentSessionsLoad: 'ready', recentSessions: [session()] });
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByText('Fix thing')).toBeInTheDocument();
  });

  it('keeps drafts and rows usable while the first load has failed', () => {
    rememberConversationDraft({ draftId: 'draft', directory: '/repo', remoteId: 'local', platform: 'opencode', title: 'My draft' });
    try {
      const view = renderSidebar({ directory: '/repo', sessions: [] }, {});
      view.update({ recentSessionsLoad: 'failed' });
      expect(screen.getByRole('alert', { name: 'Could not load sessions' })).toBeInTheDocument();
      fireEvent.click(screen.getByTestId('conversation-draft'));
      expect(screen.getByTestId('sidebar-location')).toHaveTextContent('/session/new');
      // A session event can add a row before any list read succeeds.
      view.update({ recentSessions: [session()] });
      expect(screen.getByText('Fix thing')).toBeInTheDocument();
    } finally { useNewConversationDrafts.setState({ drafts: [] }); }
  });

  it('keeps the new session action available without a shortcut binding', () => {
    queryClient.setQueryData(KEYBINDINGS_QUERY_KEY, {});
    renderSidebar({ directory: '/repo', sessions: [] }, {});
    const empty = screen.getByRole('region', { name: 'No sessions yet' });

    expect(within(empty).getByRole('button', { name: 'New session' })).toBeVisible();
    expect(within(empty).queryByText(/Or press/)).not.toBeInTheDocument();
  });

  it.each([
    ['Snoozed', session({ id: 'snoozed', title: 'Snoozed task', snoozedUntil: Date.now() + 60_000 })],
    ['Background', session({ id: 'background', title: 'Background task', archived: true, backgroundTaskCount: 1 })],
  ] as const)('shows the hint when the only session belongs to %s', (drawer, row) => {
    queryClient.setQueryData(KEYBINDINGS_QUERY_KEY, { 'site.project-palette': [{ code: 'KeyZ', alt: true }] });
    const onNewSession = vi.fn();
    const view = renderSidebar({ directory: '/repo', sessions: [row] }, {}, { onNewSession });
    const toggle = screen.getByRole('button', { name: `${drawer} 1` });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');

    const empty = screen.getByRole('region', { name: 'No sessions in the main list' });
    expect(within(empty).getByText(/Z$/, { selector: 'kbd' })).toBeVisible();
    expect(screen.getAllByRole('button', { name: 'New session' })).toHaveLength(1);
    fireEvent.click(within(empty).getByRole('button', { name: 'New session' }));
    expect(onNewSession).toHaveBeenCalledOnce();
    fireEvent.click(toggle);
    expect(within(screen.getByRole('region', { name: `${drawer} 1` })).getByText(row.title)).toBeVisible();
    expect(empty).toBeVisible();

    view.update({ recentSessions: [row, session({ id: 'regular' })] });
    expect(screen.queryByRole('region', { name: 'No sessions in the main list' })).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: row.title } });
    expect(screen.queryByRole('region', { name: 'No sessions in the main list' })).not.toBeInTheDocument();
  });

  it('keeps the main-list hint when a settled Factory session cannot appear there', () => {
    const snoozed = session({ id: 'snoozed', snoozedUntil: Date.now() + 60_000 });
    const factory = session({ id: 'factory', title: 'Settled Factory', factoryAttemptId: 'attempt' });
    renderSidebar({ directory: '/repo', sessions: [snoozed, factory] }, {});

    expect(screen.getByRole('button', { name: 'Snoozed 1' })).toBeVisible();
    expect(screen.queryByText(factory.title)).not.toBeInTheDocument();
    expect(screen.getByRole('region', { name: 'No sessions in the main list' })).toBeVisible();
  });

  it('keeps the main-list hint when search narrows a drawer-only list', () => {
    const snoozedUntil = Date.now() + 60_000;
    const alpha = session({ id: 'alpha', title: 'Alpha task', snoozedUntil });
    const beta = session({ id: 'beta', title: 'Beta task', snoozedUntil });
    renderSidebar({ directory: '/repo', sessions: [alpha, beta] }, {});
    expect(screen.getByRole('button', { name: 'Snoozed 2' })).toBeVisible();

    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'Alpha' } });
    expect(screen.getByRole('button', { name: 'Snoozed 1' })).toBeVisible();
    expect(screen.getByRole('region', { name: 'No sessions in the main list' })).toBeVisible();
  });

  it.each([100, 300])('hands off a hover preview to a pinned drawer row only within the grace period (%i ms)', (elapsed) => {
    vi.useFakeTimers();
    try {
      const recent = session({ title: 'Recent task' });
      const pinned = session({ id: 'pinned', title: 'Pinned routine', pinned: true, routineId: 'run' });
      renderSidebar({ directory: '/repo', sessions: [recent, pinned] }, {});
      const toggle = screen.getByRole('button', { name: 'Routines 1' });
      fireEvent.click(toggle);
      const drawer = screen.getByRole('region', { name: 'Routines 1' });
      const recentRow = screen.getByRole('button', { name: /Recent task/ });
      const pinnedRow = within(drawer).getByRole('button', { name: /Pinned routine/ });

      fireEvent.pointerMove(recentRow, { pointerType: 'mouse' });
      act(() => vi.advanceTimersByTime(350));
      expect(screen.getByTestId('sidebar-session-preview')).toHaveTextContent(recent.title);

      fireEvent.pointerLeave(recentRow, { pointerType: 'mouse', relatedTarget: toggle });
      fireEvent.pointerMove(toggle, { pointerType: 'mouse', clientY: 40 });
      expect(screen.queryByTestId('sidebar-session-preview')).not.toBeInTheDocument();
      act(() => vi.advanceTimersByTime(elapsed));
      fireEvent.pointerMove(pinnedRow, { pointerType: 'mouse', clientY: 80 });
      if (elapsed === 300) {
        act(() => vi.advanceTimersByTime(349));
        expect(screen.queryByTestId('sidebar-session-preview')).not.toBeInTheDocument();
        act(() => vi.advanceTimersByTime(1));
      }
      expect(screen.getByTestId('sidebar-session-preview')).toHaveTextContent(pinned.title);
    } finally {
      vi.useRealTimers();
    }
  });

  it('opens a same-ID session on the selected owner and pins it without navigating', () => {
    const local = session({ title: 'Local task', pinned: true });
    const remote = session({ platform: 'r-box:opencode', remoteId: 'box', title: 'Remote task' });
    const onNavigateToSession = vi.fn();
    const onPinSession = vi.fn();
    renderSidebar({ directory: '/repo', sessions: [local, remote] }, {}, {
      activePlatform: local.platform, onNavigateToSession, onPinSession,
    });

    const row = screen.getByRole('button', { name: /Remote task/ });
    fireEvent.click(within(row).getByRole('button', { name: 'Pin session' }));
    expect(onPinSession).toHaveBeenCalledWith(expect.anything(), remote);
    expect(onNavigateToSession).not.toHaveBeenCalled();
    fireEvent.click(row);
    expect(onNavigateToSession).toHaveBeenCalledWith(remote.id, remote.platform);
  });

  it('does not reveal a settled Factory row on another owner with the active session ID', () => {
    const local = session({ title: 'Local settled Factory', factoryAttemptId: 'attempt' });
    const remote = session({ platform: 'r-box:opencode', remoteId: 'box', title: 'Remote selected routine', routineId: 'run' });
    renderSidebar({ directory: '/repo', sessions: [local, remote] }, {}, { activePlatform: remote.platform });

    expect(screen.queryByText(local.title)).not.toBeInTheDocument();
    expect(within(screen.getByRole('region', { name: 'Routines 1' })).getByText(remote.title)).toBeInTheDocument();
  });

  it.each(['parent', 'creator'] as const)('preserves full %s ancestry when search reveals only the selected grandchild', (link) => {
    const parent = session({ id: 'parent', title: 'Parent' });
    const child = session({ id: 'child', title: 'Child', parentId: parent.id });
    const grandchild = session({ id: 'grandchild', title: 'Selected grandchild', sourceChild: true,
      ...(link === 'parent' ? { parentId: child.id } : { creator: { platform: child.platform, sessionId: child.id, createdAt: 1 } }) });
    const group: SidebarProjectGroup = { directory: '/repo', sessions: [grandchild, child, parent], };
    const view = renderSidebar(group, {});
    view.update({ activeId: grandchild.id });
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'no match' } });
    expect(screen.queryByText(parent.title)).not.toBeInTheDocument();
    expect(screen.queryByText(child.title)).not.toBeInTheDocument();
    const row = screen.getByText(grandchild.title).closest('[aria-selected]') as HTMLElement;
    expect(row).toHaveAttribute('aria-selected', 'true');
    expect(row).toHaveClass('session-sidebar-item-child');
    expect(row).not.toHaveClass('flat');
    expect(within(row).getByText('└─')).toHaveStyle({ '--depth': '2' });
  });

  it('cleans up failed durable drafts from the sidebar with visible retry', async () => {
    const id = 'ocm_01234567-89ab-4cde-8fab-0123456789ab';
    const metadata = { draftId: id, directory: '/repo', remoteId: 'box', title: 'Failed remote draft' };
    const draft = { id, metadata, phase: 'failed' as const, createdAt: 1, steps: {}, error: 'Outdated owner' };
    vi.mocked(fetchJSON).mockResolvedValue([draft]);
    vi.mocked(postJSON).mockReset().mockResolvedValue(undefined);
    rememberConversationDraft(metadata);
    useBackendConversationDrafts.setState({ drafts: { [id]: draft } });
    const archive = vi.fn();
    renderSidebar({ directory: '/repo', remoteId: 'box', sessions: [], }, {}, { onArchiveSession: archive, activeId: id, path: `/session/${id}` });
    const row = screen.getAllByText('Failed remote draft').map((title) => title.closest('[data-session-key]')).find(Boolean)!;
    vi.mocked(postJSON).mockRejectedValueOnce(new Error('cleanup unavailable'));
    fireEvent.click(within(row as HTMLElement).getByRole('button', { name: 'Archive session' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('cleanup unavailable');
    expect(screen.getAllByText('Failed remote draft')).toHaveLength(1);
    expect(screen.getByTestId('sidebar-location')).toHaveTextContent(`/session/${id}`);
    vi.mocked(fetchJSON).mockResolvedValue([{ ...draft, phase: 'discarded' }]);
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(screen.queryByText('Failed remote draft')).not.toBeInTheDocument());
    expect(postJSON).toHaveBeenLastCalledWith(`/api/session-drafts/${id}`, undefined, { method: 'DELETE', parseJSON: false });
    expect(archive).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.getByTestId('sidebar-location').textContent).toBe('/session/new'));
  });

  it('shows muted running drawers without changing the main list', () => {
    for (const filter of ['routines', 'plugins']) localStorage.setItem(`ocman:sidebar-filter:${filter}`, 'true');
    const rows = [
      session({ id: 'normal', title: 'Normal session' }),
      session({ id: 'archive', title: 'Archived run', status: 'done', backgroundTaskCount: 1, archived: true }),
      session({ id: 'routine', title: 'Routine run', status: 'busy', routineId: 'nightly' }),
      session({ id: 'plugin', title: 'Plugin run', status: 'busy', origin: 'plugin' }),
      session({ id: 'done', title: 'Completed archive', archived: true }),
    ];
    renderSidebar({ directory: '/repo', sessions: rows, }, {});
    expect(screen.getByText('Normal session')).toBeInTheDocument();
    const drawers = screen.getByRole('group', { name: 'Session drawers' });
    for (const label of ['Background', 'Routines', 'Plugins']) {
      const toggle = within(drawers).getByRole('button', { name: `${label} 1` });
      expect(toggle).toHaveAttribute('aria-expanded', 'false');
      fireEvent.click(toggle);
      expect(toggle).toHaveAttribute('aria-expanded', 'true');
    }
    for (const title of ['Archived run', 'Routine run', 'Plugin run']) {
      const row = within(drawers).getByText(title).closest('.session-sidebar-item')!;
      expect(row).toHaveClass('flat');
      expect(row).not.toHaveClass('in-group', 'session-sidebar-item-child');
    }
    expect(within(screen.getByRole('region', { name: 'Background 1' })).getByRole('button', { name: 'Unarchive session' })).toBeInTheDocument();
    expect(screen.queryByText('Completed archive')).not.toBeInTheDocument();
    expect(visibleSidebarSessions.current?.map((row) => row.id)).toEqual(['normal', 'archive', 'routine', 'plugin']);
    fireEvent.click(within(drawers).getByRole('button', { name: 'Background 1' }));
    expect(screen.queryByText('Archived run')).not.toBeInTheDocument();
    expect(visibleSidebarSessions.current?.map((row) => row.id)).toEqual(['normal', 'routine', 'plugin']);
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'Plugin run' } });
    expect(screen.queryByRole('button', { name: 'Background 1' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Routines 1' })).not.toBeInTheDocument();
    expect(within(drawers).getByText('Plugin run')).toBeInTheDocument();
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'no matches at all' } });
    expect(screen.queryByRole('group', { name: 'Session drawers' })).not.toBeInTheDocument();
  });

  it('applies the project picker to running drawers without changing category filters', () => {
    const a = session({ id: 'a', title: 'First archived run', status: 'busy', archived: true, directory: '/first' });
    const b = session({ id: 'b', title: 'Second archived run', status: 'busy', archived: true, directory: '/second' });
    const groups: SidebarProjectGroup[] = [
      { directory: '/first', sessions: [a] },
      { directory: '/second', sessions: [b] },
    ];
    renderSidebar({ ...groups[0], sessions: [a, b] }, {}, { groups });
    fireEvent.click(screen.getByRole('button', { name: 'Background 2' }));
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    fireEvent.click(screen.getByRole('combobox', { name: 'Project' }));
    fireEvent.click(screen.getByRole('option', { name: '/second' }));
    expect(screen.getByRole('button', { name: 'Background 1' })).toBeInTheDocument();
    expect(screen.queryByText('First archived run')).not.toBeInTheDocument();
    expect(screen.getByText('Second archived run')).toBeInTheDocument();
    expect(screen.getByRole('checkbox', { name: 'Show archived' })).not.toBeChecked();
  });

  beforeEach(() => {
    vi.mocked(fetchJSON).mockResolvedValue([]);
    vi.mocked(postJSON).mockReset().mockResolvedValue(undefined);
    useBackendConversationDrafts.setState({ drafts: {}, saveErrors: {}, conflicts: {}, recoveryTargets: {} });
    localStorage.clear();
    useNewConversationDrafts.setState({ drafts: [] });
  });

  it('groups draft-only projects by owner and includes them in the project filter', () => {
    rememberConversationDraft({ draftId: 'local', directory: '/repo', title: 'Local draft' });
    rememberConversationDraft({ draftId: 'remote', directory: '/repo', remoteId: 'box', title: 'Remote draft' });
    const group: SidebarProjectGroup = { directory: '/repo', sessions: [], };
    renderSidebar(group, {});
    expect(screen.getByText('Local draft')).toBeInTheDocument();
    expect(screen.getByText('Remote draft')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    fireEvent.click(screen.getByRole('combobox', { name: 'Project' }));
    fireEvent.click(screen.getAllByRole('option', { name: '/repo' })[0]);
    expect(screen.getByText('Local draft')).toBeInTheDocument();
    expect(screen.queryByText('Remote draft')).not.toBeInTheDocument();
  });

  it('finds worktree drafts by title and project path', () => {
    rememberConversationDraft({ draftId: 'draft', directory: '/src/.worktrees/repo/task', title: 'Prepared task' });
    rememberConversationDraft({ draftId: 'other', directory: '/other', title: 'Other draft' });
    const group: SidebarProjectGroup = { key: 'git:repo', directory: '/src/repo', sessions: [session({ directory: '/src/repo' })], };
    renderSidebar(group, {});
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'Prepared' } });
    expect(screen.getByText('Prepared task')).toBeInTheDocument();
    expect(screen.queryByText('Other draft')).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: '/src/repo' } });
    expect(screen.getByText('Prepared task')).toBeInTheDocument();
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'missing' } });
    expect(screen.queryByText('Prepared task')).not.toBeInTheDocument();
  });

  it('restores filter selections after the sidebar remounts', () => {
    const group: SidebarProjectGroup = {
      directory: '/repo', sessions: [session()],
    };
    const first = renderSidebar(group, {});
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    for (const name of ['Show children', 'Always show prompts']) {
      fireEvent.click(screen.getByRole('checkbox', { name }));
    }
    first.unmount();
    renderSidebar(group, {});
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    expect(screen.getByRole('checkbox', { name: 'Show children' })).not.toBeChecked();
    expect(screen.queryByRole('checkbox', { name: 'Show factory' })).not.toBeInTheDocument();
    expect(screen.queryByRole('checkbox', { name: 'Show routines' })).not.toBeInTheDocument();
    expect(screen.getByRole('checkbox', { name: 'Always show prompts' })).not.toBeChecked();
  });

  it('reveals prompts within their categories despite project, search and child filters', () => {
    localStorage.setItem('ocman:sidebar-filter:children', 'false');
    const permission = session({ id: 'permission', title: 'Permission task', parentId: 'factory', factoryAttemptId: 'attempt', pendingPermission: true, archived: true });
    const question = session({ id: 'question', title: 'Question task', routineId: 'routine', pendingQuestion: true });
    const hidden = session({ id: 'hidden', title: 'Hidden task', factoryAttemptId: 'attempt' });
    const groups: SidebarProjectGroup[] = [
      { directory: '/repo', sessions: [permission, question, hidden] },
      { directory: '/other', sessions: [] },
    ];
    renderSidebar(groups[0], {}, { groups });
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    expect(screen.getByRole('checkbox', { name: 'Always show prompts' })).toBeChecked();
    fireEvent.click(screen.getByRole('combobox', { name: 'Project' }));
    fireEvent.click(screen.getByRole('option', { name: '/other' }));
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'unmatched' } });
    fireEvent.click(screen.getByRole('button', { name: 'Factory 1' }));
    fireEvent.click(screen.getByRole('button', { name: 'Routines 1' }));
    expect(screen.getByText('Permission task')).toBeInTheDocument();
    expect(screen.getByText('Question task')).toBeInTheDocument();
    expect(screen.queryByText('Hidden task')).not.toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Needs attention' })).not.toBeInTheDocument();
    expect(visibleSidebarSessions.current?.map((s) => s.id)).toEqual(['permission', 'question']);
    fireEvent.click(screen.getByRole('checkbox', { name: 'Always show prompts' }));
    expect(screen.queryByText('Permission task')).not.toBeInTheDocument();
    expect(screen.queryByText('Question task')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('checkbox', { name: 'Always show prompts' }));
    expect(screen.getByText('Permission task')).toBeInTheDocument();
    permission.pendingPermission = false;
    question.pendingQuestion = false;
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'still unmatched' } });
    expect(screen.queryByText('Permission task')).not.toBeInTheDocument();
    expect(screen.queryByText('Question task')).not.toBeInTheDocument();
  });

  it('archives a row on middle click but not on right click', () => {
    const onArchive = vi.fn();
    const group: SidebarProjectGroup = {
      directory: '/repo',
      sessions: [session()],
    };

    renderSidebar(group, {}, { onArchiveSession: onArchive });
    const row = screen.getByText('Fix thing').closest('.session-sidebar-item')!;

    const aux = (button: number) =>
      fireEvent(row, new MouseEvent('auxclick', { bubbles: true, button }));

    aux(2);
    expect(onArchive).not.toHaveBeenCalled();

    aux(1);
    expect(onArchive).toHaveBeenCalledTimes(1);
    expect(onArchive.mock.calls[0][1].id).toBe('s');
  });

  it('opens filters with archived off and children on by default', () => {
    const setShowArchived = vi.fn();
    const group: SidebarProjectGroup = {
      directory: '/repo',
      sessions: [session()],
    };

    renderSidebar(group, {}, { setShowArchivedRecent: setShowArchived });
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));

    const archived = screen.getByRole('checkbox', { name: 'Show archived' });
    expect(archived).not.toBeChecked();
    expect(screen.getByRole('checkbox', { name: 'Show children' })).toBeChecked();

    fireEvent.click(archived);
    expect(setShowArchived).toHaveBeenCalledOnce();
    expect(setShowArchived.mock.calls[0][0](false)).toBe(true);
  });

  it('publishes only filtered rows, in order, as archive candidates', () => {
    const group: SidebarProjectGroup = {
      directory: '/repo',
      sessions: [
        session({ id: 'a', title: 'Alpha' }),
        session({ id: 'routine', title: 'Nightly check', routineId: 'rt', status: 'busy' }),
        session({ id: 'b', title: 'Beta' }),
      ],
    };

    const { unmount } = renderSidebar(group, {});
    expect(visibleSidebarSessions.current?.map((s) => s.id)).toEqual(['a', 'b']);

    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    fireEvent.click(screen.getByRole('button', { name: 'Routines 1' }));
    expect(visibleSidebarSessions.current?.map((s) => s.id)).toEqual(['a', 'b', 'routine']);

    unmount();
    expect(visibleSidebarSessions.current).toBeNull();
  });

});
