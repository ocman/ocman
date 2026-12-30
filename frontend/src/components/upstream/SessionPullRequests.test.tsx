// @vitest-environment jsdom
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { QueryClientProvider } from '@tanstack/react-query';
import userEvent from '@testing-library/user-event';
import { renderWithQuery as render } from '../../test/renderWithQuery';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ConfirmContext } from '../../lib/useConfirm';
import { prWorkflowApi, type PRLink } from '../../lib/prWorkflowApi';
import { SessionPullRequests } from './SessionPullRequests';
import { __handlePRMetadataForTests, __handleSessionChangedForTests } from '../../lib/useGlobalEvents';
import { usePRChecks } from '../../lib/usePRChecks';
import { beginForgeStatusRead, publishForgeStatus } from '../../lib/forgeItemStatus';
import { queryClient } from '../../lib/queryClient';
import type { PreviewResult } from '../../lib/previews';
import { InlinePreviewStatus } from '../InlinePreviewStatus';
import { ProviderPreview } from '../ProviderLinkPreview';
import { PRRow } from './PRRow';

vi.mock('../../lib/prWorkflowApi', async (original) => ({ ...await original<typeof import('../../lib/prWorkflowApi')>(), prWorkflowApi: { links: vi.fn(), metadata: vi.fn(), change: vi.fn(), feedback: vi.fn() } }));
vi.mock('../../lib/usePRChecks', async (original) => ({ ...await original<typeof import('../../lib/usePRChecks')>(), usePRChecks: vi.fn() }));
const confirm = vi.fn();
const upstream = { remote: 'origin', host: 'github.com', type: 'github' as const, repo: 'team/repo' };
const link: PRLink = { platform: 'r-box:opencode', sessionId: 's1', remoteId: 'box', directory: '/repo', remote: upstream, number: 42, watching: false, pr: { number: 42, title: 'Improve authentication', body: '', author: 'dries', status: 'open', url: 'https://github.com/team/repo/pull/42', branch: 'feature', updatedAt: '', host: 'github.com', repo: 'team/repo', labels: [], assignees: [], requestedReviewers: [], crossFork: false } };
function mount() { return render(<MemoryRouter><ConfirmContext.Provider value={confirm}><SessionPullRequests sessionId="s1" platform="r-box:opencode" /></ConfirmContext.Provider></MemoryRouter>); }
function refreshView(refreshVersion: number, onLinksLoaded?: (links: PRLink[]) => void) { return <MemoryRouter><ConfirmContext.Provider value={confirm}><SessionPullRequests sessionId="s1" platform={link.platform} refreshVersion={refreshVersion} onLinksLoaded={onLinksLoaded} /></ConfirmContext.Provider></MemoryRouter>; }
beforeEach(() => { vi.resetAllMocks(); vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [link] }); vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [link] }); vi.mocked(prWorkflowApi.change).mockResolvedValue(link); vi.mocked(prWorkflowApi.feedback).mockResolvedValue({ prompt: 'Investigate the failed tests. Do not merge.' }); confirm.mockResolvedValue(true); });

