// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { Session } from '../../lib/api';
import { api } from '../../lib/api';
import { postJSON } from '../../lib/api.requests';
import { useIsPhone } from '../../lib/useIsPhone';
import { useUiStore } from '../../lib/uiStore';
import type { DashboardCtx } from './context';
import { SessionsTab } from './SessionsTab';


const dashboard = vi.fn();
vi.mock('./context', () => ({ useDashboard: () => dashboard() }));
vi.mock('../../lib/useIsPhone', () => ({ useIsPhone: vi.fn() }));
vi.mock('../../lib/headerContext', () => ({ usePageTitle: vi.fn() }));
vi.mock('../../lib/api.requests', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../lib/api.requests')>()),
  postJSON: vi.fn(() => Promise.resolve({ matches: [], indexing: false })),
}));
vi.mock('../../components/SessionTable', () => ({
  SessionTable: ({ sessions, loading, includeArchived, snippets, summaryOnlyIds, emptyState }: {
    sessions: Session[]; loading: boolean; includeArchived: boolean;
    snippets?: ReadonlyMap<string, string>; summaryOnlyIds?: ReadonlySet<string>; emptyState: React.ReactNode;
  }) =>
    <section aria-label="Results" data-loading={loading} data-archived={includeArchived}>
      {sessions.length || loading ? sessions.map(s => (
        <p key={s.id} data-summary={summaryOnlyIds?.has(s.id) ? 'true' : undefined}>
          {s.title}
          {snippets?.get(s.id) ? <span> — {snippets.get(s.id)}</span> : null}
        </p>
      )) : emptyState}
    </section>,
}));
vi.mock('./DashboardToolbar', () => ({
  DashboardToolbar: ({ search, setSearch, onAction }: { search: string; setSearch: (s: string) => void; onAction: () => void }) =>
    <><input aria-label="Search sessions" value={search} onChange={e => setSearch(e.target.value)} /><button onClick={onAction}>New session</button></>,
}));

const sessions = [
  { id: 'busy', title: 'Running work', status: 'busy', directory: '/repo' },
  { id: 'waiting', title: 'Waiting work', status: 'waiting', directory: '/repo' },
  { id: 'permission', title: 'Permission work', status: 'busy', pendingPermission: true, directory: '/repo' },
  { id: 'question', title: 'Question work', status: 'done', pendingQuestion: true, directory: '/repo' },
  { id: 'done', title: 'Finished work', status: 'done', directory: '/repo' },
  { id: 'other', title: 'Other project', status: 'busy', directory: '/other' },
] as unknown as Session[];

const ctx = (overrides: Partial<DashboardCtx> = {}) => ({
  sessions, projects: [], sessionsLoading: false, sessionsError: null,
  sessionsFetching: false, sessionsRefreshError: false, hasSessionsOutsideRange: false,
  loadSessions: vi.fn(), timeRange: 24, setTimeRange: vi.fn(),
  showArchived: false, setShowArchived: vi.fn(), dirScope: '', setDirScope: vi.fn(), ...overrides,
});

function mount(overrides: Partial<DashboardCtx> = {}) {
  const value = ctx(overrides);
  dashboard.mockReturnValue(value);
  const view = render(<MemoryRouter><SessionsTab /></MemoryRouter>);
  return { ...view, value };
}

beforeEach(() => {
  localStorage.clear();
  vi.mocked(useIsPhone).mockReturnValue(true);
  vi.mocked(postJSON).mockReset();
  vi.mocked(postJSON).mockImplementation(async (url) => (url === '/api/projects/resolve' ? [] : { matches: [], indexing: false }));
});

