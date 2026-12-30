// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { cachePRChecks, clearPRChecksCache, prChecksCacheKey } from '../lib/prChecksCache';
import { prWorkflowApi } from '../lib/prWorkflowApi';
import { pullRequestLink, pullRequestStatus, pullRequestsApi, type PullRequestRow, type PullRequestsResponse } from '../lib/pullRequestsApi';
import { queryClient } from '../lib/queryClient';
import { PullRequests } from './PullRequests';

const mocks = vi.hoisted(() => ({ localAccess: true, confirm: vi.fn(), updated: [] as (() => void)[] }));
vi.mock('../lib/headerContext', () => ({ usePageTitle: vi.fn() }));
vi.mock('../lib/useCapabilities', async (original) => ({ ...(await original<typeof import('../lib/useCapabilities')>()), useLocalAccess: () => mocks.localAccess, useMultiHost: () => false }));
vi.mock('../lib/useConfirm', () => ({ useConfirm: () => mocks.confirm }));
vi.mock('../lib/useGlobalEvents', async (original) => ({ ...(await original<typeof import('../lib/useGlobalEvents')>()), onPRMetadataUpdated: (cb: () => void) => { mocks.updated.push(cb); return () => undefined; } }));

const session = (sessionId: string, over = {}) => ({ platform: 'opencode', sessionId, title: `Work ${sessionId}`, directory: '/code/viewer', remoteId: 'local', watching: false, reachable: true, ...over });
const passed = { state: 'success' as const, failing: 0, total: 3, done: 3 };
function pr(number: number, over: Partial<PullRequestRow> = {}, meta = {}): PullRequestRow {
  return {
    remote: { remote: 'origin', host: 'github.com', type: 'github', repo: 'acme/viewer' }, number, checks: passed, sessions: [session(`s${number}`)], nextStep: 'ready', ...over,
    pr: { number, title: `Change ${number}`, status: 'open', author: 'me', url: `https://github.com/acme/viewer/pull/${number}`, createdAt: '', updatedAt: new Date().toISOString(), labels: null, mergeable: true, headSha: 'abc', branch: `branch-${number}`, ...meta } as unknown as PullRequestRow['pr'],
  };
}
const failing = { state: 'failure' as const, failing: 1, total: 3, done: 3 };
const reply = (pullRequests: PullRequestRow[], over: Partial<PullRequestsResponse> = {}): PullRequestsResponse => ({ pullRequests, unavailableMachines: [], refreshing: false, ...over });

function Location() { const l = useLocation(); return <output data-testid="location">{l.pathname}{l.search}</output>; }
function show(entry = '/pull-requests') {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><MemoryRouter initialEntries={[entry]}><Location /><PullRequests /></MemoryRouter></QueryClientProvider>);
  return client;
}
const list = vi.spyOn(pullRequestsApi, 'list');
const change = vi.spyOn(prWorkflowApi, 'change');
const unlink = vi.spyOn(pullRequestsApi, 'unlink');

beforeEach(() => { vi.clearAllMocks(); mocks.updated.length = 0; mocks.localAccess = true; mocks.confirm.mockResolvedValue(true); });

