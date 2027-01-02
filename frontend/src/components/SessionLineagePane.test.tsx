// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api, type Session } from '../lib/api';
import { beginLinkedPRRead } from '../lib/linkedPRState';
import { beginForgeStatusRead, publishForgeStatus } from '../lib/forgeItemStatus';
import { resetDraftTextsForTests, saveDraft } from '../lib/composerDraft';
import { cachePRChecks, CI_POLL_MS, clearPRChecksCache, prChecksCacheKey } from '../lib/prChecksCache';
import { queryClient } from '../lib/queryClient';
import { patchSessionLists } from '../lib/sessionsCache';
import { PR_METADATA_KEY } from '../lib/prMetadataKey';
import { prWorkflowApi, type PRLink } from '../lib/prWorkflowApi';
import { ConfirmContext } from '../lib/useConfirm';
import { SessionLineagePane } from './SessionLineagePane';
import { SessionPullRequests } from './upstream/SessionPullRequests';

const current = { id: 'current', platform: 'test', title: 'Current task', status: 'busy', timeCreated: 1 } as Session;

function show(session?: Session, sessionTree?: Session[], client = new QueryClient(), promptPending = false) {
  return render(<QueryClientProvider client={client}><MemoryRouter>
    <SessionLineagePane session={session} sessionTree={sessionTree} promptPending={promptPending} />
  </MemoryRouter></QueryClientProvider>);
}

