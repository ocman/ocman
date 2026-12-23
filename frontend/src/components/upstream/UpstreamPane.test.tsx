// @vitest-environment jsdom
import { act, fireEvent, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { UpstreamPane } from './UpstreamPane';
import * as upstreamApi from '../../lib/upstreamApi';
import { renderWithQuery as render } from '../../test/renderWithQuery';
import { useUpstreamPreferences } from '../../lib/upstreamPreferences';
import type { GitCommandHint } from '../../lib/useGlobalEvents';
import { useProjectTarget } from '../../lib/useProjectTarget';
import { prWorkflowApi, type PRLink } from '../../lib/prWorkflowApi';
import { ConfirmContext } from '../../lib/useConfirm';

vi.mock('../../lib/prWorkflowApi', () => ({ prWorkflowApi: { links: vi.fn(), metadata: vi.fn(), change: vi.fn() } }));

const upstreamListMock = vi.hoisted(() => ({ items: [] as unknown[], error: null as Error | null, page: 1, hasMore: false, setPage: vi.fn(), refresh: vi.fn() }));
const gitHints = vi.hoisted(() => new Set<(hint: GitCommandHint) => void>());
vi.mock('../../lib/useGlobalEvents', async (importOriginal) => ({
  ...await importOriginal<typeof import('../../lib/useGlobalEvents')>(),
  onGitCommand: (cb: (hint: GitCommandHint) => void) => {
    gitHints.add(cb);
    return () => gitHints.delete(cb);
  },
}));

vi.mock('../../lib/useGitInfo', () => ({
  useGitInfo: vi.fn(() => ({ infos: {}, loading: false, error: null })),
}));
vi.mock('../../lib/useUpstreamList', () => ({
  useUpstreamList: () => ({
    items: upstreamListMock.items, loading: false, error: upstreamListMock.error, page: upstreamListMock.page,
    pagination: { page: upstreamListMock.page, hasMore: upstreamListMock.hasMore }, rateLimit: { limited: false },
    refresh: upstreamListMock.refresh, setPage: upstreamListMock.setPage,
  }),
}));

const upstreams = [
  { remote: 'origin', host: 'github.com', type: 'github' as const, repo: 'a/repo' },
  { remote: 'mirror', host: 'code.example', type: 'forgejo' as const, repo: 'a/repo' },
];
const linked: PRLink = {
  sessionId: 's1', platform: 'r-box:opencode', remoteId: 'box', directory: '/repo', remote: upstreams[0], number: 42, watching: false,
  pr: { ...upstreams[0], number: 42, title: 'Linked patch', status: 'merged', url: 'https://github.com/a/repo/pull/42', branch: 'patch', author: 'alice', updatedAt: '', body: '', labels: [], assignees: [], requestedReviewers: [], crossFork: false },
};

beforeEach(() => {
  vi.clearAllMocks();
  upstreamListMock.refresh.mockResolvedValue(true);
  localStorage.clear();
  useUpstreamPreferences.setState(useUpstreamPreferences.getInitialState());
  upstreamListMock.items = [];
  upstreamListMock.error = null;
  upstreamListMock.page = 1;
  upstreamListMock.hasMore = false;
  vi.spyOn(upstreamApi, 'fetchForgeUser').mockResolvedValue({ login: 'alice', host: 'github.com' });
});

describe('UpstreamPane owner-scoped resources', () => {
  it('shows a linked refresh error and retry while browsing the repository', async () => {
    vi.mocked(prWorkflowApi.links).mockImplementation(async (_id, _platform, fresh) => {
      if (fresh) throw new Error('offline');
      return { pullRequests: [linked] };
    });
    vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [linked] });
    let refresh: (() => void) | undefined;
    render(<ConfirmContext.Provider value={vi.fn()}><UpstreamPane sessionId="s1" launchPlatform={linked.platform} directory="/repo" remoteId="box" upstreams={upstreams} onRefresh={(callback) => { refresh = callback; }} /></ConfirmContext.Provider>);
    await screen.findByRole('tabpanel', { name: 'Linked PRs' });
    await userEvent.click(screen.getByRole('tab', { name: 'PRs' }));
    await act(async () => refresh!());
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not refresh linked PRs.');
    await userEvent.click(screen.getByRole('button', { name: 'Retry links' }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByRole('tabpanel', { name: 'PRs' })).toBeVisible();
  });

  it('discovers links on Issues, opens the first tab, and restores browsing after unlink', async () => {
    useUpstreamPreferences.getState().setPreferences({ tab: 'issues' });
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [] });
    vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [linked] });
    vi.mocked(prWorkflowApi.change).mockResolvedValue(undefined);
    const view = (linksVersion: number) => <ConfirmContext.Provider value={vi.fn()}><UpstreamPane sessionId="s1" launchPlatform={linked.platform} linksVersion={linksVersion} directory="/repo" remoteId="box" upstreams={upstreams} /></ConfirmContext.Provider>;
    const user = userEvent.setup();
    const { rerender } = render(view(0));
    await act(async () => {});
    expect(screen.queryByRole('tab', { name: 'Linked PRs' })).not.toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Issues' })).toHaveAttribute('aria-selected', 'true');

    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [linked] });
    rerender(view(1));
    const linkedTab = await screen.findByRole('tab', { name: 'Linked PRs' });
    expect(screen.getAllByRole('tab')).toEqual([linkedTab, screen.getByRole('tab', { name: 'PRs' }), screen.getByRole('tab', { name: 'Issues' })]);
    expect(screen.getByRole('tabpanel', { name: 'Linked PRs' })).toBeVisible();
    expect(screen.getByRole('link', { name: '#42 Linked patch' })).toBeVisible();
    expect(screen.queryByRole('radio', { name: 'open' })).not.toBeInTheDocument();

    await user.click(screen.getByRole('tab', { name: 'Issues' }));
    expect(screen.queryByRole('region', { name: 'Linked pull requests' })).not.toBeInTheDocument();
    await user.click(linkedTab);
    expect(prWorkflowApi.metadata).toHaveBeenCalledOnce();
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [] });
    await user.click(screen.getByRole('button', { name: 'Unlink' }));
    expect(screen.queryByRole('tab', { name: 'Linked PRs' })).not.toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Issues' })).toHaveAttribute('aria-selected', 'true');
  });

  it('shows links without an upstream and does not carry them to another owner', async () => {
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [linked] });
    vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [linked] });
    const view = (platform: string) => <ConfirmContext.Provider value={vi.fn()}><UpstreamPane sessionId="s1" launchPlatform={platform} directory="/repo" remoteId="box" upstreams={[]} /></ConfirmContext.Provider>;
    const { rerender } = render(view(linked.platform));
    expect(await screen.findByRole('tabpanel', { name: 'Linked PRs' })).toBeVisible();
    expect(screen.getAllByRole('tab')).toHaveLength(1);
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [] });
    await act(async () => rerender(view('r-other:opencode')));
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
    expect(screen.getByText('No supported upstream detected')).toBeVisible();
  });

  it.each([true, false])('refreshes linked PRs with the sidebar, supported upstream=%s', async (supported) => {
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [] });
    let refresh: (() => void) | undefined;
    const onRefresh = (callback: () => void) => { refresh = callback; };
    render(<ConfirmContext.Provider value={vi.fn()}><UpstreamPane sessionId="s1" launchPlatform="r-box:opencode" directory="/repo" remoteId="box" upstreams={supported ? [upstreams[0]] : []} onRefresh={onRefresh} /></ConfirmContext.Provider>);
    await waitFor(() => expect(prWorkflowApi.links).toHaveBeenCalledWith('s1', 'r-box:opencode', false));
    expect(refresh).toBeDefined();
    vi.mocked(prWorkflowApi.links).mockClear();
    await act(async () => { refresh!(); });
    expect(prWorkflowApi.links).toHaveBeenCalledWith('s1', 'r-box:opencode', true);
    expect(screen.queryByRole('region', { name: 'Linked pull requests' })).not.toBeInTheDocument();
    if (supported) expect(upstreamListMock.refresh).toHaveBeenCalledOnce();
  });

  it('accepts newly arriving sibling hints during an unresolved session transition', async () => {
    function PinnedPane({ current, session }: { current?: string; session?: { projectId: string; remoteId: string } }) {
      const target = useProjectTarget(current, session);
      return <UpstreamPane directory={target.directory} projectId={target.projectId} currentDirectory={current} remoteId={target.remoteId} upstreams={[upstreams[0]]} actionsEnabled={!!session} />;
    }
    const { rerender, unmount } = render(<PinnedPane current="/first" session={{ projectId: 'p', remoteId: 'box' }} />);
    await act(async () => {});
    vi.useFakeTimers();
    try {
      rerender(<PinnedPane />);
      act(() => {
        for (const cb of gitHints) cb({ sessionID: 'background', action: 'push', remoteId: 'box', projectId: 'p', directory: '/third' });
        vi.advanceTimersByTime(750);
      });
      expect(upstreamListMock.refresh).toHaveBeenCalledOnce();
      unmount();
    } finally { vi.useRealTimers(); }
  });
  it('debounces same-project git hints including sibling worktrees, and cancels on unmount', async () => {
    const { unmount, rerender } = render(<UpstreamPane directory="/repo" currentDirectory="/first" projectId="p" remoteId="box" upstreams={[upstreams[0]]} />);
    await act(async () => {});
    vi.useFakeTimers();
    try {
      const emit = (patch: Partial<GitCommandHint> = {}) => {
        const hint: GitCommandHint = { sessionID: 's', action: 'push', remoteId: 'box', projectId: 'p', directory: '/sibling', ...patch };
        act(() => { for (const cb of gitHints) cb(hint); });
      };
      emit({ remoteId: 'other' });
      emit({ projectId: 'other' });
      act(() => vi.advanceTimersByTime(1000));
      expect(upstreamListMock.refresh).not.toHaveBeenCalled();
      emit();
      emit({ action: 'commit' });
      rerender(<UpstreamPane directory="/repo" currentDirectory="/second" projectId="p" remoteId="box" upstreams={[upstreams[0]]} />);
      act(() => vi.advanceTimersByTime(750));
      expect(upstreamListMock.refresh).toHaveBeenCalledOnce();
      expect(upstreamListMock.refresh).toHaveBeenCalledWith(false);
      emit();
      unmount();
      act(() => vi.advanceTimersByTime(1000));
      expect(upstreamListMock.refresh).toHaveBeenCalledOnce();
      expect(gitHints.size).toBe(0);
    } finally { vi.useRealTimers(); }
  });

  it('keeps the selected tab and independent filters across projects and pane reopening', async () => {
    const user = userEvent.setup();
    const { unmount } = render(<UpstreamPane directory="/repo" remoteId="box" upstreams={upstreams} />);
    await user.click(screen.getByRole('radio', { name: 'closed' }));
    await user.click(screen.getByTestId('upstream-filter-mine'));
    await user.click(screen.getByRole('tab', { name: 'Issues' }));
    await user.click(screen.getByRole('radio', { name: 'all' }));
    unmount();

    render(<UpstreamPane directory="/other" remoteId="other-box" upstreams={upstreams} />);
    expect(screen.getByRole('tab', { name: 'Issues' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('radio', { name: 'all' })).toBeChecked();
    const issueMine = screen.getByRole('checkbox', { name: 'Mine' });
    expect(issueMine).not.toBeChecked();
    fireEvent.focus(issueMine);
    expect(await screen.findByRole('tooltip')).toHaveTextContent('Show issues I authored or am assigned to');
    await user.click(screen.getByRole('tab', { name: 'PRs' }));
    expect(screen.getByRole('radio', { name: 'closed' })).toBeChecked();
    const prMine = screen.getByRole('checkbox', { name: 'Mine' });
    expect(prMine).toBeChecked();
    fireEvent.focus(prMine);
    expect(await screen.findByRole('tooltip')).toHaveTextContent('Show PRs I authored, am assigned to, or was asked to review');
  });

  it('hides unsupported-project controls without forgetting preferences', async () => {
    const user = userEvent.setup();
    const { rerender } = render(<UpstreamPane directory="/repo" remoteId="box" upstreams={upstreams} />);
    await user.click(screen.getByRole('tab', { name: 'Issues' }));
    await user.click(screen.getByRole('radio', { name: 'closed' }));

    rerender(<UpstreamPane directory="/unsupported" remoteId="box" upstreams={[]} />);
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
    expect(screen.queryByRole('toolbar')).not.toBeInTheDocument();
    rerender(<UpstreamPane directory="/repo" remoteId="box" upstreams={upstreams} />);
    expect(screen.getByRole('tab', { name: 'Issues' })).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('radio', { name: 'closed' })).toBeChecked();
  });

  it.each([
    { page: 1, hasMore: true, previousDisabled: true, calls: [2] },
    { page: 2, hasMore: true, previousDisabled: false, calls: [1, 3] },
    { page: 3, hasMore: false, previousDisabled: false, calls: [2] },
  ])('keeps one-based callbacks for page $page with hasMore=$hasMore', ({ page, hasMore, previousDisabled, calls }) => {
    upstreamListMock.page = page;
    upstreamListMock.hasMore = hasMore;
    render(<UpstreamPane directory="/repo" remoteId="box" upstreams={[upstreams[0]]} />);
    expect(screen.getByRole('group', { name: 'Pagination' })).toHaveTextContent(`page ${page}`);
    const previous = screen.getByRole('button', { name: '‹ Prev' });
    const next = screen.getByRole('button', { name: 'Next ›' });
    expect(previous).toHaveAttribute('data-testid', 'upstream-page-prev');
    expect(next).toHaveAttribute('data-testid', 'upstream-page-next');
    expect(previous).toHaveProperty('disabled', previousDisabled);
    expect(next).toHaveProperty('disabled', !hasMore);
    fireEvent.click(previous);
    fireEvent.click(next);
    expect(upstreamListMock.setPage.mock.calls).toEqual(calls.map((value) => [value]));
  });

  it('retries unauthenticated forge identities after a tab remount', async () => {
    vi.mocked(upstreamApi.fetchForgeUser).mockResolvedValue(null);
    render(<UpstreamPane directory="/repo" remoteId="box" upstreams={upstreams} />);
    fireEvent.click(screen.getByTestId('upstream-filter-mine'));
    await waitFor(() => expect(upstreamApi.fetchForgeUser).toHaveBeenCalledTimes(2));

    await userEvent.click(screen.getByRole('tab', { name: 'Issues' }));
    fireEvent.click(screen.getByTestId('upstream-filter-mine'));
    await waitFor(() => expect(upstreamApi.fetchForgeUser).toHaveBeenCalledTimes(4));
  });

  it('resets row launch state when the project changes', async () => {
    upstreamListMock.items = [{
      number: 42, title: 'Patch', body: '', author: 'alice', status: 'open', updatedAt: '',
      labels: [], assignees: [], requestedReviewers: [], branch: 'patch', url: 'https://example/pr/42',
      host: 'github.com', repo: 'a/repo', crossFork: false,
    }];
    const oneUpstream = [upstreams[0]];
    const { rerender } = render(<UpstreamPane directory="/old" remoteId="box" upstreams={oneUpstream} />);
    fireEvent.click(screen.getByRole('button', { expanded: false }));
    await userEvent.click(screen.getByTestId('launch-menu-toggle'));
    expect(screen.getByRole('menu')).toBeInTheDocument();

    rerender(<UpstreamPane directory="/new" remoteId="box" upstreams={oneUpstream} />);
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
  });

});
