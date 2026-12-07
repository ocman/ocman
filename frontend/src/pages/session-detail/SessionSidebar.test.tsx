// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { SessionSidebar, type SidebarProjectGroup } from './SessionSidebar';
import { SidebarSessionRow } from './SidebarSessionRow';
import type { GitInfo, Session } from '../../lib/api';
import { useWorkEpics } from '../../lib/queries';
import { visibleSidebarSessions } from '../../lib/sidebarHelpers';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { rememberConversationDraft, useNewConversationDrafts } from '../../lib/newConversationDrafts';
import { useBetaFeatures } from '../../lib/betaFeatures';
import { useBackendConversationDrafts } from '../../lib/backendConversationDrafts';
import { fetchJSON, postJSON } from '../../lib/api.requests';

vi.mock('../../lib/api.requests', async (original) => ({ ...await original<typeof import('../../lib/api.requests')>(), fetchJSON: vi.fn(async () => []), postJSON: vi.fn(async () => undefined) }));
import { cloneElement } from 'react';
import type { SessionSidebarProps } from './SessionSidebar';
import { countRender } from '../../lib/perfMonitor';

vi.mock('../../lib/perfMonitor', () => ({ countRender: vi.fn() }));

beforeEach(() => useBetaFeatures.setState({ factory: true }));