describe('SessionLineagePane', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    queryClient.clear();
    resetDraftTextsForTests();
    const background = vi.spyOn(prWorkflowApi, 'background').mockResolvedValue({ pullRequests: [] });
    // By default the forge confirms what is saved.
    vi.spyOn(prWorkflowApi, 'metadata').mockImplementation((id, platform) => background(id, platform, new AbortController().signal));
  });

  it('does not load the catalog for an unstarted session', () => {
    const load = vi.spyOn(api, 'sessions');
    show();
    expect(screen.getByText(/available after the session starts/)).toBeVisible();
    expect(load).not.toHaveBeenCalled();
  });

  it('keeps native links visible through a failed catalog lookup and retries', async () => {
    const child = { ...current, id: 'child', title: 'Native child', parentId: current.id, archived: true };
    vi.spyOn(api, 'sessions').mockRejectedValueOnce(Object.assign(new Error('offline'), { status: 400 })).mockResolvedValueOnce([]);
    show({ ...current, parentId: 'missing' }, [child]);
    expect(screen.getByText(/looking up related sessions/i)).toBeVisible();
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not load');
    expect(screen.getByRole('link', { name: /Native child/ })).toBeVisible();
    expect(screen.getByText('Archived')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByText('Parent session unavailable.')).toBeVisible();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  const icon = (title: string) => screen.getByRole('link', { name: title }).closest('.oc-lineage-row')!.querySelector('.session-status-indicator');

  it('shows read, unread and running sessions with their own status', async () => {
    const child = (id: string, fields: Partial<Session>) => ({ ...current, id, title: id, parentId: current.id, status: 'done', ...fields }) as Session;
    vi.spyOn(api, 'sessions').mockResolvedValue([
      child('read', { seen: true }), child('unread', { seen: false }), child('running', { status: 'busy', seen: true }),
      child('background', { seen: true, backgroundTaskCount: 2, backgroundServiceCount: 1 }),
    ]);
    // A finished subagent never asks to be read; a failed one still shows its error.
    show(current, [child('subagent', { sourceChild: true }), child('failed', { sourceChild: true, status: 'error' })]);
    await screen.findByRole('link', { name: 'read' });
    expect(icon('read')).toHaveAttribute('data-state', 'viewed');
    expect(icon('unread')).toHaveAttribute('data-state', 'done');
    expect(icon('running')).toHaveAttribute('data-state', 'busy');
    expect(icon('background')).toHaveAttribute('data-state', 'background');
    expect(icon('subagent')).toHaveAttribute('data-state', 'viewed');
    expect(icon('failed')).toHaveAttribute('data-state', 'error');
  });

  it('follows live status and read updates', async () => {
    const sibling = { ...current, id: 'sibling', title: 'Sibling', parentId: current.id, status: 'busy', seen: false } as Session;
    vi.spyOn(api, 'sessions').mockResolvedValue([sibling]);
    show(current);
    await screen.findByRole('link', { name: 'Sibling' });
    expect(icon('Sibling')).toHaveAttribute('data-state', 'busy');
    act(() => patchSessionLists('sibling', { status: 'done' }, 'test'));
    await waitFor(() => expect(icon('Sibling')).toHaveAttribute('data-state', 'done'));
    act(() => patchSessionLists('sibling', { seen: true }, 'test'));
    await waitFor(() => expect(icon('Sibling')).toHaveAttribute('data-state', 'viewed'));
  });

  it.each(['root', 'child'])('shows a live prompt on the open session as the family %s', async (position) => {
    const parent = { ...current, id: 'parent', title: 'Parent' } as Session;
    const open = position === 'root' ? current : { ...current, parentId: parent.id, sourceChild: true };
    vi.spyOn(api, 'sessions').mockResolvedValue([]);
    show(open, position === 'root' ? [] : [parent], undefined, true);
    expect(icon('Current task')).toHaveAttribute('data-state', 'permission');
    if (position === 'child') expect(icon('Parent')).toHaveAttribute('data-state', 'busy');
    await screen.findByRole('link', { name: 'Current task' });
  });

  it('shows an unsent draft on a related session', async () => {
    const sibling = { ...current, id: 'sibling', title: 'Sibling', parentId: current.id, status: 'done', seen: true } as Session;
    vi.spyOn(api, 'sessions').mockResolvedValue([sibling]);
    show(current);
    await screen.findByRole('link', { name: 'Sibling' });
    expect(icon('Sibling')).toHaveAttribute('data-state', 'viewed');
    act(() => { void saveDraft('sibling', 'unsent text'); });
    await waitFor(() => expect(icon('Sibling')).toHaveAttribute('data-state', 'draft'));
  });

  it('labels other projects and links saved pull requests', async () => {
    const worktree = { ...current, id: 'wt', title: 'Worktree child', parentId: current.id, directory: '/src/.worktrees/app/fix' };
    const other = { ...current, id: 'other', title: 'Infra child', parentId: current.id, directory: '/src/infra' };
    vi.spyOn(api, 'sessions').mockResolvedValueOnce([worktree, other]);
    const prs = vi.spyOn(prWorkflowApi, 'background').mockImplementation(async id => ({ pullRequests: id === 'other' ? [{
      number: 7, remote: { host: 'forge.example', repo: 'acme/infra' }, pr: { title: 'Rotate keys', status: 'merged', url: 'https://forge.example/acme/infra/pulls/7' },
    } as PRLink] : [] }));
    show({ ...current, directory: '/src/app' });
    const pr = await screen.findByRole('link', { name: /#7/ });
    expect(pr).toHaveAttribute('href', 'https://forge.example/acme/infra/pulls/7');
    expect(pr).toContainElement(screen.getByRole('img', { name: 'PR status: Merged' }));
    expect(pr).toHaveAttribute('data-pr-tone', 'merged');
    expect(screen.getByTitle('/src/infra')).toBeVisible();
    expect(screen.queryByTitle('/src/app')).not.toBeInTheDocument();
    expect(prs).toHaveBeenCalledWith('other', 'test', expect.any(AbortSignal));
  });

  it('reports a failed PR lookup and retries it', async () => {
    vi.spyOn(api, 'sessions').mockResolvedValueOnce([]);
    vi.spyOn(prWorkflowApi, 'background').mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ pullRequests: [{
      number: 9, remote: { host: 'forge.example', repo: 'acme/app' }, pr: { title: 'Fix', status: 'open', url: 'https://forge.example/acme/app/pulls/9' },
    } as PRLink] });
    show(current);
    fireEvent.click(await screen.findByRole('button', { name: 'Could not load PRs for Current task. Retry' }));
    expect(await screen.findByRole('link', { name: /#9/ })).toBeVisible();
    expect(screen.queryByRole('button', { name: /Could not load PRs/ })).not.toBeInTheDocument();
  });

  it('updates a saved PR status when another view refreshes the same PR', async () => {
    const saved = {
      sessionId: current.id, platform: current.platform, remoteId: 'local', number: 9,
      remote: { host: 'forge.example', repo: 'acme/app' },
      pr: { title: 'Fix', status: 'open', url: 'https://forge.example/acme/app/pulls/9' },
    } as PRLink;
    vi.spyOn(api, 'sessions').mockResolvedValueOnce([]);
    vi.mocked(prWorkflowApi.background).mockResolvedValue({ pullRequests: [saved] });
    const client = new QueryClient();
    show(current, [], client);
    expect(await screen.findByRole('img', { name: 'PR status: Open' })).toBeVisible();

    beginLinkedPRRead(client)([{ ...saved, sessionId: 'another-session', pr: { ...saved.pr, status: 'closed' } }]);

    const status = await screen.findByRole('img', { name: 'PR status: Closed' });
    expect(status.closest('a')).toHaveAttribute('data-pr-tone', 'closed');
    expect(screen.getByRole('link', { name: /#9/ })).toContainElement(status);
  });

  it('keeps a newer saved Closed status when the shared cache still says Open', async () => {
    const saved = {
      sessionId: current.id, platform: current.platform, remoteId: 'local', number: 9,
      remote: { host: 'forge.example', repo: 'acme/app' },
      pr: { title: 'Fix', status: 'closed', updatedAt: '2026-02-01', url: 'https://forge.example/acme/app/pulls/9' },
    } as PRLink;
    const client = new QueryClient();
    beginLinkedPRRead(client)([{ ...saved, pr: { ...saved.pr, status: 'open', updatedAt: '2026-01-01' } }]);
    vi.spyOn(api, 'sessions').mockResolvedValueOnce([]);
    vi.mocked(prWorkflowApi.background).mockResolvedValue({ pullRequests: [saved] });
    show(current, [], client);
    expect(await screen.findByRole('img', { name: 'PR status: Closed' })).toBeVisible();
  });

  it('shows a status-only popover refresh in Lineage', async () => {
    const saved = {
      sessionId: current.id, platform: current.platform, remoteId: 'local', number: 9,
      remote: { host: 'forge.example', repo: 'acme/app' },
      pr: { title: 'Fix', status: 'open', updatedAt: '2026-01-01', url: 'https://forge.example/acme/app/pulls/9' },
    } as PRLink;
    vi.spyOn(api, 'sessions').mockResolvedValueOnce([]);
    vi.mocked(prWorkflowApi.background).mockResolvedValue({ pullRequests: [saved] });
    const client = new QueryClient();
    show(current, [], client);
    expect(await screen.findByRole('img', { name: 'PR status: Open' })).toBeVisible();
    publishForgeStatus(client, 'pr', saved.remoteId, {
      ...saved.pr, ...saved.remote, number: saved.number, status: 'closed', updatedAt: '2026-02-01',
    }, beginForgeStatusRead());
    expect(await screen.findByRole('img', { name: 'PR status: Closed' })).toBeVisible();
  });

  it('shows a confirmed merge from another owner while retaining this owner’s link', async () => {
    const saved = {
      sessionId: current.id, platform: current.platform, remoteId: 'remote', number: 9,
      remote: { host: 'github.com', repo: 'Team/App' },
      pr: { title: 'Remote title', status: 'open', updatedAt: '2026-01-01', url: 'https://github.com/Team/App/pull/9' },
    } as PRLink;
    const client = new QueryClient();
    beginLinkedPRRead(client)([{
      ...saved, remoteId: 'local', remote: { ...saved.remote, repo: 'team/app' },
      pr: { ...saved.pr, title: 'Local title', status: 'merged', updatedAt: '2026-02-01' },
    }]);
    vi.spyOn(api, 'sessions').mockResolvedValueOnce([]);
    vi.mocked(prWorkflowApi.background).mockResolvedValue({ pullRequests: [saved] });
    show(current, [], client);
    const pr = await screen.findByRole('link', { name: /#9/ });
    expect(pr).toHaveAttribute('href', saved.pr.url);
    expect(pr).toHaveAttribute('title', 'Team/App#9 Remote title (merged)');
    expect(pr).toContainElement(screen.getByRole('img', { name: 'PR status: Merged' }));
  });

  const linked = (pr: Partial<PRLink['pr']>) => ({
    sessionId: current.id, platform: current.platform, remoteId: 'local', number: 9,
    remote: { host: 'forge.example', repo: 'acme/app' },
    pr: { title: 'Fix', status: 'open', headSha: 'abc', url: 'https://forge.example/acme/app/pulls/9', ...pr },
  } as PRLink);

  it.each([
    ['open', 'pending', 'pending', 'PR status: Open, Checks running'],
    ['open', 'failure', 'failure', 'PR status: Open, Some checks failed'],
    ['open', 'success', 'open', 'PR status: Open'],
    ['draft', 'pending', 'pending', 'PR status: Draft, Checks running'],
    ['draft', 'success', 'draft', 'PR status: Draft'],
    ['draft', 'unknown', 'draft', 'PR status: Draft'],
  ] as const)('shows the checks of an %s PR when they are %s', async (status, state, tone, name) => {
    clearPRChecksCache();
    vi.spyOn(api, 'sessions').mockResolvedValue([]);
    const checks = vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state, checks: state === 'unknown' ? [] : [{ name: 'build', state }] });
    vi.mocked(prWorkflowApi.background).mockResolvedValue({ pullRequests: [linked({ status })] });
    show(current);
    const badge = await screen.findByRole('img', { name });
    expect(badge).toHaveAttribute('data-pr-tone', tone);
    // The number shares the badge's color.
    expect(screen.getByRole('link', { name: /#9/ })).toHaveAttribute('data-pr-tone', tone);
    expect(checks).toHaveBeenCalled();
  });

  it('stays neutral while the first checks load', async () => {
    clearPRChecksCache();
    vi.spyOn(api, 'sessions').mockResolvedValue([]);
    vi.spyOn(prWorkflowApi, 'checks').mockReturnValue(new Promise(() => {}));
    vi.mocked(prWorkflowApi.background).mockResolvedValue({ pullRequests: [linked({})] });
    show(current);
    await screen.findByRole('img', { name: 'PR status: Open, Loading checks' });
    expect(screen.getByRole('link', { name: /#9/ })).toHaveAttribute('data-pr-tone', 'unverified');
  });

  it.each(['merged', 'closed'] as const)('does not read the checks of a %s PR', async (status) => {
    vi.spyOn(api, 'sessions').mockResolvedValue([]);
    const checks = vi.spyOn(prWorkflowApi, 'checks');
    vi.mocked(prWorkflowApi.background).mockResolvedValue({ pullRequests: [linked({ status })] });
    show(current);
    expect(await screen.findByRole('link', { name: /#9/ })).toHaveAttribute('data-pr-tone', status);
    expect(checks).not.toHaveBeenCalled();
  });

  describe('with a saved head that may be replaced', () => {
    const old = linked({ headSha: 'old', updatedAt: '2026-01-01' });
    const pushed = linked({ headSha: 'new', updatedAt: '2026-02-01' });
    beforeEach(() => {
      clearPRChecksCache();
      // The old commit failed, and that result is settled in the browser cache.
      cachePRChecks(prChecksCacheKey('forge.example', 'acme/app', 'old'), { state: 'failure', checks: [{ name: 'build', state: 'failure' }] });
      vi.spyOn(api, 'sessions').mockResolvedValue([]);
      vi.mocked(prWorkflowApi.background).mockResolvedValue({ pullRequests: [old] });
    });

    it.each([
      ['the refresh fails', () => Promise.reject(new Error('offline'))],
      ['the forge is unavailable', () => Promise.resolve({ pullRequests: [{ ...old, metadataUnavailable: true }] })],
      ['the forge has not answered yet', () => Promise.resolve({ pullRequests: [{ ...old, stale: true }] })],
    ])('shows the last known status without checks when %s', async (_, metadata) => {
      const checks = vi.spyOn(prWorkflowApi, 'checks');
      vi.mocked(prWorkflowApi.metadata).mockImplementation(metadata);
      show(current);
      expect(await screen.findByRole('img', { name: 'PR status: Open, Last known' })).toHaveAttribute('data-pr-tone', 'unverified');
      expect(screen.getByRole('link', { name: /#9/ })).toHaveAttribute('data-pr-tone', 'unverified');
      expect(checks).not.toHaveBeenCalled();
    });

    it('reads the checks of the confirmed head', async () => {
      const checks = vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'pending', checks: [{ name: 'build', state: 'pending' }] });
      let confirm: (result: { pullRequests: PRLink[] }) => void = () => {};
      vi.mocked(prWorkflowApi.metadata).mockReturnValue(new Promise(resolve => { confirm = resolve; }));
      show(current);
      await screen.findByRole('img', { name: 'PR status: Open, Loading checks' });
      expect(checks).not.toHaveBeenCalled();
      await act(async () => confirm({ pullRequests: [pushed] }));
      expect(await screen.findByRole('img', { name: 'PR status: Open, Checks running' })).toBeVisible();
      expect(checks.mock.calls.map(([link]) => link.pr.headSha)).toEqual(['new']);
    });

    describe('next to the Linked PRs panel', () => {
      const offline = () => Promise.reject(new Error('offline'));
      const saved = () => Promise.resolve({ pullRequests: [old] });
      const syncing = () => Promise.resolve({ pullRequests: [], snapshotStatus: 'pending' as const });

      it.each([
        // What the panel's explicit refresh and its saved read answer.
        ['an explicit refresh fails', offline, saved, true],
        ['the owner is syncing during an explicit refresh', syncing, syncing, true],
        ['the owner is syncing only for the explicit refresh', syncing, saved, true],
        ['the owner is syncing during a regular reload', saved, syncing, false],
      ])('shows the same badge when %s', async (_, refreshed, reloaded, explicit) => {
        vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'success', checks: [{ name: 'build', state: 'success' }] });
        const links = vi.spyOn(prWorkflowApi, 'links').mockImplementation(saved);
        const client = new QueryClient();
        const view = (refreshVersion: number, linksVersion = 0) => <QueryClientProvider client={client}><MemoryRouter>
          <ConfirmContext.Provider value={vi.fn()}>
            <div data-testid="lineage"><SessionLineagePane session={current} /></div>
            <div data-testid="panel"><SessionPullRequests sessionId={current.id} platform={current.platform} refreshVersion={refreshVersion} linksVersion={linksVersion} /></div>
          </ConfirmContext.Provider>
        </MemoryRouter></QueryClientProvider>;
        const bothShow = async (tone: string) => {
          for (const pane of ['lineage', 'panel']) {
            await waitFor(() => expect(within(screen.getByTestId(pane)).getByRole('img', { name: /^PR status/ })).toHaveAttribute('data-pr-tone', tone));
          }
        };
        const { rerender } = render(view(0));
        await bothShow('failure');

        // A push replaces the head, but the panel cannot confirm it.
        links.mockImplementation((_id, _platform, refresh) => refresh ? refreshed() : reloaded());
        rerender(explicit ? view(1) : view(0, 1));
        await bothShow('unverified');

        links.mockResolvedValue({ pullRequests: [pushed] });
        rerender(view(2, 1));
        await bothShow('open');
      });
    });

    it('confirms the head again when PR metadata changes', async () => {
      const client = new QueryClient();
      vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'success', checks: [{ name: 'build', state: 'success' }] });
      vi.mocked(prWorkflowApi.metadata).mockResolvedValueOnce({ pullRequests: [{ ...old, stale: true }] }).mockResolvedValue({ pullRequests: [pushed] });
      show(current, [], client);
      await screen.findByRole('img', { name: 'PR status: Open, Last known' });
      // What an ocman.pr.metadata event does.
      act(() => void client.invalidateQueries({ queryKey: [PR_METADATA_KEY] }));
      expect(await screen.findByRole('img', { name: 'PR status: Open' })).toHaveAttribute('data-pr-tone', 'open');
    });
  });

  it('reads checks only while the PR is in view', async () => {
    clearPRChecksCache();
    let report: (visible: boolean) => void = () => {};
    const roots: unknown[] = [];
    vi.stubGlobal('IntersectionObserver', class {
      constructor(callback: (entries: { isIntersecting: boolean }[]) => void, options: { root: unknown }) {
        roots.push(options.root);
        report = (isIntersecting) => callback([{ isIntersecting }]);
      }
      observe() {}
      disconnect() {}
    });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      vi.spyOn(api, 'sessions').mockResolvedValue([]);
      const checks = vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'pending', checks: [{ name: 'build', state: 'pending' }] });
      vi.mocked(prWorkflowApi.background).mockResolvedValue({ pullRequests: [linked({})] });
      show(current);
      await screen.findByRole('link', { name: /#9/ });
      expect(prWorkflowApi.metadata).not.toHaveBeenCalled();
      expect(checks).not.toHaveBeenCalled();
      // The viewport, which every scrolling ancestor clips.
      expect(roots).toEqual([null]);

      act(() => report(true));
      await screen.findByRole('img', { name: 'PR status: Open, Checks running' });
      await act(() => vi.advanceTimersByTimeAsync(CI_POLL_MS * 2));
      const polled = checks.mock.calls.length;
      expect(polled).toBeGreaterThan(1);

      act(() => report(false));
      await act(() => vi.advanceTimersByTimeAsync(CI_POLL_MS * 4));
      expect(checks).toHaveBeenCalledTimes(polled);

      act(() => report(true));
      await act(() => vi.advanceTimersByTimeAsync(CI_POLL_MS * 2));
      expect(checks.mock.calls.length).toBeGreaterThan(polled);
    } finally {
      vi.useRealTimers();
      vi.unstubAllGlobals();
    }
  });
});