describe('session status filters', () => {
  it('lets desktop search include plugin runs and clears that preference with the search', () => {
    vi.mocked(useIsPhone).mockReturnValue(false);
    mount({ sessions: [{ ...sessions[0], title: 'Deploy plugin run', origin: 'plugin' }] });
    const search = screen.getByLabelText('Search sessions');
    fireEvent.change(search, { target: { value: 'Deploy' } });
    expect(screen.queryByText('Deploy plugin run')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show plugins' }));
    expect(screen.getByText('Deploy plugin run')).toBeVisible();
    fireEvent.change(search, { target: { value: 'No match' } });
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
    fireEvent.change(search, { target: { value: 'Deploy' } });
    expect(screen.getByRole('checkbox', { name: 'Show plugins' })).not.toBeChecked();
    expect(screen.queryByText('Deploy plugin run')).not.toBeInTheDocument();
  });

  it.each([true, false])('allows explicitly included archives in search, phone=%s', (phone) => {
    vi.mocked(useIsPhone).mockReturnValue(phone);
    mount({ showArchived: true, sessions: [
      { ...sessions[0], title: 'Archived deploy', archived: true },
      { ...sessions[1], title: 'Deploy plugin run', origin: 'plugin', pinned: true },
    ] });
    fireEvent.change(screen.getByLabelText('Search sessions'), { target: { value: 'Deploy' } });
    expect(screen.getByText('Archived deploy')).toBeVisible();
    expect(screen.queryByText('Deploy plugin run')).not.toBeInTheDocument();
  });

  it.each([true, false])('includes backend-resolved source sessions in a final project scope, phone=%s', async (phone) => {
    vi.mocked(useIsPhone).mockReturnValue(phone);
    const resolve = vi.spyOn(api, 'resolveProjectIdentities').mockImplementation(async (checkouts) => checkouts.map((checkout) => checkout.directory === '/source'
      ? { key: 'final', directory: '/final/repo' }
      : { key: 'other', directory: checkout.directory }));
    try {
      mount({
        dirScope: '/final',
        projects: [{ directory: '/final/repo', projectKey: 'final' }] as DashboardCtx['projects'],
        sessions: [
          { ...sessions[0], id: 'source', title: 'Source work', directory: '/source', remoteId: 'box' },
          { ...sessions[0], id: 'target', title: 'Target work', directory: '/final/repo' },
          { ...sessions[0], id: 'unrelated', title: 'Unrelated work', directory: '/other' },
        ],
      });
      expect(await screen.findByText('Source work')).toBeInTheDocument();
      expect(screen.getByText('Target work')).toBeInTheDocument();
      expect(screen.queryByText('Unrelated work')).not.toBeInTheDocument();
    } finally { resolve.mockRestore(); }
  });

  it('remeasures phone filters on height changes and dismisses if the trigger leaves the viewport', () => {
    try {
      vi.stubGlobal('innerHeight', 844);
      mount();
      const trigger = screen.getByRole('button', { name: 'Filter sessions' });
      const bounds = vi.spyOn(trigger, 'getBoundingClientRect');
      bounds.mockReturnValue(new DOMRect(250, 100, 44, 44));
      fireEvent.click(trigger);
      const filters = screen.getByRole('dialog', { name: 'Session filters' });
      expect(filters).toHaveStyle({ top: '152px' });

      bounds.mockReturnValue(new DOMRect(250, 60, 44, 44));
      vi.stubGlobal('innerHeight', 540);
      fireEvent(window, new Event('resize'));
      expect(filters).toHaveStyle({ top: '112px' });

      bounds.mockReturnValue(new DOMRect(250, -50, 44, 44));
      vi.stubGlobal('innerHeight', 520);
      fireEvent(window, new Event('resize'));
      expect(filters).not.toBeInTheDocument();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('keeps selected filters applied when the popover closes', () => {
    mount({ sessions: [...sessions, { ...sessions[0], id: 'routine', title: 'Routine session', routineId: 'r1' }] });
    const toggle = screen.getByRole('button', { name: 'Filter sessions' });
    fireEvent.click(toggle);
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show routines' }));
    fireEvent.click(toggle);
    expect(screen.getByText('Routine session')).toBeInTheDocument();
    expect(toggle).toHaveClass('oc-button--accent');
    fireEvent.click(toggle);
    expect(screen.getByRole('checkbox', { name: 'Show routines' })).toBeChecked();
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(toggle).toHaveFocus();
  });

  it('chooses a project from its icon and returns focus to the toolbar', () => {
    const { value } = mount({ projects: [{ directory: '/repo' }] as DashboardCtx['projects'] });
    const project = screen.getByRole('button', { name: 'Choose project' });
    fireEvent.click(project);
    fireEvent.click(screen.getByRole('combobox', { name: 'Project scope' }));
    fireEvent.click(screen.getByRole('option', { name: '/repo' }));
    expect(value.setDirScope).toHaveBeenCalledWith('/repo');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(project).toHaveFocus();
  });

  it('retains mobile loading, archive and retry controls', () => {
    const { value } = mount({ sessions: [], sessionsFetching: true, sessionsError: 'Unable to load sessions' });
    expect(screen.queryByRole('region', { name: 'Results' })).not.toBeInTheDocument();
    expect(screen.getByRole('alert')).toHaveTextContent('Unable to load sessions');
    expect(screen.getByRole('button', { name: 'Retry' })).toBeDisabled();
    fireEvent.click(screen.getByRole('button', { name: 'Filter sessions' }));
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show archived' }));
    expect(value.setShowArchived).toHaveBeenCalledWith(true);
    expect(localStorage.getItem('ocman:sidebar-filter:archived')).toBe('true');
  });

  it('clears phone filters along with the search when no sessions match', () => {
    localStorage.setItem('ocman:sidebar-filter:children', 'false');
    mount({ sessions: [{ ...sessions[0], parentId: 'parent' }] });
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search sessions' }), { target: { value: 'other' } });
    fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
    expect(screen.getByRole('searchbox', { name: 'Search sessions' })).toHaveValue('');
    expect(screen.getByText('Running work')).toBeVisible();
  });

  it('retries failures and opens the project session picker', () => {
    const open = vi.fn();
    const previous = useUiStore.getState().openProjectSessionPalette;
    useUiStore.setState({ openProjectSessionPalette: open });
    const { value } = mount({ sessionsError: 'Try again' });
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(value.loadSessions).toHaveBeenCalled();
    act(() => fireEvent.click(screen.getByRole('button', { name: 'New session' })));
    expect(open).toHaveBeenCalled();
    useUiStore.setState({ openProjectSessionPalette: previous });
  });

  it.each([true, false])('searches conversation messages and merges loaded and older matches, phone=%s', async (phone) => {
    vi.useFakeTimers();
    try {
      vi.mocked(useIsPhone).mockReturnValue(phone);
      vi.mocked(postJSON).mockImplementation(async (url) => {
        if (url === '/api/projects/resolve') return [];
        return {
          matches: [
            { id: 'busy', title: 'Running work', directory: '/repo', timeUpdated: 1_700_000_000_000, snippet: '…retry needle backoff…' },
            { id: 'older', title: 'Older conversation', directory: '/repo', timeUpdated: 1_690_000_000_000, snippet: '…found needle in archive…' },
            { id: 'merged-source', title: 'Merged source conversation', directory: '/merged-source', timeUpdated: 1_680_000_000_000, snippet: '…needle from merged checkout…' },
          ],
          indexing: true,
        };
      });
      mount({ dirScope: '/repo' });
      fireEvent.change(screen.getByLabelText('Search sessions'), { target: { value: 'needle' } });
      expect(screen.getByRole('status')).toHaveTextContent('Searching conversations…');
      await act(async () => { await vi.advanceTimersByTimeAsync(250); });
      expect(postJSON).toHaveBeenCalledWith('/api/sessions/search', {
        query: 'needle',
        directory: '/repo',
        excludeArchived: true,
        excludeSnoozed: true,
        excludeFactory: true,
        excludeRoutines: true,
      }, { signal: expect.any(AbortSignal) });
      expect(screen.getByRole('status')).toHaveTextContent('Still indexing older conversations…');
      expect(screen.getByText('Running work')).toBeVisible();
      expect(screen.getByText('— …retry needle backoff…')).toBeVisible();
      const older = screen.getByText('Older conversation');
      expect(older).toBeVisible();
      expect(older).toHaveAttribute('data-summary', 'true');
      expect(screen.getByText('— …found needle in archive…')).toBeVisible();
      // Backend-scoped matches from merged source directories must not be dropped by the client fallback.
      const merged = screen.getByText('Merged source conversation');
      expect(merged).toBeVisible();
      expect(merged).toHaveAttribute('data-summary', 'true');
    } finally {
      vi.useRealTimers();
    }
  });

  it('passes includePluginSessions when Show plugins is checked and reports unavailable search', async () => {
    vi.useFakeTimers();
    try {
      vi.mocked(useIsPhone).mockReturnValue(false);
      vi.mocked(postJSON).mockRejectedValue(new Error('offline'));
      mount();
      fireEvent.change(screen.getByLabelText('Search sessions'), { target: { value: 'needle' } });
      fireEvent.click(screen.getByRole('checkbox', { name: 'Show plugins' }));
      await act(async () => { await vi.advanceTimersByTimeAsync(250); });
      expect(postJSON).toHaveBeenCalledWith('/api/sessions/search', {
        query: 'needle',
        includePluginSessions: true,
        excludeArchived: true,
        excludeSnoozed: true,
        excludeFactory: true,
        excludeRoutines: true,
      }, { signal: expect.any(AbortSignal) });
      expect(screen.getByRole('status')).toHaveTextContent('Conversation search unavailable');
    } finally {
      vi.useRealTimers();
    }
  });
});