describe('SessionPullRequests', () => {
  beforeEach(() => { vi.mocked(usePRChecks).mockReturnValue({ state: 'unknown', checks: [], loaded: true, loading: false, error: false }); });
  it('shows the GitHub logo and repository path with a tooltip over the whole label', async () => {
    const user = userEvent.setup();
    const merged = { ...link, pr: { ...link.pr, status: 'merged' as const } };
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [merged] });
    vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [merged] });
    mount();
    const group = await screen.findByRole('region', { name: 'Merged PRs' });
    const label = within(group).getByText('team/repo');
    expect(within(label).getByRole('img', { name: 'github.com' })).toHaveClass('bi-github');
    expect(label.textContent?.trim()).toBe('team/repo');
    await user.tab();
    expect(within(group).getByRole('link')).toHaveFocus();
    await user.tab();
    expect(label).toHaveFocus();
    expect(await screen.findByRole('tooltip')).toHaveTextContent('github.com/team/repo');
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();
    await user.hover(label);
    expect(await screen.findByRole('tooltip')).toHaveTextContent('github.com/team/repo');
  });
  it('shows the full remote when a forge logo is unavailable', async () => {
    const forgejo = { ...link, remote: { ...upstream, host: 'git.example.com', type: 'forgejo' as const } };
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [forgejo] });
    vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [forgejo] });
    mount();
    const label = await screen.findByText('git.example.com/team/repo');
    expect(label).toHaveAttribute('title', 'git.example.com/team/repo');
    expect(within(label).queryByRole('img')).not.toBeInTheDocument();
  });
  it('distinguishes an unsynced snapshot from an empty list and recovers on invalidation', async () => {
    vi.mocked(prWorkflowApi.links).mockResolvedValueOnce({ pullRequests: [], snapshotStatus: 'pending' });
    mount();
    expect(await screen.findByText('Syncing linked pull requests…')).toBeVisible();
    expect(prWorkflowApi.metadata).not.toHaveBeenCalled();
    await act(async () => __handleSessionChangedForTests(JSON.stringify({ sessionID: 's1', platform: link.platform })));
    expect(await screen.findByRole('link', { name: '#42 Improve authentication' })).toBeVisible();
    expect(screen.queryByText('Syncing linked pull requests…')).not.toBeInTheDocument();
  });
  it('corrects a stale pane when the background refresh completes, with no popup open', async () => {
    const stale: PRLink = { ...link, stale: true };
    const fresh: PRLink = { ...link, pr: { ...link.pr, status: 'merged' } };
    vi.mocked(prWorkflowApi.metadata).mockResolvedValueOnce({ pullRequests: [stale] }).mockResolvedValue({ pullRequests: [fresh] });
    mount();
    expect(await screen.findByRole('img', { name: 'PR status: Open, Last known' })).toBeVisible();
    await act(async () => __handlePRMetadataForTests());
    expect(await screen.findByRole('img', { name: 'PR status: Merged' })).toBeVisible();
    expect(prWorkflowApi.metadata).toHaveBeenCalledTimes(2);
  });
  it('keeps prior links read-only while a reconnecting owner syncs', async () => {
    mount();
    const changed = () => __handleSessionChangedForTests(JSON.stringify({ sessionID: 's1', platform: link.platform }));
    await screen.findByRole('button', { name: 'Unlink' });
    vi.mocked(prWorkflowApi.links).mockResolvedValueOnce({ pullRequests: [], snapshotStatus: 'pending' });
    await act(async () => changed());
    expect(screen.getByText('Showing last known linked pull requests.')).toBeVisible();
    expect(screen.getByRole('link', { name: '#42 Improve authentication' })).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Unlink' })).not.toBeInTheDocument();
    await act(async () => changed());
    expect(screen.getByRole('button', { name: 'Unlink' })).toBeEnabled();
  });
  it('marks saved links read-only if automatic metadata finds a non-ready snapshot', async () => {
    vi.mocked(prWorkflowApi.metadata).mockResolvedValueOnce({ pullRequests: [], snapshotStatus: 'pending' });
    mount();
    expect(await screen.findByText('Showing last known linked pull requests.')).toBeVisible();
    expect(screen.getByRole('img', { name: 'PR status: Open, Last known' })).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Unlink' })).not.toBeInTheDocument();
  });
  it.each(['open', 'merged'] as const)('shows a saved %s link without status while metadata is pending', async status => {
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [{ ...link, pr: { ...link.pr, status } }] });
    let finish!: (result: { pullRequests: PRLink[] }) => void;
    vi.mocked(prWorkflowApi.metadata).mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    mount();
    expect(await screen.findByRole('link', { name: '#42 Improve authentication' })).toBeVisible();
    expect(prWorkflowApi.metadata).toHaveBeenCalled();
    expect(screen.queryByRole('img', { name: /PR status:/ })).toBeNull();
    await act(async () => finish({ pullRequests: [{ ...link, pr: { ...link.pr, status: 'merged' } }] }));
    expect(screen.getByRole('img', { name: 'PR status: Merged' })).toBeVisible();
  });
  it('keeps controls pending when a popover refreshes status before linked metadata arrives', async () => {
    let finish!: (result: { pullRequests: PRLink[] }) => void;
    vi.mocked(prWorkflowApi.metadata).mockReturnValue(new Promise(resolve => { finish = resolve; }));
    const { client } = mount();
    expect(await screen.findByRole('link', { name: '#42 Improve authentication' })).toBeVisible();
    await waitFor(() => expect(prWorkflowApi.metadata).toHaveBeenCalled());
    await act(async () => publishForgeStatus(client, 'pr', link.remoteId, {
      ...link.pr, number: link.number, status: 'merged', updatedAt: '2026-02-01',
    }, beginForgeStatusRead()));
    expect(screen.queryByRole('img', { name: /PR status:/ })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Fix' })).not.toBeInTheDocument();
    await act(async () => finish({ pullRequests: [{ ...link, pr: { ...link.pr, status: 'merged', updatedAt: '2026-02-01' } }] }));
    expect(screen.getByRole('img', { name: 'PR status: Merged' })).toBeVisible();
  });
  it.each(['unavailable', 'rejected'])('marks a saved merge as last known after an %s lookup', async failure => {
    const merged = { ...link, pr: { ...link.pr, status: 'merged' as const } };
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [merged] });
    if (failure === 'unavailable') vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [{ ...merged, metadataUnavailable: true }] });
    else vi.mocked(prWorkflowApi.metadata).mockRejectedValue(new Error('offline'));
    mount();
    expect(await screen.findByRole('img', { name: 'PR status: Merged, Last known' })).toBeVisible();
  });
  it('renders the opening snapshot while a manual refresh is pending', async () => {
    let finishSaved!: (result: { pullRequests: PRLink[] }) => void;
    let finishRefresh!: (result: { pullRequests: PRLink[] }) => void;
    vi.mocked(prWorkflowApi.links).mockImplementation((_id, _platform, refresh) => new Promise((resolve) => {
      if (refresh) finishRefresh = resolve;
      else finishSaved = resolve;
    }));
    const { rerender } = render(refreshView(0));
    rerender(refreshView(1));
    await act(async () => finishSaved({ pullRequests: [link] }));
    expect(screen.getByRole('link', { name: '#42 Improve authentication' })).toBeVisible();
    expect(screen.queryByRole('img', { name: /PR status:/ })).toBeNull();
    await act(async () => finishRefresh({ pullRequests: [{ ...link, pr: { ...link.pr, status: 'merged' } }] }));
    expect(screen.getByRole('img', { name: 'PR status: Merged' })).toBeVisible();
  });
  it('applies manual refresh even when a session event requests a reload', async () => {
    let finishRefresh!: (result: { pullRequests: PRLink[] }) => void;
    vi.mocked(prWorkflowApi.links).mockImplementation((_id, _platform, refresh) => refresh
      ? new Promise((resolve) => { finishRefresh = resolve; }) : Promise.resolve({ pullRequests: [link] }));
    const { rerender } = render(refreshView(0));
    await screen.findByRole('link', { name: '#42 Improve authentication' });
    rerender(refreshView(1));
    vi.mocked(prWorkflowApi.links).mockImplementation((_id, _platform) => Promise.resolve({ pullRequests: [{ ...link, watching: true }] }));
    await act(async () => __handleSessionChangedForTests(JSON.stringify({ sessionID: 's1', platform: link.platform })));
    await act(async () => finishRefresh({ pullRequests: [{ ...link, pr: { ...link.pr, status: 'merged' } }] }));
    expect(within(screen.getByRole('region', { name: 'Merged PRs' })).getByRole('button', { name: 'Stop watching' })).toBeVisible();
  });
  it('does not restore an unlinked PR when an older metadata request finishes', async () => {
    let finish!: (result: { pullRequests: PRLink[] }) => void;
    vi.mocked(prWorkflowApi.metadata).mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    mount();
    const unlink = await screen.findByRole('button', { name: 'Unlink' });
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [] });
    fireEvent.click(unlink);
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Linked pull requests' })).not.toBeInTheDocument());
    await act(async () => finish({ pullRequests: [link] }));
    expect(screen.queryByRole('link', { name: '#42 Improve authentication' })).not.toBeInTheDocument();
  });

  describe('independent PR actions', () => {
    const second: PRLink = { ...link, number: 43, pr: { ...link.pr, number: 43, title: 'Second' } };
    const row = (name: RegExp) => within(screen.getByRole('link', { name }).closest('article')!);
    const unlinkButton = (name: RegExp) => row(name).getByRole('button', { name: 'Unlink' });
    function deferredChanges() {
      const pending = new Map<number, { resolve: () => void; reject: (err: Error) => void }>();
      vi.mocked(prWorkflowApi.change).mockImplementation((_id, _platform, { number }) => new Promise((resolve, reject) => {
        pending.set(number, { resolve: () => resolve(undefined), reject });
      }));
      return pending;
    }
    beforeEach(() => {
      vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [link, second] });
      vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [link, second] });
    });
    it('unlinks two PRs back to back without waiting for a reload', async () => {
      const changed = vi.fn();
      render(refreshView(0, changed));
      await screen.findByRole('link', { name: /#43/ });
      const pending = deferredChanges();
      vi.mocked(prWorkflowApi.links).mockReturnValue(new Promise(() => {}));
      fireEvent.click(unlinkButton(/#42/));
      expect(unlinkButton(/#42/)).toBeDisabled();
      expect(unlinkButton(/#43/)).toBeEnabled();
      fireEvent.click(unlinkButton(/#43/));
      expect([...pending.keys()]).toEqual([42, 43]);
      await act(async () => pending.get(42)!.resolve());
      expect(screen.queryByRole('link', { name: /#42/ })).not.toBeInTheDocument();
      expect(changed).toHaveBeenLastCalledWith([second]);
      await act(async () => pending.get(43)!.resolve());
      expect(screen.queryByRole('link', { name: /#43/ })).not.toBeInTheDocument();
      expect(changed).toHaveBeenLastCalledWith([]);
    });
    it('ignores a reload that started before the unlink finished', async () => {
      mount();
      await screen.findByRole('link', { name: /#43/ });
      const pending = deferredChanges();
      let finishStale!: (result: { pullRequests: PRLink[] }) => void;
      vi.mocked(prWorkflowApi.links)
        .mockImplementationOnce(() => new Promise((resolve) => { finishStale = resolve; }))
        .mockReturnValue(new Promise(() => {}));
      fireEvent.click(unlinkButton(/#42/));
      act(() => __handleSessionChangedForTests(JSON.stringify({ sessionID: 's1', platform: link.platform })));
      await act(async () => pending.get(42)!.resolve());
      await act(async () => finishStale({ pullRequests: [{ ...link, watching: true }, second] }));
      expect(screen.queryByRole('link', { name: /#42/ })).not.toBeInTheDocument();
      expect(unlinkButton(/#43/)).toBeEnabled();
    });
    it('keeps a failed unlink and its error while another PR is unlinked', async () => {
      mount();
      await screen.findByRole('link', { name: /#43/ });
      const pending = deferredChanges();
      fireEvent.click(unlinkButton(/#42/));
      fireEvent.click(unlinkButton(/#43/));
      await act(async () => pending.get(42)!.reject(new Error('owner disconnected')));
      vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [link] });
      await act(async () => pending.get(43)!.resolve());
      expect(screen.queryByRole('link', { name: /#43/ })).not.toBeInTheDocument();
      expect(unlinkButton(/#42/)).toBeEnabled();
      expect(screen.getByRole('alert')).toHaveTextContent('PR #42: owner disconnected');
      fireEvent.click(screen.getByRole('button', { name: 'Retry links' }));
      await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument());
    });
    it('prepares one feedback task at a time', async () => {
      const user = userEvent.setup();
      vi.mocked(prWorkflowApi.feedback).mockReturnValue(new Promise(() => {}));
      mount();
      await waitFor(() => expect(screen.getAllByRole('button', { name: 'Fix' })).toHaveLength(2));
      await user.click(row(/#42/).getByRole('button', { name: 'Fix' }));
      await user.click(screen.getByRole('menuitem', { name: 'Address feedback' }));
      expect(row(/#43/).getByRole('button', { name: 'Fix' })).toBeDisabled();
      expect(unlinkButton(/#43/)).toBeEnabled();
    });
  });

  it('keeps a live merged PR merged when another saved link changes', async () => {
    const second = { ...link, number: 43, pr: { ...link.pr, number: 43 } };
    const merged = { ...link, pr: { ...link.pr, status: 'merged' as const } };
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [link, second] });
    vi.mocked(prWorkflowApi.metadata).mockResolvedValueOnce({ pullRequests: [merged, second] });
    vi.mocked(prWorkflowApi.metadata).mockReturnValue(new Promise(() => {}));
    mount();
    await screen.findByRole('img', { name: 'PR status: Merged' });
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [link, { ...second, watching: true }] });
    await act(async () => __handleSessionChangedForTests(JSON.stringify({ sessionID: 's1', platform: link.platform })));
    expect(screen.getByRole('button', { name: 'Stop watching' })).toBeVisible();
    expect(screen.getByRole('img', { name: 'PR status: Merged' })).toBeVisible();
  });
  it('reloads saved membership on Refresh without a session event', async () => {
    const changed = vi.fn();
    const { rerender } = render(refreshView(0, changed));
    await screen.findByRole('link', { name: '#42 Improve authentication' });
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [] });
    rerender(refreshView(1, changed));
    await waitFor(() => expect(changed).toHaveBeenLastCalledWith([]));
    expect(screen.queryByRole('link', { name: '#42 Improve authentication' })).not.toBeInTheDocument();
  });

  it('replays an unlink that finishes during the manual saved read', async () => {
    const changed = vi.fn();
    let finishSaved!: (result: { pullRequests: PRLink[] }) => void;
    const { rerender } = render(refreshView(0, changed));
    const unlink = await screen.findByRole('button', { name: 'Unlink' });
    vi.mocked(prWorkflowApi.links)
      .mockResolvedValueOnce({ pullRequests: [link] })
      .mockImplementationOnce(() => new Promise((resolve) => { finishSaved = resolve; }))
      .mockResolvedValue({ pullRequests: [] });
    rerender(refreshView(1, changed));
    await waitFor(() => expect(finishSaved).toBeTypeOf('function'));
    fireEvent.click(unlink);
    await act(async () => {});
    expect(prWorkflowApi.change).toHaveBeenCalledWith('s1', link.platform, expect.objectContaining({ action: 'unlink' }));
    await act(async () => finishSaved({ pullRequests: [link] }));
    expect(screen.queryByRole('button', { name: 'Unlink' })).not.toBeInTheDocument();
    expect(changed).toHaveBeenLastCalledWith([]);
  });

  it('recovers a failed opening snapshot on Refresh', async () => {
    vi.mocked(prWorkflowApi.links).mockRejectedValueOnce(new Error('snapshot unavailable'));
    const { rerender } = render(refreshView(0));
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not load linked PRs');
    rerender(refreshView(1));
    expect(await screen.findByRole('link', { name: '#42 Improve authentication' })).toBeVisible();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  function greenPR() {
    vi.mocked(usePRChecks).mockReturnValue({ state: 'success', checks: [], loaded: true, loading: false, error: false });
    const ready = { ...link, pr: { ...link.pr, mergeable: true, headSha: 'abc' } };
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [ready] });
    vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [ready] });
    return ready;
  }
  it('confirms merging with the forge default and refreshes the linked status', async () => {
    const ready = greenPR();
    mount();
    const merge = await screen.findByRole('button', { name: 'Merge' });
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [{ ...ready, pr: { ...ready.pr, status: 'merged' } }] });
    fireEvent.click(merge);
    await waitFor(() => expect(prWorkflowApi.change).toHaveBeenCalledWith('s1', link.platform, { action: 'merge', number: 42, host: 'github.com', repo: 'team/repo', headSha: 'abc' }));
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({ title: 'Merge PR #42?', confirmLabel: 'Merge PR', description: expect.stringContaining("forge's default merge method") }));
    expect(await screen.findByRole('img', { name: 'PR status: Merged' })).toBeVisible();
    expect(prWorkflowApi.links).toHaveBeenCalledWith('s1', link.platform, true);
    expect(screen.queryByRole('button', { name: 'Merge' })).not.toBeInTheDocument();
  });
  it.each([true, false])('updates link previews and project rows only after a successful merge (success: %s)', async success => {
    const ready = greenPR();
    vi.stubGlobal('fetch', vi.fn(() => new Promise(() => {})));
    if (success) vi.mocked(prWorkflowApi.change).mockResolvedValue({ ...ready, pr: { ...ready.pr, status: 'merged' } });
    else vi.mocked(prWorkflowApi.change).mockRejectedValue(new Error('Forge refused the merge.'));
    const preview = (number: number): PreviewResult => ({ provider: 'github', kind: 'pr', id: `Team/Repo#${number}`,
      url: `https://github.com/Team/Repo/pull/${number}`, title: 'Linked', state: 'ok', status: 'Open' });
    const views = (number: number) => <section aria-label={`Views ${number}`}>
      <InlinePreviewStatus preview={preview(number)} />
      <ProviderPreview preview={preview(number)} providers={[]} />
      <PRRow pr={{ ...ready.pr, number }} directory="/repo" remoteId="local" remote="origin" />
    </section>;
    try {
      render(<QueryClientProvider client={queryClient}><MemoryRouter><ConfirmContext.Provider value={confirm}>
        <SessionPullRequests sessionId="s1" platform={link.platform} />{views(42)}{views(43)}
      </ConfirmContext.Provider></MemoryRouter></QueryClientProvider>);
      const statuses = (number: number, name: RegExp) => within(screen.getByRole('region', { name: `Views ${number}` })).queryAllByRole('img', { name });
      expect(statuses(42, /PR status: Open/)).toHaveLength(3);
      fireEvent.click(await screen.findByRole('button', { name: 'Merge' }));
      if (success) await waitFor(() => expect(statuses(42, /PR status: Merged/)).toHaveLength(3));
      else {
        await screen.findByText(/Forge refused the merge/);
        expect(statuses(42, /PR status: Open/)).toHaveLength(3);
      }
      expect(statuses(43, /PR status: Open/)).toHaveLength(3);
    } finally {
      queryClient.clear();
      vi.unstubAllGlobals();
    }
  });
  it.each(['mutation', 'snapshot'])('retains the merge from the %s if refresh fails', async source => {
    const ready = greenPR();
    const merged = { ...ready, pr: { ...ready.pr, status: 'merged' as const } };
    mount();
    const button = await screen.findByRole('button', { name: 'Merge' });
    vi.mocked(prWorkflowApi.change).mockResolvedValue(source === 'mutation' ? merged : undefined);
    vi.mocked(prWorkflowApi.links).mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({ pullRequests: [source === 'snapshot' ? merged : ready] });
    fireEvent.click(button);
    await screen.findByRole('alert');
    expect(await screen.findByRole('img', { name: /PR status: Merged/ })).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Merge' })).toBeNull();
  });
  it('does not merge when confirmation is cancelled', async () => {
    greenPR(); confirm.mockResolvedValue(false); mount();
    fireEvent.click(await screen.findByRole('button', { name: 'Merge' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Merge' })).toBeEnabled());
    expect(prWorkflowApi.change).not.toHaveBeenCalled();
  });
  it('aligns linked PR statuses below the repository and moves closed PRs to the bottom', async () => {
    const links = (['merged', 'closed', 'open', 'draft'] as const).map((status, index) => {
      const number = 42 + index;
      return { ...link, number, pr: { ...link.pr, number, status, url: `https://github.com/team/repo/pull/${number}` } };
    });
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: links });
    vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: links });
    mount();
    await screen.findByRole('img', { name: /^PR status: Closed/ });
    const cards = screen.getAllByRole('article');
    expect(cards.map((card) => within(card).getByRole('link').textContent?.split(' ')[0])).toEqual(['#44', '#45', '#42', '#43']);
    for (const [index, status] of ['Open', 'Draft', 'Merged', 'Closed'].entries()) {
      const card = within(cards[index]);
      const badge = card.getByRole('img', { name: new RegExp(`^PR status: ${status}(,|$)`) });
      const repoRow = card.getByText('team/repo').closest('.oc-session-pr-repo');
      expect(repoRow?.nextElementSibling).toBe(badge.closest('.oc-session-pr-statuses'));
    }
    const closedCard = within(cards[3]);
    expect(closedCard.getByRole('button', { name: 'Unlink' })).toBeVisible();
    expect(closedCard.queryByRole('button', { name: 'Watch PR' })).not.toBeInTheDocument();
    expect(closedCard.queryByRole('button', { name: 'Fix' })).not.toBeInTheDocument();
  });
  it('shows compact merged cards below open PRs and allows unlinking them', async () => {
    const merged = { ...link, pr: { ...link.pr, status: 'merged' as const } };
    const links = [merged, { ...link, number: 43, pr: { ...link.pr, number: 43 } }, { ...merged, number: 44, pr: { ...merged.pr, number: 44 } }];
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: links });
    vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: links });
    mount();
    const mergedGroup = await screen.findByRole('region', { name: 'Merged PRs' });
    expect(screen.getAllByRole('link').map((item) => item.textContent?.split(' ')[0])).toEqual(['#43', '#42', '#44']);
    expect(within(mergedGroup).getAllByRole('img', { name: 'PR status: Merged' })).toHaveLength(2);
    expect(within(mergedGroup).queryByRole('button', { name: 'Fix' })).not.toBeInTheDocument();
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [] });
    fireEvent.click(within(mergedGroup).getAllByRole('button', { name: 'Unlink' })[0]);
    await waitFor(() => expect(prWorkflowApi.change).toHaveBeenCalledWith('s1', 'r-box:opencode', { action: 'unlink', number: 42, host: 'github.com', repo: 'team/repo' }));
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Linked pull requests' })).not.toBeInTheDocument());
  });
  it('refreshes watch starts and stops from owner-qualified live events', async () => {
    mount();
    await screen.findByRole('button', { name: 'Watch PR' });
    vi.mocked(prWorkflowApi.links).mockClear();
    await act(async () => {
      __handleSessionChangedForTests(JSON.stringify({ sessionID: 's1', platform: 'opencode' }));
      __handleSessionChangedForTests(JSON.stringify({ sessionID: 'other', platform: link.platform }));
    });
    expect(prWorkflowApi.links).not.toHaveBeenCalled();
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [{ ...link, watching: true }] });
    act(() => __handleSessionChangedForTests(JSON.stringify({ sessionID: 's1', platform: link.platform })));
    await screen.findByRole('button', { name: 'Stop watching' });
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [link] });
    act(() => __handleSessionChangedForTests(JSON.stringify({ sessionID: 's1', platform: link.platform })));
    await screen.findByRole('button', { name: 'Watch PR' });
  });
  it('loads owner-qualified links and confirms a watch', async () => {
    mount(); fireEvent.click(await screen.findByRole('button', { name: 'Watch PR' }));
    await waitFor(() => expect(prWorkflowApi.change).toHaveBeenCalledWith('s1', 'r-box:opencode', { action: 'watch', number: 42, host: 'github.com', repo: 'team/repo' })); expect(confirm).toHaveBeenCalled();
    confirm.mockResolvedValue(false); vi.mocked(prWorkflowApi.change).mockClear(); await waitFor(() => expect(screen.getByRole('button', { name: 'Watch PR' })).toBeEnabled()); fireEvent.click(screen.getByRole('button', { name: 'Watch PR' })); await act(async () => {}); expect(prWorkflowApi.change).not.toHaveBeenCalled();
  });
  it('stops and unlinks without starting new agent work', async () => {
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [{ ...link, watching: true, lastError: 'Retrying with backoff.' }] });
    mount();
    const stop = await screen.findByRole('button', { name: 'Stop watching' });
    expect(stop.querySelector('i')).toHaveClass('bi-sign-stop');
    expect(stop).toHaveTextContent('');
    expect(screen.getByRole('button', { name: 'Unlink' }).querySelector('i')).toHaveClass('bi-x-lg');
    expect(stop.closest('.oc-session-pr-repo')).toHaveTextContent('team/repo');
    fireEvent.click(stop); await waitFor(() => expect(prWorkflowApi.change).toHaveBeenCalledWith('s1', 'r-box:opencode', expect.objectContaining({ action: 'unwatch' })));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Unlink' })).toBeEnabled()); fireEvent.click(screen.getByRole('button', { name: 'Unlink' })); await waitFor(() => expect(prWorkflowApi.change).toHaveBeenCalledWith('s1', 'r-box:opencode', expect.objectContaining({ action: 'unlink' }))); expect(screen.getByText('Retrying with backoff.')).toBeInTheDocument();
  });
  it.each([['Address feedback', 'feedback'], ['Fix failing checks', 'checks'], ['Resolve conflicts', 'conflicts']])('prepares %s as an editable task without sending', async (label, action) => {
    const user = userEvent.setup();
    mount();
    const fix = await screen.findByRole('button', { name: 'Fix' });
    expect(fix).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText(label)).not.toBeInTheDocument();
    await user.click(fix);
    expect(screen.getAllByRole('menuitem')).toHaveLength(3);
    await user.click(screen.getByRole('menuitem', { name: label }));
    expect(await screen.findByRole('dialog', { name: 'Review feedback task' })).toBeInTheDocument(); expect(prWorkflowApi.feedback).toHaveBeenCalledWith('s1', 'r-box:opencode', link, action); expect(prWorkflowApi.change).not.toHaveBeenCalled();
    fireEvent.change(screen.getByLabelText('PR feedback task'), { target: { value: 'Edited task' } }); expect(screen.getByLabelText('PR feedback task')).toHaveValue('Edited task'); fireEvent.click(screen.getByRole('button', { name: /^Close$/ })); expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });
  it('shows read and mutation failures with retry', async () => {
    vi.mocked(prWorkflowApi.links).mockRejectedValueOnce(new Error('offline')).mockResolvedValue({ pullRequests: [link] }); mount(); expect(await screen.findByRole('alert')).toHaveTextContent('Could not load'); fireEvent.click(screen.getByRole('button', { name: 'Retry links' })); await screen.findByRole('button', { name: 'Watch PR' });
    vi.mocked(prWorkflowApi.change).mockRejectedValue(new Error('owner disconnected')); fireEvent.click(screen.getByRole('button', { name: 'Unlink' })); expect(await screen.findByRole('alert')).toHaveTextContent('owner disconnected');
  });
  it('refreshes visible watch status without polling hidden documents', async () => {
    vi.useFakeTimers();
    const visible = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden');
    try {
      mount(); await act(async () => {});
      vi.mocked(prWorkflowApi.links).mockClear();
      await act(() => vi.advanceTimersByTimeAsync(60_000)); expect(prWorkflowApi.links).not.toHaveBeenCalled();
      visible.mockReturnValue('visible');
      await act(() => vi.advanceTimersByTimeAsync(60_000)); expect(prWorkflowApi.links).toHaveBeenCalledTimes(1);
    } finally { visible.mockRestore(); vi.useRealTimers(); }
  });
  it('uses cached reads on mount and only forces a refresh on request', async () => {
    const view = (refreshVersion: number) => <MemoryRouter><ConfirmContext.Provider value={confirm}><SessionPullRequests sessionId="s1" platform="r-box:opencode" refreshVersion={refreshVersion} /></ConfirmContext.Provider></MemoryRouter>;
    const { rerender } = render(view(0)); await screen.findByRole('button', { name: 'Watch PR' });
    expect(screen.queryByText('Linked to this session')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Refresh links' })).not.toBeInTheDocument();
    expect(prWorkflowApi.links).toHaveBeenCalledWith('s1', 'r-box:opencode', false);
    vi.mocked(prWorkflowApi.links).mockClear();
    vi.mocked(prWorkflowApi.links).mockResolvedValue({ pullRequests: [{ ...link, pr: { ...link.pr, title: 'Updated PR title' } }] });
    rerender(view(1));
    await waitFor(() => expect(prWorkflowApi.links).toHaveBeenCalledWith('s1', 'r-box:opencode', true));
    expect(await screen.findByRole('link', { name: '#42 Updated PR title' })).toBeInTheDocument();
    vi.mocked(prWorkflowApi.links).mockRejectedValueOnce(new Error('offline'));
    rerender(view(2));
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not refresh linked PRs.');
    expect(screen.getByRole('link', { name: '#42 Updated PR title' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Retry links' }));
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument());
  });
});