describe('PullRequests', () => {
  it('groups PRs by next step and only offers a merge when ready', async () => {
    list.mockResolvedValue(reply([pr(1), pr(2, { nextStep: 'needs' }), pr(3, { nextStep: 'waiting' }), pr(4, { nextStep: 'stale' })]));
    show();
    for (const [step, number] of [['Needs you', 2], ['Ready to merge', 1], ['Waiting', 3], ['Stale', 4]] as const) {
      expect(within(await screen.findByRole('region', { name: step })).getByRole('link', { name: `Change ${number}` })).toHaveAttribute('href', `https://github.com/acme/viewer/pull/${number}`);
    }
    expect(screen.getAllByRole('region').map((region) => region.getAttribute('aria-label'))).toEqual(['Needs you', 'Ready to merge', 'Waiting', 'Stale']);
    expect(screen.getAllByRole('button', { name: /^Merge/ })).toHaveLength(1);
    expect(screen.getByText('4 open across 1 repository')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Work s1' })).toHaveAttribute('href', '/session/s1?platform=opencode');
    expect(screen.queryByLabelText('Machine')).not.toBeInTheDocument();
  });

  it('merges after confirming and removes the PR at once', async () => {
    list.mockResolvedValue(reply([pr(1), pr(2)]));
    change.mockResolvedValue({ ...pullRequestLink(pr(1), session('s1')), pr: { ...pr(1).pr, status: 'merged' } });
    show();
    mocks.confirm.mockResolvedValueOnce(false);
    await userEvent.click(await screen.findByRole('button', { name: 'Merge acme/viewer#1' }));
    expect(change).not.toHaveBeenCalled();
    await userEvent.click(screen.getByRole('button', { name: 'Merge acme/viewer#1' }));
    expect(change).toHaveBeenCalledWith('s1', 'opencode', { action: 'merge', number: 1, host: 'github.com', repo: 'acme/viewer', headSha: 'abc' });
    await waitFor(() => expect(screen.queryByRole('link', { name: 'Change 1' })).not.toBeInTheDocument());
    expect(screen.getByRole('link', { name: 'Change 2' })).toBeInTheDocument();
  });

  it('reports a failed merge and keeps the row', async () => {
    list.mockResolvedValue(reply([pr(1)]));
    change.mockRejectedValue(new Error('Checks are no longer passing.'));
    show();
    await userEvent.click(await screen.findByRole('button', { name: 'Merge acme/viewer#1' }));
    expect(await screen.findByText('Could not merge acme/viewer#1. Checks are no longer passing.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Merge acme/viewer#1' })).toBeEnabled();
  });

  it('unlinks from every session after confirming, without an older read restoring the PR', async () => {
    const shared = pr(1, { nextStep: 'stale', sessions: [session('a'), session('b')] });
    list.mockResolvedValue(reply([shared, pr(2)], { unavailableMachines: ['Box'] }));
    unlink.mockResolvedValue({ failedMachines: [] });
    show();
    mocks.confirm.mockResolvedValueOnce(false);
    await userEvent.click(await screen.findByRole('button', { name: 'Unlink acme/viewer#1' }));
    expect(mocks.confirm).toHaveBeenCalledWith(expect.objectContaining({ title: 'Unlink PR #1?', destructive: true, description: expect.stringMatching(/from all 2 sessions.*Sessions on Box may stay linked/) }));
    expect(unlink).not.toHaveBeenCalled();
    let answer = (_: PullRequestsResponse) => {};
    list.mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
    act(() => mocks.updated.forEach((cb) => cb()));
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
    await userEvent.click(screen.getByRole('button', { name: 'Unlink acme/viewer#1' }));
    await waitFor(() => expect(screen.queryByRole('link', { name: 'Change 1' })).not.toBeInTheDocument());
    await act(async () => answer(reply([shared, pr(2)])));
    expect(unlink).toHaveBeenCalledExactlyOnceWith(shared);
    expect(screen.queryByRole('link', { name: 'Change 1' })).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Change 2' })).toBeInTheDocument();
  });

  it('keeps the row and explains why when an unlink fails or misses a machine', async () => {
    list.mockResolvedValue(reply([pr(1)]));
    unlink.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ failedMachines: ['Box'] });
    show();
    await userEvent.click(await screen.findByRole('button', { name: 'Unlink acme/viewer#1' }));
    expect(mocks.confirm).toHaveBeenCalledWith(expect.objectContaining({ description: expect.stringContaining('from its session') }));
    expect(await screen.findByText('Could not unlink acme/viewer#1. offline')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Unlink acme/viewer#1' }));
    expect(await screen.findByText(/acme\/viewer#1 may still be linked on Box/)).toBeInTheDocument();
    expect(list).toHaveBeenCalledTimes(2);
    expect(screen.getByRole('button', { name: 'Unlink acme/viewer#1' })).toBeEnabled();
  });

  it('filters by PR, session, repository and machine through the URL', async () => {
    const other = pr(3, { sessions: [session('s3', { remoteId: 'box', remoteName: 'Box' })] });
    other.remote = { ...other.remote, repo: 'acme/api' };
    list.mockResolvedValue(reply([pr(1), pr(2, { sessions: [session('x', { title: 'Tile cache' })] }), other]));
    show('/pull-requests?q=tile');
    expect(await screen.findByRole('link', { name: 'Change 2' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Change 1' })).not.toBeInTheDocument();
    await userEvent.type(screen.getByLabelText('Search pull requests'), 'zzz');
    await userEvent.click(await screen.findByRole('button', { name: 'Clear filters' }));
    expect(screen.getByTestId('location')).toHaveTextContent(/^\/pull-requests$/);
    await userEvent.selectOptions(screen.getByLabelText('Repository'), 'acme/api');
    await userEvent.selectOptions(screen.getByLabelText('Machine'), 'Box');
    expect(screen.getByTestId('location')).toHaveTextContent('repo=github.com%2Facme%2Fapi&machine=box');
    expect(screen.getAllByRole('link', { name: /^Change/ })).toHaveLength(1);
    await userEvent.selectOptions(screen.getByLabelText('Machine'), 'This machine');
    expect(screen.getByText('No matching pull requests')).toBeInTheDocument();
  });

  it('refreshes on request and when checks have been read', async () => {
    list.mockResolvedValueOnce(reply([pr(1, { checks: undefined })], { refreshing: true })).mockResolvedValue(reply([pr(1)]));
    show();
    expect(await screen.findByText('Loading checks…')).toBeInTheDocument();
    act(() => mocks.updated.forEach((cb) => cb()));
    expect(await screen.findByText('Checks passed')).toBeInTheDocument();
    list.mockResolvedValue(reply([pr(1, { checks: failing })]));
    await userEvent.click(screen.getByRole('button', { name: 'Refresh pull requests' }));
    expect(await screen.findByText('1 check failing')).toBeInTheDocument();
    expect(list).toHaveBeenCalledWith(undefined, true);
    list.mockRejectedValueOnce(new Error('offline'));
    await userEvent.click(screen.getByRole('button', { name: 'Refresh pull requests' }));
    expect(await screen.findByText(/Could not refresh pull requests. offline/)).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Change 1' })).toBeInTheDocument();
    list.mockClear();
    await userEvent.click(screen.getByRole('button', { name: /retry|try again/i }));
    await waitFor(() => expect(screen.queryByText(/Could not refresh/)).not.toBeInTheDocument());
    expect(list).toHaveBeenCalledWith(undefined, true);
  });

  it('keeps same-name machines and repositories apart and survives a rename', async () => {
    const forgejo = pr(2, { sessions: [session('b', { remoteId: 'box-2', remoteName: 'Box' })] });
    forgejo.remote = { ...forgejo.remote, host: 'git.example.com', type: 'forgejo' };
    list.mockResolvedValue(reply([pr(1, { sessions: [session('a', { remoteId: 'box-1', remoteName: 'Box' })] }), forgejo]));
    show('/pull-requests?machine=box-2');
    expect(await screen.findByRole('link', { name: 'Change 2' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Change 1' })).not.toBeInTheDocument();
    expect(screen.getByRole('option', { name: 'Box (box-1)' })).toBeInTheDocument();
    await userEvent.selectOptions(screen.getByLabelText('Machine'), '');
    await userEvent.selectOptions(screen.getByLabelText('Repository'), 'acme/viewer (git.example.com)');
    expect(screen.getAllByRole('link', { name: /^Change/ })).toHaveLength(1);
    expect(screen.getByRole('link', { name: 'Change 2' })).toBeInTheDocument();
  });

  it('never shows the forced response over newer rows', async () => {
    let answer = (_: PullRequestsResponse) => {};
    let current = reply([pr(1, { checks: undefined })]);
    list.mockImplementation((_, force) => force ? new Promise((resolve) => { answer = resolve; }) : Promise.resolve(current));
    show();
    await userEvent.click(await screen.findByRole('button', { name: 'Refresh pull requests' }));
    current = reply([pr(1)]);
    act(() => mocks.updated.forEach((cb) => cb()));
    expect(await screen.findByText('Checks passed')).toBeInTheDocument();
    await act(async () => answer(reply([pr(1, { checks: undefined })], { refreshing: true })));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Refresh pull requests' })).toBeEnabled());
    expect(screen.getByText('Checks passed')).toBeInTheDocument();
  });

  it('merges through a connected session, or not at all', async () => {
    const offline = session('off', { platform: 'r-off:opencode', remoteId: 'off', remoteName: 'Off', reachable: false });
    list.mockResolvedValue(reply([pr(1, { sessions: [offline, session('on', { platform: 'r-box:opencode', remoteId: 'box', remoteName: 'Box' })] }), pr(2, { sessions: [offline] })]));
    change.mockRejectedValue(new Error('stop'));
    show();
    await userEvent.click(await screen.findByRole('button', { name: 'Merge acme/viewer#1' }));
    expect(change).toHaveBeenCalledWith('on', 'r-box:opencode', expect.anything());
    expect(screen.queryByRole('button', { name: 'Merge acme/viewer#2' })).not.toBeInTheDocument();
  });

  it('keeps a machine filter clearable when one machine is left', async () => {
    list.mockResolvedValue(reply([pr(1)]));
    show('/pull-requests?machine=local');
    await userEvent.selectOptions(await screen.findByLabelText('Machine'), '');
    expect(screen.getByTestId('location')).toHaveTextContent(/^\/pull-requests$/);
  });

  it('explains missing local access without asking for the list', () => {
    mocks.localAccess = false;
    show();
    expect(screen.getByText('Pull requests need local access')).toBeInTheDocument();
    expect(list).not.toHaveBeenCalled();
  });

  it('explains an empty list, missing machines and a failed first load', async () => {
    list.mockRejectedValueOnce(new Error('offline')).mockResolvedValue(reply([], { unavailableMachines: ['Box', 'Old'] }));
    show();
    expect(await screen.findByText('Pull requests are unavailable')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: /retry|try again/i }));
    expect(await screen.findByText('No open pull requests')).toBeInTheDocument();
    expect(screen.getByText(/Pull requests from Box, Old may be missing/)).toBeInTheDocument();
  });
});

describe('sessions of one PR', () => {
  const shared = () => pr(1, { sessions: [session('a', { watching: true }), session('b', { platform: 'r-box:claude', remoteId: 'box', remoteName: 'Box', title: '' })] });
  const open = async () => { list.mockResolvedValue(reply([shared()])); show(); return screen.findByRole('button', { name: '2 sessions for acme/viewer#1' }); };
  const dialog = () => screen.queryByRole('dialog', { name: 'Sessions for acme/viewer#1' });

  it('lists every session on click and closes on Escape and on a second click', async () => {
    const trigger = await open();
    await userEvent.click(trigger);
    const links = within(dialog()!).getAllByRole('link');
    expect(links.map((link) => link.getAttribute('href'))).toEqual(['/session/a?platform=opencode', '/session/b?platform=r-box%3Aclaude']);
    expect(links[1]).toHaveTextContent('Untitled session');
    expect(screen.getByText('Watching')).toBeInTheDocument();
    await userEvent.keyboard('{Escape}');
    expect(dialog()).not.toBeInTheDocument();
    await userEvent.click(trigger);
    await userEvent.click(trigger);
    expect(dialog()).not.toBeInTheDocument();
    await userEvent.click(trigger);
    await userEvent.click(within(dialog()!).getAllByRole('link')[1]);
    expect(screen.getByTestId('location')).toHaveTextContent('/session/b?platform=r-box%3Aclaude');
  });

  it('opens on hover, stays while the pointer is inside and closes after leaving or scrolling', async () => {
    const trigger = await open();
    fireEvent.mouseEnter(trigger);
    await waitFor(() => expect(dialog()).toBeInTheDocument());
    fireEvent.mouseLeave(trigger);
    fireEvent.mouseEnter(within(dialog()!).getByRole('list'));
    await act(() => new Promise((resolve) => { setTimeout(resolve, 250); }));
    fireEvent.scroll(within(dialog()!).getByRole('list'));
    expect(dialog()).toBeInTheDocument();
    fireEvent.mouseLeave(within(dialog()!).getByRole('list'));
    await waitFor(() => expect(dialog()).not.toBeInTheDocument());
    await userEvent.click(trigger);
    expect(dialog()).toBeInTheDocument();
    fireEvent.scroll(document);
    expect(dialog()).not.toBeInTheDocument();
  });
});

describe('checks', () => {
  const checks = vi.spyOn(prWorkflowApi, 'checks');
  const lint = { name: 'lint', state: 'failure' as const, url: 'https://ci.example.com/lint' };
  const build = { name: 'build', state: 'success' as const };
  beforeEach(() => { queryClient.clear(); clearPRChecksCache(); });
  const dialog = () => screen.findByRole('dialog', { name: 'Checks for acme/viewer#1' });

  it('loads them only when their status is hovered, failures first', async () => {
    list.mockResolvedValue(reply([pr(1, { checks: failing }), pr(2)]));
    checks.mockResolvedValue({ state: 'failure', checks: [build, lint] });
    show();
    const trigger = await screen.findByRole('button', { name: '1 check failing. Show checks for acme/viewer#1' });
    expect(checks).not.toHaveBeenCalled();
    fireEvent.mouseEnter(trigger);
    const items = await within(await dialog()).findAllByRole('listitem');
    expect(items.map((item) => item.textContent)).toEqual(['lintfailure', 'buildsuccess']);
    expect(within(items[0]).getByRole('link', { name: 'lint' })).toHaveAttribute('href', lint.url);
    expect(checks).toHaveBeenCalledOnce();
    expect(checks.mock.calls[0][0]).toMatchObject({ sessionId: 's1', number: 1, pr: { headSha: 'abc' } });
  });

  it('asks a connected machine and reports a failure', async () => {
    list.mockResolvedValue(reply([pr(1, { sessions: [session('off', { reachable: false }), session('on')] })]));
    checks.mockRejectedValue(new Error('offline'));
    show();
    await userEvent.click(await screen.findByRole('button', { name: /Show checks for acme\/viewer#1/ }));
    expect(await within(await dialog()).findByText('Failed to load checks.')).toBeInTheDocument();
    expect(checks.mock.calls[0][0]).toMatchObject({ sessionId: 'on' });
  });

  it.each([['agrees with', { ...passed, total: 1, done: 1 }, 0], ['contradicts', failing, 1], ['misses a new check of', { ...passed, total: 2, done: 2 }, 1]])('a saved list that %s the row', async (_, summary, reads) => {
    cachePRChecks(prChecksCacheKey('github.com', 'acme/viewer', 'abc'), { state: 'success', checks: [build] });
    list.mockResolvedValue(reply([pr(1, { checks: summary })]));
    checks.mockResolvedValue({ state: 'failure', checks: [lint] });
    show();
    await userEvent.click(await screen.findByRole('button', { name: /Show checks for/ }));
    expect(await within(await dialog()).findByText(reads ? 'lint' : 'build')).toBeInTheDocument();
    expect(checks).toHaveBeenCalledTimes(reads);
    if (reads) expect(checks.mock.calls[0][2]).toBe(true);
  });

  it('rereads an open list when the row changes', async () => {
    list.mockResolvedValue(reply([pr(1, { checks: { ...failing, total: 1, done: 1 } })]));
    checks.mockResolvedValueOnce({ state: 'failure', checks: [lint] }).mockResolvedValue({ state: 'failure', checks: [lint, { name: 'e2e', state: 'failure' }] });
    show();
    await userEvent.click(await screen.findByRole('button', { name: /Show checks for/ }));
    expect(await within(await dialog()).findByText('lint')).toBeInTheDocument();
    list.mockResolvedValue(reply([pr(1, { checks: { state: 'failure', failing: 2, total: 2, done: 2 } })]));
    act(() => mocks.updated.forEach((cb) => cb()));
    expect(await within(await dialog()).findByText('e2e')).toBeInTheDocument();
    expect(checks).toHaveBeenCalledTimes(2);
  });

  it('keeps an open list when rereading it fails, and retries past cached reads', async () => {
    list.mockResolvedValue(reply([pr(1, { checks: { ...failing, total: 1, done: 1 } })]));
    checks.mockResolvedValueOnce({ state: 'failure', checks: [lint] }).mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({ state: 'failure', checks: [lint, { name: 'e2e', state: 'failure' }] });
    show();
    await userEvent.click(await screen.findByRole('button', { name: /Show checks for/ }));
    const popover = await dialog();
    expect(await within(popover).findByText('lint')).toBeInTheDocument();
    list.mockResolvedValue(reply([pr(1, { checks: { state: 'failure', failing: 2, total: 2, done: 2 } })]));
    act(() => mocks.updated.forEach((cb) => cb()));
    expect(await within(popover).findByText('Could not refresh checks.')).toBeInTheDocument();
    expect(within(popover).getByText('lint')).toBeInTheDocument();
    await userEvent.click(within(popover).getByRole('button', { name: 'Retry' }));
    expect(await within(popover).findByText('e2e')).toBeInTheDocument();
    expect(within(popover).queryByText('Could not refresh checks.')).not.toBeInTheDocument();
    expect(checks.mock.calls.map((call) => call[2])).toEqual([false, true, true]);
  });

  it('rereads once when the row changes during a read', async () => {
    list.mockResolvedValue(reply([pr(1, { checks: { ...failing, total: 1, done: 1 } })]));
    const reads: ((names: string[]) => void)[] = [];
    checks.mockImplementation(() => new Promise((resolve) => {
      reads.push((names) => resolve({ state: 'failure', checks: names.map((name) => ({ name, state: 'failure' })) }));
    }));
    show();
    await userEvent.click(await screen.findByRole('button', { name: /Show checks for/ }));
    await waitFor(() => expect(reads).toHaveLength(1));
    for (const failed of [2, 3]) {
      list.mockResolvedValue(reply([pr(1, { checks: { state: 'failure', failing: failed, total: failed, done: failed } })]));
      act(() => mocks.updated.forEach((cb) => cb()));
      await screen.findByRole('button', { name: new RegExp(`^${failed} checks failing`) });
      await act(async () => reads[failed - 2](['lint']));
      await waitFor(() => expect(reads).toHaveLength(failed));
    }
    // The last read still differs from the row, but it is newer than the row.
    await act(async () => reads[2](['lint', 'e2e']));
    expect(await within(await dialog()).findByText('e2e')).toBeInTheDocument();
    await act(() => new Promise((resolve) => { setTimeout(resolve, 50); }));
    expect(reads).toHaveLength(3);
  });

  it('rereads when the row changes and changes back during a read', async () => {
    const summary = (failed: number) => reply([pr(1, { checks: { state: 'failure', failing: failed, total: failed, done: failed } })]);
    list.mockResolvedValue(summary(1));
    let finish = (_: Awaited<ReturnType<typeof prWorkflowApi.checks>>) => {};
    checks.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; })).mockResolvedValue({ state: 'failure', checks: [lint] });
    show();
    await userEvent.click(await screen.findByRole('button', { name: /Show checks for/ }));
    await waitFor(() => expect(checks).toHaveBeenCalledOnce());
    for (const failed of [2, 1]) {
      list.mockResolvedValue(summary(failed));
      act(() => mocks.updated.forEach((cb) => cb()));
      await screen.findByRole('button', { name: new RegExp(`^${failed} checks? failing`) });
    }
    await act(async () => finish({ state: 'failure', checks: [lint, { name: 'e2e', state: 'failure' }] }));
    await waitFor(() => expect(checks).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByText('e2e')).not.toBeInTheDocument());
    expect(within(await dialog()).getByText('lint')).toBeInTheDocument();
  });

  it('falls back to a contradicted saved list when rereading it fails', async () => {
    cachePRChecks(prChecksCacheKey('github.com', 'acme/viewer', 'abc'), { state: 'success', checks: [build] });
    list.mockResolvedValue(reply([pr(1, { checks: failing })]));
    checks.mockRejectedValue(new Error('offline'));
    show();
    await userEvent.click(await screen.findByRole('button', { name: /Show checks for/ }));
    expect(await within(await dialog()).findByText('Could not refresh checks.')).toBeInTheDocument();
    expect(within(await dialog()).getByText('build')).toBeInTheDocument();
  });

  it('offers nothing to open without checks or a head commit', async () => {
    list.mockResolvedValue(reply([pr(1, { checks: { state: 'unknown', failing: 0, total: 0, done: 0 } }), pr(2, {}, { headSha: '' })]));
    show();
    expect(await screen.findByText('No checks')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Show checks/ })).not.toBeInTheDocument();
  });
});

describe('status', () => {
  it.each([
    ['conflict wins over checks', pr(1, { checks: failing }, { mergeable: false }), 'Merge conflict', '1 check failing'],
    ['failing draft', pr(1, { checks: failing }, { status: 'draft' }), '1 check failing', 'Draft'],
    ['running', pr(1, { checks: { state: 'pending', failing: 0, total: 3, done: 1 } }), 'Checks running', '1 of 3 done'],
    ['draft', pr(1, {}, { status: 'draft' }), 'Draft', 'Checks passed'],
    ['no checks', pr(1, { checks: { state: 'unknown', failing: 0, total: 0, done: 0 } }), 'No checks', undefined],
    ['unclear checks', pr(1, { checks: { state: 'unknown', failing: 0, total: 2, done: 2 } }), 'Check result unknown', undefined],
    ['unread checks', pr(1, { checks: undefined }), 'Checks unavailable', undefined],
    ['unknown merge state', pr(1, {}, { mergeable: null }), 'Checks passed', 'Merge status unknown'],
    ['ready', pr(1), 'Checks passed', undefined],
  ] as const)('%s', (_, row, label, detail) => {
    expect(pullRequestStatus(row, false)).toMatchObject({ label });
    expect(pullRequestStatus(row, false).detail).toBe(detail);
  });
});