vi.mock('../../lib/queries', () => ({
  useWorkEpics: vi.fn(),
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

function gitInfo(branch: string): GitInfo {
  return { branch, ahead: 0, behind: 0, dirty: false };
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
      loadingRecentSessions={false}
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

  it('moves an unpinned child under its pinned parent', () => {
    const parent = session({ id: 'parent', title: 'Pinned parent', pinned: true, pinnedAt: 1 });
    const child = session({ id: 'child', title: 'Unpinned child', parentId: parent.id, directory: '/other' });
    const grandchild = session({ id: 'grandchild', title: 'Launched by child', directory: child.directory,
      creator: { platform: child.platform, sessionId: child.id, createdAt: 1 } });
    const other = session({ title: 'Unrelated session' });
    const repo: SidebarProjectGroup = { directory: '/repo', sessions: [other, parent], };
    const childProject = { ...repo, directory: child.directory, sessions: [grandchild, child] };
    const rendered = renderSidebar({ ...repo, sessions: [grandchild, child, other, parent] }, {}, { groups: [repo, childProject] });

    const childTitle = screen.getByText(child.title);
    const boundary = screen.getByTestId('flat-pinned-divider');
    expect(childTitle.compareDocumentPosition(boundary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    const childRow = childTitle.closest<HTMLElement>('[aria-selected]')!;
    expect(within(childRow).getByText('└─')).toHaveStyle({ '--depth': '1' });
    const grandchildRow = screen.getByText(grandchild.title).closest<HTMLElement>('[aria-selected]')!;
    expect(within(grandchildRow).getByText('└─')).toHaveStyle({ '--depth': '2' });
    expect(visibleSidebarSessions.current?.map(({ id }) => id)).toEqual([parent.id, child.id, grandchild.id, other.id]);

    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'no match' } });
    expect(screen.getByText(parent.title)).toBeInTheDocument();
    expect(screen.queryByText(child.title)).not.toBeInTheDocument();

    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: '' } });
    const unpinnedParent = { ...parent, pinned: false };
    rendered.update({ recentSessions: [grandchild, child, other, unpinnedParent],
      sidebarProjectGroups: [{ ...repo, sessions: [other, unpinnedParent] }, childProject] });
    expect(screen.getByText(child.title)).toBeInTheDocument();
    expect(screen.queryByTestId('flat-pinned-divider')).not.toBeInTheDocument();
  });

  it('orders an archived subagent below its running archived parent in Background', () => {
    const parent = session({ id: 'parent', title: 'Background parent', archived: true, status: 'busy', timeUpdated: 1 });
    const child = session({ id: 'child', title: 'Archived subagent', parentId: parent.id, sourceChild: true,
      archived: true, status: 'busy', timeUpdated: 2 });
    const group: SidebarProjectGroup = { directory: '/repo', sessions: [child, parent], };
    const view = renderSidebar(group, {});
    view.update({ activeId: child.id, activeDisplayStatus: 'busy' });
    const background = screen.getByRole('region', { name: 'Background 2' });
    const rows = within(background).getAllByRole('button', { name: /Session status: Busy/ });
    expect(rows[0]).toHaveTextContent(parent.title);
    expect(rows[1]).toHaveTextContent(child.title);
    expect(within(rows[1]).getByText('└─')).toHaveStyle({ '--depth': '1' });
    expect(visibleSidebarSessions.current?.map(({ id }) => id)).toEqual([parent.id, child.id]);
  });

  it('keeps an active child under its archived parent in Background', () => {
    const parent = session({ id: 'parent', title: 'Archived parent', archived: true });
    const child = session({ id: 'child', title: 'Active child', parentId: parent.id, status: 'busy' });
    const group: SidebarProjectGroup = { directory: '/repo', sessions: [child, parent], };
    const view = renderSidebar(group, {});
    view.update({ activeId: child.id, activeDisplayStatus: 'busy' });
    const expectNested = () => {
      const background = screen.getByRole('region', { name: 'Background 2' });
      expect(within(background).getByText(parent.title)).toBeInTheDocument();
      expect(within(background).getByText(child.title)).toBeInTheDocument();
      expect(screen.getAllByText(child.title)).toHaveLength(1);
      expect(visibleSidebarSessions.current?.map(({ id }) => id)).toEqual([parent.id, child.id]);
      const row = screen.getByText(child.title).closest('[aria-selected]') as HTMLElement;
      expect(row).toHaveAttribute('aria-selected', 'true');
      expect(row).toHaveClass('session-sidebar-item-child');
      expect(within(row).getByText('└─')).toHaveStyle({ '--depth': '1' });
    };
    expectNested();
    const archivedChild = { ...child, archived: true };
    view.update({ activeId: child.id, activeDisplayStatus: 'busy', recentSessions: [archivedChild, parent],
      sidebarProjectGroups: [{ ...group, sessions: [archivedChild, parent] }] });
    expectNested();
  });

  it('does not show a system stats footer', () => {
    renderSidebar({ directory: '/repo', sessions: [session()], }, {});
    expect(screen.queryByRole('button', { name: /system stats/i })).not.toBeInTheDocument();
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

  it('nests cross-project subsession cards with compact native agents in visible navigation order', () => {
    const parent = session({ id: 'ocm_parent', title: 'Implement authentication' });
    const child = session({ id: 'ocm_child', platform: 'another-tool', parentId: parent.id,
      title: 'Build login UI', directory: '/web-app', branch: 'feature/login' });
    const agent = session({ id: 'ocm_agent', platform: child.platform, parentId: child.id,
      sourceChild: true, title: 'Review accessibility', directory: child.directory, status: 'busy' });
    renderSidebar({ directory: '/repo', sessions: [agent, child, parent], },
      {});
    const childRow = screen.getByText(child.title).closest('.session-sidebar-item')!;
    const agentRow = screen.getByText(agent.title).closest('.session-sidebar-item')!;
    expect(childRow).toHaveClass('flat', 'session-sidebar-item-child');
    expect(within(childRow as HTMLElement).getByText('web-app')).toBeInTheDocument();
    expect(within(childRow as HTMLElement).getByText('feature/login')).toBeInTheDocument();
    expect(agentRow).toHaveClass('session-sidebar-item-child');
    expect(agentRow).not.toHaveClass('flat');
    expect(within(agentRow as HTMLElement).getByText('└─')).toHaveStyle({ '--depth': '2' });
    expect(visibleSidebarSessions.current?.map(({ id }) => id)).toEqual([parent.id, child.id, agent.id]);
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

  it.each(['starting', 'failed'] as const)('surfaces protected %s draft cleanup conflicts without native archive', async (phase) => {
    const id = 'ocm_01234567-89ab-4cde-8fab-0123456789ab';
    const metadata = { draftId: id, directory: '/repo', title: 'Protected draft' };
    const draft = { id, metadata, phase, createdAt: 1, steps: {}, result: {
      sessionId: id, platform: 'opencode', remoteId: 'local', directory: '/repo', firstMessageSent: false, firstMessageError: 'failed',
    } };
    vi.mocked(fetchJSON).mockResolvedValue([draft]);
    rememberConversationDraft(metadata);
    useBackendConversationDrafts.setState({ drafts: { [id]: draft } });
    const archive = vi.fn();
    renderSidebar({ directory: '/repo', sessions: [], }, {}, { onArchiveSession: archive });
    vi.mocked(postJSON).mockRejectedValueOnce(new Error('draft is already submitted or missing'));
    fireEvent.click(screen.getByRole('button', { name: 'Archive session' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('draft is already submitted');
    expect(screen.getByText('Protected draft')).toBeInTheDocument();
    expect(archive).not.toHaveBeenCalled();
  });

  describe.each([
    ['Factory', { factoryAttemptId: 'attempt' }],
    ['Routines', { routineId: 'routine' }],
    ['Plugins', { origin: 'plugin' }],
  ] as const)('%s category ownership', (label, origin) => {
    it('keeps selected and pinned descendants only in their category', () => {
      const rows = [
        session({ ...origin, title: 'Selected automated session', backgroundTaskCount: 1 }),
        session({ id: 'pinned-child', title: 'Pinned automated child', parentId: 's', pinned: true, status: 'busy' }),
        session({ id: 'plain', title: 'Ordinary pinned session', pinned: true }),
      ];
      renderSidebar({ directory: '/repo', sessions: rows, }, {});
      const toggle = screen.getByRole('button', { name: `${label} 2` });
      if (toggle.getAttribute('aria-expanded') !== 'true') fireEvent.click(toggle);
      const category = within(screen.getByRole('region', { name: `${label} 2` }));
      for (const title of ['Selected automated session', 'Pinned automated child']) {
        expect(category.getByText(title)).toBeInTheDocument();
        expect(screen.getAllByText(title)).toHaveLength(1);
      }
      expect(category.getByText('Selected automated session').closest('[aria-selected]')).toHaveAttribute('aria-selected', 'true');
      expect(toggle).toHaveAttribute('aria-current', 'true');
      expect(screen.getAllByText('Ordinary pinned session')).toHaveLength(1);
      expect(visibleSidebarSessions.current?.map(row => row.id)).toEqual(['plain', 's', 'pinned-child']);
    });
  });

  it('orders flat sessions by latest prompt or completion, not streaming activity', () => {
    const rows = [
      session({ id: 'streaming', title: 'Streaming activity', timeUpdated: 900, lastUserPromptAt: 100 }),
      session({ id: 'prompted', title: 'Latest prompt', timeUpdated: 300, lastUserPromptAt: 300 }),
      session({ id: 'completed', title: 'Latest completion', timeUpdated: 400, lastTurnCompletedAt: 400 }),
    ];
    renderSidebar({ directory: '/repo', sessions: rows, }, {});
    expect(visibleSidebarSessions.current?.map((row) => row.id)).toEqual(['completed', 'prompted', 'streaming']);
  });

  it('isolates 200 rows from transcript renders and updates only the active status row', async () => {
    const rows = Array.from({ length: 200 }, (_, index) => session({ id: index === 0 ? 's' : `row-${index}` }));
    const view = renderSidebar({ directory: '/repo', sessions: rows, }, {});
    await act(async () => {});
    vi.mocked(countRender).mockClear();
    for (let i = 0; i < 50; i++) view.update({});
    expect(vi.mocked(countRender).mock.calls.filter(([name]) => name === 'SessionSidebar')).toHaveLength(0);
    expect(vi.mocked(countRender).mock.calls.filter(([name]) => name === 'SidebarSessionRow')).toHaveLength(0);
    view.update({ activeDisplayStatus: 'busy' });
    expect(vi.mocked(countRender).mock.calls.filter(([name]) => name === 'SidebarSessionRow')).toHaveLength(1);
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

  it('shows settled snoozed sessions in their drawer while the main snoozed filter stays off', () => {
    const rows = [session({ id: 'nap', title: 'Sleeping session', status: 'done', archived: true, snoozedUntil: 9999999999999 })];
    renderSidebar({ directory: '/repo', sessions: rows, }, {});
    const toggle = screen.getByRole('button', { name: 'Snoozed 1' });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('Sleeping session')).not.toBeInTheDocument();
    fireEvent.click(toggle);
    const drawers = screen.getByRole('group', { name: 'Session drawers' });
    expect(within(drawers).getByText('Sleeping session')).toBeInTheDocument();
    expect(within(drawers).getByRole('button', { name: 'Unsnooze session' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Background 1' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    expect(screen.queryByRole('checkbox', { name: 'Show snoozed' })).not.toBeInTheDocument();
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'no matches' } });
    expect(screen.queryByRole('button', { name: 'Snoozed 1' })).not.toBeInTheDocument();
  });

  it('keeps snoozed pins and rows in their drawer despite saved filters', () => {
    localStorage.setItem('ocman:sidebar-filter:snoozed', 'true');
    const rows = [
      session({ id: 'pin', title: 'Snoozed pin', pinned: true, archived: true, snoozedUntil: Date.now() + 60_000 }),
      session({ id: 'nap', title: 'Snoozed row', archived: true, snoozedUntil: Date.now() + 60_000 }),
      session({ id: 'archive', title: 'Archived row', archived: true }),
    ];
    renderSidebar({ directory: '/repo', sessions: rows, }, {});
    expect(screen.queryByText('Snoozed pin')).not.toBeInTheDocument();
    expect(screen.queryByText('Snoozed row')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    expect(screen.queryByRole('checkbox', { name: 'Show snoozed' })).not.toBeInTheDocument();
    const toggle = screen.getByRole('button', { name: 'Snoozed 2' });
    fireEvent.click(toggle);
    expect(screen.getAllByText('Snoozed pin').length).toBeGreaterThan(0);
    expect(screen.getByText('Snoozed row')).toBeInTheDocument();
    expect(screen.queryByText('Archived row')).not.toBeInTheDocument();
    fireEvent.click(toggle);
    expect(screen.queryByText('Snoozed pin')).not.toBeInTheDocument();
  });

  it('reveals the active snoozed row only inside its category even when showing archives and prompts', () => {
    const rows = [session({ title: 'Active snoozed pin', pinned: true, pendingPermission: true, archived: true, snoozedUntil: 9999999999999 })];
    renderSidebar({ directory: '/repo', sessions: rows, }, {}, { showArchivedRecent: true });
    expect(within(screen.getByRole('region', { name: 'Snoozed 1' })).getByText('Active snoozed pin')).toBeInTheDocument();
    expect(screen.getAllByText('Active snoozed pin')).toHaveLength(1);
  });

  it('omits project and branch context on native agent rows', () => {
    const props = {
      session: session({ sourceChild: true }), active: false, activeId: 'other',
      activeDisplayStatus: 'done' as const, archiving: false, draft: false,
      debugMode: false, gitInfo: gitInfo('feature-branch'),
      onNavigateToSession: vi.fn(), onArchiveSession: vi.fn(), onPinSession: vi.fn(),
    };
    const { rerender } = render(<MemoryRouter><SidebarSessionRow {...props} depth={0} /></MemoryRouter>);
    expect(screen.getByText('repo')).toBeInTheDocument();
    expect(screen.getByText('feature-branch')).toBeInTheDocument();
    for (const depth of [1, 2]) {
      rerender(<MemoryRouter><SidebarSessionRow {...props} depth={depth} /></MemoryRouter>);
      expect(screen.queryByText('repo')).not.toBeInTheDocument();
      expect(screen.queryByText('feature-branch')).not.toBeInTheDocument();
      expect(screen.getByText('Fix thing')).toBeInTheDocument();
      expect(screen.getByTitle(new Date(1).toLocaleString())).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Archive session' })).toBeInTheDocument();
    }
  });

  it('renders the stored branch before git info is available', () => {
    render(<MemoryRouter><SidebarSessionRow session={session({ branch: 'fix/sidebar', lastMessageAt: 1000000, timeUpdated: 2000000 })}
      active={false} activeId="other" activeDisplayStatus="done" archiving={false}
      draft={false} debugMode={false} gitInfo={undefined} onNavigateToSession={vi.fn()}
      onArchiveSession={vi.fn()} onPinSession={vi.fn()} /></MemoryRouter>);
    expect(screen.getByText('fix/sidebar')).toBeInTheDocument();
    expect(screen.getByTitle(new Date(1000000).toLocaleString())).toBeInTheDocument();
  });

  beforeEach(() => {
    vi.mocked(fetchJSON).mockResolvedValue([]);
    vi.mocked(postJSON).mockReset().mockResolvedValue(undefined);
    useBackendConversationDrafts.setState({ drafts: {}, saveErrors: {}, conflicts: {}, recoveryTargets: {} });
    localStorage.clear();
    useNewConversationDrafts.setState({ drafts: [] });
    vi.mocked(useWorkEpics).mockClear().mockReturnValue({ data: [] } as never);
  });

  it('shows durable-only accounts in Recent and stops discarded row clicks', () => {
    rememberConversationDraft({ draftId: 'ocm_01234567-89ab-4cde-8fab-0123456789ab', directory: '/repo', title: 'Durable task' });
    const { container } = renderSidebar({ directory: '/repo', sessions: [], }, {});
    const row = screen.getByText('Durable task').closest('[data-perf="session-row"]')!;
    const click = vi.fn();
    document.body.addEventListener('click', click);
    fireEvent.click(within(row as HTMLElement).getByRole('button', { name: /Archive/ }));
    document.body.removeEventListener('click', click);
    expect(click).not.toHaveBeenCalled();
    expect(container).toBeInTheDocument();
  });

  it('includes drafts in the session list without a drafts header', () => {
    rememberConversationDraft({ draftId: 'draft', directory: '/repo', title: 'Prepared task' });
    const group: SidebarProjectGroup = { directory: '/repo', sessions: [session()], };
    renderSidebar(group, {});
    expect(screen.queryByText('Drafts')).not.toBeInTheDocument();
    const draft = screen.getByText('Prepared task').closest('.session-sidebar-item')!;
    const saved = screen.getByText('Fix thing').closest('.session-sidebar-item')!;
    expect(draft.compareDocumentPosition(saved) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Discard draft' })).toHaveClass('session-sidebar-archive-btn');
  });

  it.each([true, false])('places drafts below pinned rows and the divider, with normal sessions: %s', (withNormal) => {
    rememberConversationDraft({ draftId: 'draft', directory: '/repo', title: 'Prepared task' });
    const pinned = session({ id: 'pinned', title: 'Pinned task', pinned: true });
    const group: SidebarProjectGroup = {
      directory: '/repo', sessions: withNormal ? [pinned, session()] : [pinned],
    };
    renderSidebar(group, {});
    const draft = screen.getByText('Prepared task');
    const divider = screen.getByTestId('flat-pinned-divider');
    expect(screen.getByText('Pinned task').compareDocumentPosition(divider) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(divider.compareDocumentPosition(draft) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    if (withNormal) expect(draft.compareDocumentPosition(screen.getByText('Fix thing')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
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

  it('filters sessions, including pinned and active rows, by project', () => {
    const selected = session({ id: 'chosen', title: 'Selected worktree', directory: '/worktree', platform: 'r-other:opencode' });
    const pinned = session({ id: 'pinned', title: 'Other pinned', pinned: true });
    const groups: SidebarProjectGroup[] = [
      { key: 'git:selected', directory: '/selected', sessions: [selected] },
      { directory: '/repo', sessions: [session(), pinned] },
    ];
    renderSidebar({ ...groups[0], sessions: [session(), pinned, selected] }, {}, { groups });
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    const selector = screen.getByRole('combobox', { name: 'Project' });
    expect(screen.queryByRole('option', { name: '__pinned__' })).not.toBeInTheDocument();
    fireEvent.click(selector);
    fireEvent.click(screen.getByRole('option', { name: '/selected' }));
    expect(screen.getByText('Selected worktree')).toBeInTheDocument();
    expect(screen.queryByText('Fix thing')).not.toBeInTheDocument();
    expect(screen.queryByText('Other pinned')).not.toBeInTheDocument();
    expect(visibleSidebarSessions.current?.map((s) => s.id)).toEqual(['chosen']);
    fireEvent.click(selector);
    fireEvent.click(screen.getByRole('option', { name: 'All projects' }));
    expect(screen.getAllByText('Fix thing').length).toBeGreaterThan(0);
    expect(screen.getAllByText('Other pinned').length).toBeGreaterThan(0);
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

  it('uses compact relative times', () => {
    const now = Date.now();
    const group: SidebarProjectGroup = {
      directory: '/repo',
      sessions: [
        session({ timeUpdated: now }),
        session({ id: 's2', title: 'Older', timeUpdated: now - 86_400_000 }),
      ],
    };

    renderSidebar(group, {});

    expect(screen.getByText('now')).toBeInTheDocument();
    expect(screen.getByText('1d')).toBeInTheDocument();
  });

  it('renders a flat recent list with project, title, branch, and time', () => {
    const now = Date.now();
    const group: SidebarProjectGroup = {
      directory: '/workspace/repo',
      sessions: [session({ directory: '/workspace/repo', timeUpdated: now })],
    };

    renderSidebar(group, { '/workspace/repo': gitInfo('main') });

    const row = screen.getByText('Fix thing').closest('.session-sidebar-item');
    expect(row).toHaveClass('flat');
    expect(row).toHaveTextContent('workspace/repo');
    expect(row).toHaveTextContent('Fix thing');
    expect(row).toHaveTextContent('main');
    expect(row).toHaveTextContent('now');
  });

  it('shows pinned flat rows without a heading and separates normal rows', () => {
    const group: SidebarProjectGroup = {
      directory: '/repo',
      sessions: [session({ pinned: true }), session({ id: 'normal', title: 'Normal session' })],
    };

    renderSidebar(group, {});

    expect(screen.queryByText('Pinned')).not.toBeInTheDocument();
    expect(screen.getByTestId('flat-pinned-divider')).toBeInTheDocument();
    expect(screen.getByText('Normal session')).toBeInTheDocument();
  });

  it('reserves branch space while git info loads', () => {
    const group: SidebarProjectGroup = {
      directory: '/repo', sessions: [session()],
    };
    renderSidebar(group, {});

    expect(screen.getByText('Fix thing').closest('.session-sidebar-item'))
      .toContainElement(document.querySelector('.session-sidebar-git-slot'));
  });

  it('opens the new-session project selector from the header', () => {
    const onNewSession = vi.fn();
    const group: SidebarProjectGroup = {
      directory: '/repo', sessions: [session()],
    };
    renderSidebar(group, {}, { onNewSession });

    fireEvent.click(screen.getByRole('button', { name: 'New session' }));

    expect(onNewSession).toHaveBeenCalledOnce();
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

  it('hides child sessions from the filter popup', () => {
    const group: SidebarProjectGroup = {
      directory: '/repo',
      sessions: [session(), session({ id: 'child', title: 'Child task', parentId: 's' })],
    };

    renderSidebar(group, {});
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show children' }));

    expect(screen.queryByText('Child task')).not.toBeInTheDocument();
    expect(screen.getByText('Fix thing')).toBeInTheDocument();
  });

  describe('always-visible sessions', () => {
    it.each(['children', 'factory', 'factory descendants', 'routines', 'search'] as const)('keeps opened and pinned sessions despite the %s filter', (filter) => {
      const overrides: Partial<Session> = filter === 'children' ? { parentId: 'parent' }
        : filter === 'factory' ? { factoryAttemptId: 'attempt' }
        : filter === 'factory descendants' ? { parentId: 'factory' }
        : filter === 'routines' ? { routineId: 'rt' } : {};
      const rows = [
        session({ ...overrides, title: 'Opened task' }),
        session({ ...overrides, id: 'pin', title: 'Pinned task', pinned: true, pinnedAt: 1 }),
        session({ ...overrides, id: 'other', title: 'Hidden task' }),
        ...(filter === 'factory descendants' ? [session({ id: 'factory', title: 'Hidden parent', factoryAttemptId: 'attempt' })] : []),
      ];
      renderSidebar({ directory: '/repo', sessions: rows, },
        {});
      if (filter === 'children') {
        fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
        fireEvent.click(screen.getByRole('checkbox', { name: 'Show children' }));
      } else if (filter === 'search') {
        fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'no-match' } });
      }
      expect(screen.getByText('Opened task')).toBeInTheDocument();
      expect(screen.getAllByText('Pinned task').length).toBeGreaterThan(0);
      expect(screen.queryByText('Hidden task')).not.toBeInTheDocument();
      expect(visibleSidebarSessions.current?.map((row) => row.id)).toEqual(['pin', 's']);
    });
  });

  it('shows running Factory sessions only in their drawer without fetching Epics', () => {
    localStorage.setItem('ocman:sidebar-filter:factory', 'true');
    const group: SidebarProjectGroup = {
      directory: '/repo',
      sessions: [
        session(),
        session({ id: 'grandchild', title: 'Factory grandchild', parentId: 'child', status: 'busy' }),
        session({ id: 'child', title: 'Factory child', parentId: 'factory', status: 'busy' }),
        session({ id: 'factory', title: 'Factory task', factoryAttemptId: 'attempt', status: 'busy' }),
        session({ id: 'normal-child', title: 'Normal child', parentId: 's' }),
        session({ id: 'remote-child', title: 'Remote child', parentId: 'factory', platform: 'r-box:opencode' }),
      ],
    };

    renderSidebar(group, {});

    expect(screen.queryByText('Factory task')).not.toBeInTheDocument();
    expect(screen.queryByText('Factory child')).not.toBeInTheDocument();
    expect(screen.queryByText('Factory grandchild')).not.toBeInTheDocument();
    expect(screen.getByText('Normal child')).toBeInTheDocument();
    expect(screen.getByText('Remote child')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    expect(screen.queryByRole('checkbox', { name: 'Show factory' })).not.toBeInTheDocument();
    const showFactory = screen.getByRole('button', { name: 'Factory 3' });

    fireEvent.click(showFactory);
    expect(screen.getByText('Factory task')).toBeInTheDocument();
    expect(screen.getByText('Factory child')).toBeInTheDocument();
    expect(screen.getByText('Factory grandchild')).toBeInTheDocument();

    fireEvent.click(showFactory);
    expect(screen.queryByText('Factory child')).not.toBeInTheDocument();
    expect(screen.queryByText('Factory grandchild')).not.toBeInTheDocument();
    // The session rows carry the tag; the sidebar never polls /api/factory/epics.
    expect(useWorkEpics).not.toHaveBeenCalled();
  });

  describe.each([
    ['routine', { routineId: 'rt' }, 'Routines'],
    ['plugin', { origin: 'plugin' }, 'Plugins'],
  ] as const)('%s sessions', (_origin, originFields, drawer) => {
    it('reveals running sessions only in their drawer', () => {
      const group: SidebarProjectGroup = {
        directory: '/repo',
        sessions: [
          session(),
          session({ id: 'origin', title: 'Automated check', ...originFields, status: 'busy' }),
          session({ id: 'origin-child', title: 'Automated child', parentId: 'origin', status: 'busy' }),
        ],
      };

      renderSidebar(group, {});

      expect(screen.queryByText('Automated check')).not.toBeInTheDocument();
      expect(screen.queryByText('Automated child')).not.toBeInTheDocument();
      expect(screen.getByText('Fix thing')).toBeInTheDocument();
      fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
      expect(screen.queryByRole('checkbox', { name: 'Show routines' })).not.toBeInTheDocument();
      fireEvent.click(screen.getByRole('button', { name: `${drawer} 2` }));
      const drawerRows = within(screen.getByRole('region', { name: `${drawer} 2` }));
      expect(drawerRows.getByText('Automated check')).toBeInTheDocument();
      expect(drawerRows.getByText('Automated child')).toBeInTheDocument();
      expect(screen.getAllByText('Automated check')).toHaveLength(1);
      expect(screen.getAllByText('Automated child')).toHaveLength(1);
    });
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

  it('publishes a pinned session once although it also sits in its project group', () => {
    const pinned = session({ id: 'p', pinned: true, pinnedAt: 1 });
    renderSidebar({ directory: '/repo', sessions: [pinned, session({ id: 'o' })], }, {});
    expect(visibleSidebarSessions.current?.map((s) => s.id)).toEqual(['p', 'o']);
  });

  it('hides Factory descendants when the attempt is absent', () => {
    // The server tags direct children of an attempt session; deeper
    // descendants are hidden through the parent chain.
    const group: SidebarProjectGroup = {
      directory: '/repo',
      sessions: [
        session(),
        session({ id: 'grandchild', title: 'Factory grandchild', parentId: 'child' }),
        session({ id: 'child', title: 'Factory child', parentId: 'factory', factoryAttemptId: 'attempt' }),
      ],
    };

    renderSidebar(group, {});

    expect(screen.queryByText('Factory child')).not.toBeInTheDocument();
    expect(screen.queryByText('Factory grandchild')).not.toBeInTheDocument();
    expect(screen.getByText('Fix thing')).toBeInTheDocument();
  });

  it('filters from the persistent fuzzy title search', () => {
    const group: SidebarProjectGroup = {
      directory: '/repo',
      sessions: [session(), session({ id: 'other', title: 'Unrelated work' })],
    };

    renderSidebar(group, {});
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), {
      target: { value: 'fxthg' },
    });

    expect(screen.getByText('Fix thing')).toBeInTheDocument();
    expect(screen.queryByText('Unrelated work')).not.toBeInTheDocument();
  });

  it('searches project paths and branches', () => {
    const group: SidebarProjectGroup = {
      directory: '/workspace/ocman',
      sessions: [
        session({ directory: '/workspace/ocman' }),
        session({ id: 'other', title: 'Other work', directory: '/workspace/elsewhere' }),
      ],
    };
    renderSidebar(group, {
      '/workspace/ocman': gitInfo('feature/sidebar-search'),
      '/workspace/elsewhere': gitInfo('main'),
    });
    const search = screen.getByRole('searchbox', { name: 'Search sessions' });

    fireEvent.change(search, { target: { value: 'ocman' } });
    expect(screen.getByText('Fix thing')).toBeInTheDocument();
    expect(screen.queryByText('Other work')).not.toBeInTheDocument();

    fireEvent.change(search, { target: { value: 'sidebar-search' } });
    expect(screen.getByText('Fix thing')).toBeInTheDocument();
    expect(screen.queryByText('Other work')).not.toBeInTheDocument();
  });
});
