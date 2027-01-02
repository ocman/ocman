// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { onlineManager, QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { LinkedPRStatus } from '../../components/upstream/LinkedPRStatus';
import { SessionPullRequests } from '../../components/upstream/SessionPullRequests';
import { ConfirmContext } from '../../lib/useConfirm';
import { beginLinkedPRRead } from '../../lib/linkedPRState';
import { api, type Session } from '../../lib/api';
import { PR_METADATA_KEY } from '../../lib/prMetadataKey';
import { prWorkflowApi, type PRLink } from '../../lib/prWorkflowApi';
import { SidebarSessionRow } from './SidebarSessionRow';
import { SidebarSessionPreview, SidebarSessionPreviewGroup } from './SidebarSessionPreview';

vi.mock('../../lib/useCapabilities', () => ({ useMultiHost: () => false, usePlatformName: (id?: string) => id === 'opencode' ? 'OpenCode' : '' }));

const title = 'Refactor session sync to preserve unread state across worktrees';
const created = new Date(2026, 11, 1, 14, 32).getTime();
const updated = new Date(2026, 11, 1, 14, 53).getTime();
const lastMessage = updated - 240_000;

function renderRow(overrides: Partial<Session> = {}, { dirty = false, draft = false, syntheticDraft = false, active = true, client = new QueryClient() } = {}) {
  const session: Partial<Session> = {
    id: 'preview', platform: 'opencode', directory: '/projects/.worktrees/ocman/sync',
    title, status: 'done', timeCreated: created, timeUpdated: updated, lastMessageAt: lastMessage,
    branch: 'feat/session-sync', remoteId: 'r1', remoteName: 'studio-mini', stale: true, lastModel: 'anthropic/claude-sonnet-4-5', ...overrides,
  };
  render(<QueryClientProvider client={client}><MemoryRouter><SidebarSessionRow session={session as Session} active={active}
    activeDisplayStatus="busy" archiving={false} draft={draft} syntheticDraft={syntheticDraft}
    gitInfo={dirty ? { branch: 'feat/session-sync', dirty, ahead: 1, behind: 0 } : undefined}
    onNavigateToSession={vi.fn()} onArchiveSession={vi.fn()} onPinSession={vi.fn()} />
  </MemoryRouter></QueryClientProvider>);
  return screen.getByRole('button', { name: /Refactor session sync/ });
}

beforeEach(() => {
  vi.spyOn(prWorkflowApi, 'snapshot').mockResolvedValue({ pullRequests: [] });
  vi.spyOn(prWorkflowApi, 'metadata').mockResolvedValue({ pullRequests: [] });
});
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); });

it('copies the canonical session ID from the details popover', async () => {
  const id = 'ocm_00000000-0000-4000-8000-000000000001';
  const user = userEvent.setup();
  const row = renderRow({ id, remoteId: 'other-machine' });
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  await user.click(card.getByRole('button', { name: 'Copy session ID' }));
  expect(await navigator.clipboard.readText()).toBe(id);
  expect(screen.getByTestId('sidebar-session-preview')).toBeVisible();
});

it('stays open while a slow copy from the details popover is pending', async () => {
  const user = userEvent.setup();
  let finish!: () => void;
  vi.spyOn(navigator.clipboard, 'writeText').mockReturnValue(new Promise(resolve => { finish = resolve; }));
  const row = renderRow({ id: 'ocm_00000000-0000-4000-8000-000000000001' });
  act(() => row.focus());
  const copy = within(screen.getByTestId('sidebar-session-preview')).getByRole('button', { name: 'Copy session ID' });
  await user.click(copy);
  // Losing focus is reported asynchronously, so give it time to close the card.
  await act(() => new Promise(resolve => setTimeout(resolve, 50)));
  expect(screen.getByTestId('sidebar-session-preview')).toBeVisible();
  await act(async () => finish());
  expect(copy).toHaveAttribute('data-copy-state', 'copied');
});

it('hands off an open preview instantly and restores the dwell after dismissal', () => {
  vi.useFakeTimers();
  const session = { timeCreated: created } as Session;
  const details = { session, projectRoot: '/projects/ocman', status: 'done' as const, activityAt: updated, draft: false };
  render(<SidebarSessionPreviewGroup>
    <SidebarSessionPreview {...details} title="First session"><button>First row</button></SidebarSessionPreview>
    <SidebarSessionPreview {...details} title="Second session"><button>Second row</button></SidebarSessionPreview>
  </SidebarSessionPreviewGroup>);
  const first = screen.getByRole('button', { name: 'First row' });
  const second = screen.getByRole('button', { name: 'Second row' });
  act(() => first.focus());
  expect(screen.getByTestId('sidebar-session-preview')).toHaveTextContent('First session');

  fireEvent.pointerMove(second, { pointerType: 'touch' });
  expect(screen.getByTestId('sidebar-session-preview')).toHaveTextContent('First session');
  fireEvent.pointerMove(second, { pointerType: 'mouse' });
  expect(screen.getByTestId('sidebar-session-preview')).toHaveTextContent('Second session');

  fireEvent.keyDown(first, { key: 'Escape' });
  expect(screen.queryByTestId('sidebar-session-preview')).toBeNull();
  fireEvent.pointerMove(first, { pointerType: 'mouse' });
  act(() => vi.advanceTimersByTime(349));
  expect(screen.queryByTestId('sidebar-session-preview')).toBeNull();
  act(() => vi.advanceTimersByTime(1));
  expect(screen.getByTestId('sidebar-session-preview')).toHaveTextContent('First session');
});

it('waits for a 350 ms dwell and cancels short or touch hovers', () => {
  vi.useFakeTimers();
  vi.setSystemTime(updated);
  const row = renderRow();
  fireEvent.pointerMove(row, { pointerType: 'touch' });
  act(() => vi.advanceTimersByTime(350));
  expect(screen.queryByTestId('sidebar-session-preview')).toBeNull();

  fireEvent.pointerMove(row, { pointerType: 'mouse' });
  act(() => vi.advanceTimersByTime(349));
  expect(screen.queryByTestId('sidebar-session-preview')).toBeNull();
  fireEvent.pointerLeave(row);
  act(() => vi.advanceTimersByTime(1));
  expect(screen.queryByTestId('sidebar-session-preview')).toBeNull();

  fireEvent.pointerMove(row, { pointerType: 'mouse' });
  act(() => vi.advanceTimersByTime(350));
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(card.getByText(title)).toBeVisible();
  expect(card.getByText('Busy')).toBeVisible();
  expect(card.getByText('ocman')).toBeVisible();
  expect(card.getByText('feat/session-sync')).toBeVisible();
  expect(card.getByText('studio-mini (offline)')).toBeVisible();
  expect(card.getByText('Claude Sonnet 4.5').closest('dd')).toHaveTextContent('OpenCode · Claude Sonnet 4.5');
  expect(card.getByText('Claude Sonnet 4.5')).toHaveAttribute('title', 'anthropic/claude-sonnet-4-5');
  expect(card.getByText('Dec 1, 14:32')).toHaveAttribute('datetime', new Date(created).toISOString());
  expect(card.getByText('4m ago')).toHaveAttribute('datetime', new Date(lastMessage).toISOString());
  expect(card.getByText('(Dec 1, 14:49)')).toBeVisible();
});

it.each([false, true])('keeps the Git hint after the row dwell (previous row hover: %s)', (previousHover) => {
  vi.useFakeTimers();
  const row = renderRow({}, { dirty: true });
  if (previousHover) fireEvent.pointerMove(row, { pointerType: 'mouse' });
  const gitStatus = screen.getByRole('img', { name: /Uncommitted changes/ });
  fireEvent.pointerMove(gitStatus, { pointerType: 'mouse' });
  act(() => vi.advanceTimersByTime(300));
  expect(screen.getByRole('tooltip')).toHaveTextContent('Uncommitted changes');
  act(() => vi.advanceTimersByTime(50));
  expect(screen.getByRole('tooltip')).toHaveTextContent('Uncommitted changes');
});

it('opens immediately on row focus and dismisses on Escape without moving focus', () => {
  const row = renderRow({ directory: '', branch: undefined, timeCreated: 0, remoteId: 'local', remoteName: undefined, stale: false, lastModel: undefined }, { draft: true });
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(card.getByText('Local')).toBeVisible();
  expect(card.getByText('OpenCode')).toBeVisible();
  expect(card.getByText('Unsent draft')).toBeVisible();
  expect(card.getByText('Started')).toBeVisible();
  expect(card.getAllByText('—')).toHaveLength(3);
  fireEvent.keyDown(row, { key: 'Escape' });
  expect(screen.queryByTestId('sidebar-session-preview')).toBeNull();
  expect(row).toHaveFocus();
  act(() => screen.getByRole('button', { name: 'Pin session' }).focus());
  expect(screen.queryByTestId('sidebar-session-preview')).toBeNull();
});

it.each([false, true])('shows session details before loading linked PRs (unsent follow-up: %s)', async (draft) => {
  let resolve!: (value: { pullRequests: PRLink[] }) => void;
  vi.mocked(prWorkflowApi.snapshot).mockReturnValue(new Promise(res => { resolve = res; }));
  const row = renderRow({ platform: 'r-box:opencode' }, { draft });
  expect(prWorkflowApi.snapshot).not.toHaveBeenCalled();

  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(card.getByText(title)).toBeVisible();
  expect(card.getByText('Loading pull requests…')).toBeVisible();
  expect(prWorkflowApi.snapshot).toHaveBeenCalledExactlyOnceWith('preview', 'r-box:opencode', expect.any(AbortSignal));
  act(() => screen.getByRole('button', { name: 'Pin session' }).focus());
  expect(prWorkflowApi.snapshot).toHaveBeenCalledOnce();
  expect(vi.mocked(prWorkflowApi.snapshot).mock.calls[0][2].aborted).toBe(false);

  const statuses = ['merged', 'open', 'draft', 'closed', 'open'] as const;
  const pullRequests = statuses.map((status, index) => ({
    number: 42 + index, pr: { title: `PR title ${42 + index}`, status }, remote: { host: 'code.example.com', repo: 'team/repo' },
  }) as PRLink);
  resolve({ pullRequests });
  expect(await card.findByText('#42 PR title 42')).toBeVisible();
  expect(await card.findByText('Linked pull requests (last known)')).toBeVisible();
  const items = card.getAllByRole('listitem');
  // Sorted by status with merged last; linked order holds within a status.
  expect(items.map(item => within(item).getByText(/^#\d+/).textContent)).toEqual(
    ['#43 PR title 43', '#46 PR title 46', '#44 PR title 44', '#45 PR title 45', '#42 PR title 42']);
  for (const [index, status] of ['Open', 'Open', 'Draft', 'Closed', 'Merged'].entries()) {
    expect(within(items[index]).getByRole('img', { name: `PR status: ${status}, Last known` })).toHaveTextContent('?');
  }
  expect(items).toHaveLength(statuses.length);
  expect(card.getByText('#46 PR title 46')).toBeVisible();
  expect(card.queryByText(/more in the session/)).toBeNull();
  expect(prWorkflowApi.metadata).toHaveBeenCalledExactlyOnceWith('preview', 'r-box:opencode', expect.any(AbortSignal));
  expect(card.queryByText('Loading pull requests…')).toBeNull();
});

it('omits the PR section when the session has no linked pull requests', async () => {
  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(card.getByText('Loading pull requests…')).toBeVisible();
  await waitFor(() => expect(card.queryByText(/Linked pull requests/)).toBeNull());
  expect(prWorkflowApi.metadata).not.toHaveBeenCalled();
  expect(card.getByText(title)).toBeVisible();
});

const savedLink = {
  number: 42, pr: { title: 'Ship the fix', status: 'open', url: 'https://code.example.com/team/repo/pulls/42' },
  remote: { host: 'code.example.com', repo: 'team/repo' },
} as PRLink;

it('shows a skeleton instead of a cached open status until the live status arrives', async () => {
  const client = new QueryClient();
  const saved = { ...savedLink, remoteId: 'local', sessionId: 'preview', platform: 'opencode' };
  beginLinkedPRRead(client)([saved]);
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [saved] });
  let finish!: (value: { pullRequests: PRLink[] }) => void;
  vi.mocked(prWorkflowApi.metadata).mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  const row = renderRow({}, { client });
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  await card.findByRole('link', { name: '#42 Ship the fix' });
  expect(card.getByRole('listitem')).toHaveAttribute('aria-busy', 'true');
  expect(card.queryByRole('img', { name: /PR status:/ })).toBeNull();
  expect(card.queryByText('Open')).toBeNull();
  expect(card.getByText('Linked pull requests', { exact: true })).toBeVisible();

  await act(async () => finish({ pullRequests: [{ ...saved, pr: { ...saved.pr, status: 'merged' } }] }));
  expect(await card.findByRole('img', { name: 'PR status: Merged' })).toBeVisible();
  expect(card.getByRole('listitem')).not.toHaveAttribute('aria-busy');
});

it('shows last-known statuses instead of skeletons when the live read is paused offline', async () => {
  const client = new QueryClient();
  const saved = { ...savedLink, remoteId: 'local', sessionId: 'preview', platform: 'opencode' };
  client.setQueryData(['sidebar-session-preview-prs', 'opencode', 'preview'], { pullRequests: [saved] });
  beginLinkedPRRead(client)([saved]);
  onlineManager.setOnline(false);
  try {
    const row = renderRow({}, { client });
    act(() => row.focus());
    const card = within(screen.getByTestId('sidebar-session-preview'));
    expect(await card.findByRole('img', { name: 'PR status: Open, Last known' })).toBeVisible();
    expect(card.getByRole('listitem')).not.toHaveAttribute('aria-busy');
    expect(card.getByText('Linked pull requests (last known)')).toBeVisible();
    expect(prWorkflowApi.metadata).not.toHaveBeenCalled();
  } finally {
    onlineManager.setOnline(true);
  }
});

it('shares a merged status across sessions even when an older preview response arrives late', async () => {
  const client = new QueryClient();
  const saved = { ...savedLink, remoteId: 'local', sessionId: 'preview', platform: 'opencode' };
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [saved] });
  let finish!: (value: { pullRequests: PRLink[] }) => void;
  vi.mocked(prWorkflowApi.metadata).mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
  const row = renderRow({}, { client });
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  await card.findByRole('link');
  const other = { ...saved, sessionId: 'another' };
  vi.spyOn(prWorkflowApi, 'links').mockResolvedValue({ pullRequests: [other] });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [{ ...other, pr: { ...other.pr, status: 'merged' } }] });
  render(<QueryClientProvider client={client}><ConfirmContext.Provider value={vi.fn()}>
    <SessionPullRequests sessionId="another" platform="opencode" />
  </ConfirmContext.Provider></QueryClientProvider>);
  await screen.findByRole('region', { name: 'Merged PRs' });
  expect(await card.findByRole('img', { name: 'PR status: Merged, Last known' })).toBeVisible();
  await act(async () => finish({ pullRequests: [saved] }));
  expect(await card.findByRole('img', { name: 'PR status: Merged' })).toBeVisible();
});

it('labels a merged PR in the popover without requesting PR checks', async () => {
  const link: PRLink = { ...savedLink, pr: { ...savedLink.pr, status: 'merged', headSha: 'merged-sha' } };
  const checks = vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'failure', checks: [] });
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [link] });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [link] });

  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByText('Merged')).toBeVisible();
  expect(checks).not.toHaveBeenCalled();
});

it('shows the same running PR checks in the popover and sidebar', async () => {
  const link = { ...savedLink, platform: 'opencode', sessionId: 'preview', pr: { ...savedLink.pr, headSha: 'pending-sha' } };
  vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'pending', checks: [] });
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [savedLink] });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [link] });
  const sidebar = render(<LinkedPRStatus link={link} />);
  const status = 'PR status: Open, Checks running';
  expect(await within(sidebar.container).findByRole('img', { name: status })).toBeVisible();

  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByRole('img', { name: status })).toHaveAttribute('data-pr-tone', 'pending');
  expect(card.getByText('Open')).toBeVisible();
  expect(card.queryByText('Checks running')).not.toBeInTheDocument();
  expect(prWorkflowApi.checks).toHaveBeenCalledOnce();
});

it('shows a stale PR as last known without loading checks until the backend refresh arrives', async () => {
  const link: PRLink = { ...savedLink, platform: 'opencode', sessionId: 'preview', stale: true, pr: { ...savedLink.pr, headSha: 'stale-head' } };
  const checks = vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'success', checks: [] });
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [link] });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [link] });

  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  const badge = await card.findByRole('img', { name: 'PR status: Open, Last known' });
  expect(badge).toHaveTextContent('?');
  expect(badge).toHaveAttribute('data-pr-tone', 'unverified');
  expect(checks).not.toHaveBeenCalled();
});

it('keeps the popover badge neutral until the first checks arrive', async () => {
  const link = { ...savedLink, platform: 'opencode', sessionId: 'preview', pr: { ...savedLink.pr, headSha: 'slow-sha' } };
  let finish!: (value: Awaited<ReturnType<typeof prWorkflowApi.checks>>) => void;
  vi.spyOn(prWorkflowApi, 'checks').mockReturnValue(new Promise(resolve => { finish = resolve; }));
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [link] });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [link] });

  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByRole('img', { name: 'PR status: Open, Loading checks' })).toHaveAttribute('data-pr-tone', 'unverified');
  await waitFor(() => expect(prWorkflowApi.checks).toHaveBeenCalled());
  await act(async () => finish({ state: 'failure', checks: [] }));
  expect(await card.findByRole('img', { name: 'PR status: Open, Some checks failed' })).toHaveAttribute('data-pr-tone', 'failure');
});

it('waits for the current PR head before loading checks and cancels on close', async () => {
  const saved = { ...savedLink, platform: 'opencode', sessionId: 'preview', pr: { ...savedLink.pr, headSha: 'old-head' } };
  const current = { ...saved, pr: { ...saved.pr, headSha: 'new-head' } };
  const checks = vi.spyOn(prWorkflowApi, 'checks').mockReturnValue(new Promise(() => {}));
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [saved] });
  let resolve!: (value: { pullRequests: PRLink[] }) => void;
  vi.mocked(prWorkflowApi.metadata).mockReturnValue(new Promise(res => { resolve = res; }));
  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByText('Linked pull requests', { exact: true })).toBeVisible();
  expect(checks).not.toHaveBeenCalled();

  resolve({ pullRequests: [current] });
  await waitFor(() => expect(checks).toHaveBeenCalledExactlyOnceWith(current, expect.any(AbortSignal), false));
  const signal = checks.mock.calls[0][1];
  expect(signal.aborted).toBe(false);
  fireEvent.keyDown(row, { key: 'Escape' });
  expect(signal.aborted).toBe(true);
});

it('hides cached passing checks when only saved PR metadata is available', async () => {
  const link = { ...savedLink, platform: 'opencode', sessionId: 'preview', pr: { ...savedLink.pr, headSha: 'saved-passing-head' } };
  const checks = vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'success', checks: [{ name: 'CI', state: 'success' }] });
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [link] });
  vi.mocked(prWorkflowApi.metadata).mockRejectedValue(new Error('offline'));
  const sidebar = render(<LinkedPRStatus link={link} />);
  expect(await within(sidebar.container).findByText('All checks passed')).toBeVisible();
  sidebar.unmount();

  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByText('Pull request status may be outdated.')).toBeVisible();
  expect(card.getByRole('img', { name: 'PR status: Open, Last known' })).toHaveTextContent('?');
  expect(card.queryByText('All checks passed')).not.toBeInTheDocument();
  expect(checks).toHaveBeenCalledOnce();
});

it('re-reads metadata on reopen before polling checks for the current head', async () => {
  const first = { ...savedLink, platform: 'opencode', sessionId: 'preview', pr: { ...savedLink.pr, headSha: 'reopen-old-head' } };
  const next = { ...first, pr: { ...first.pr, headSha: 'reopen-new-head' } };
  const checks = vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'pending', checks: [] });
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [first] });
  let resolve!: (value: { pullRequests: PRLink[] }) => void;
  vi.mocked(prWorkflowApi.metadata).mockResolvedValueOnce({ pullRequests: [first] })
    .mockReturnValue(new Promise(res => { resolve = res; }));
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: 10_000 } } });
  const row = renderRow({}, { client });
  act(() => row.focus());
  const card = () => within(screen.getByTestId('sidebar-session-preview'));
  expect(await card().findByRole('img', { name: 'PR status: Open, Checks running' })).toBeVisible();
  fireEvent.keyDown(row, { key: 'Escape' });
  expect(screen.queryByTestId('sidebar-session-preview')).not.toBeInTheDocument();

  const now = Date.now();
  vi.spyOn(Date, 'now').mockReturnValue(now + 6000);
  act(() => { row.blur(); row.focus(); });
  expect(prWorkflowApi.metadata).toHaveBeenCalledTimes(2);
  // The backend decides how fresh a read must be; the popup never forces a live forge read.
  expect(vi.mocked(prWorkflowApi.metadata).mock.calls.every(call => !call[4])).toBe(true);
  expect(checks).toHaveBeenCalledOnce();
  expect(card().getByText('Linked pull requests', { exact: true })).toBeVisible();
  expect(card().queryByRole('img', { name: 'PR status: Open, Checks running' })).not.toBeInTheDocument();

  resolve({ pullRequests: [next] });
  expect(await card().findByRole('img', { name: 'PR status: Open, Checks running' })).toBeVisible();
  expect(checks.mock.calls.map(([link]) => link.pr.headSha)).toEqual([first.pr.headSha, next.pr.headSha]);
});

it('lists every linked PR but polls CI only for rows visible in the scroll list', async () => {
  const observers: { el: Element; root: Element | null; notify: (visible: boolean) => void }[] = [];
  vi.stubGlobal('IntersectionObserver', class {
    callback: (entries: { isIntersecting: boolean }[]) => void;
    root: Element | null;
    constructor(callback: (entries: { isIntersecting: boolean }[]) => void, options: { root: Element | null }) {
      this.callback = callback;
      this.root = options.root;
    }
    observe(el: Element) { observers.push({ el, root: this.root, notify: v => this.callback([{ isIntersecting: v }]) }); }
    disconnect() {}
  });
  const links = Array.from({ length: 11 }, (_, i) => ({
    ...savedLink, number: 100 + i, platform: 'opencode', sessionId: 'preview',
    pr: { ...savedLink.pr, title: `PR ${100 + i}`, url: `https://code.example.com/team/repo/pulls/${100 + i}`, headSha: `scroll-head-${i}` },
  }));
  const checks = vi.spyOn(prWorkflowApi, 'checks').mockResolvedValue({ state: 'success', checks: [] });
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: links });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: links });
  try {
    const row = renderRow();
    act(() => row.focus());
    const card = within(screen.getByTestId('sidebar-session-preview'));
    expect(await card.findByRole('link', { name: '#110 PR 110' })).toBeInTheDocument();
    expect(card.queryByText(/more in the session/)).toBeNull();
    const rows = card.getAllByRole('listitem');
    expect(rows).toHaveLength(11);
    await waitFor(() => expect(observers).toHaveLength(11));
    expect(observers.every(o => o.root === rows[0].parentElement)).toBe(true);

    await act(async () => observers.slice(0, 10).forEach(o => o.notify(true)));
    await act(async () => observers[10].notify(false));
    await waitFor(() => expect(checks).toHaveBeenCalledTimes(10));
    expect(checks.mock.calls.map(([link]) => link.number)).not.toContain(110);

    await act(async () => observers[10].notify(true));
    await waitFor(() => expect(checks.mock.calls.map(([link]) => link.number)).toContain(110));
  } finally {
    vi.unstubAllGlobals();
  }
});

it.each(['stale', 'limited', 'error'] as const)('uses ? when CI is %s', async (mode) => {
  const link = { ...savedLink, platform: 'opencode', sessionId: 'preview', pr: { ...savedLink.pr, headSha: `ci-${mode}-head` } };
  const checks = vi.spyOn(prWorkflowApi, 'checks');
  if (mode === 'error') checks.mockRejectedValue(new Error('offline'));
  else checks.mockResolvedValue({ state: 'success', checks: [], rateLimit: { limited: mode === 'limited', stale: mode === 'stale' } });
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [link] });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [link] });
  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  await card.findByText('Linked pull requests', { exact: true });
  expect(await card.findByRole('img', { name: 'PR status: Open, Checks unverified' })).toHaveTextContent('?');
  expect(card.queryByText('All checks passed')).not.toBeInTheDocument();
});

it.each(['open', 'merged'] as const)('shows the saved %s link before the preview status arrives', async status => {
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [{ ...savedLink, pr: { ...savedLink.pr, status } }] });
  let resolve!: (value: { pullRequests: PRLink[] }) => void;
  vi.mocked(prWorkflowApi.metadata).mockReturnValue(new Promise(res => { resolve = res; }));
  const row = renderRow({ platform: 'r-box:opencode' });
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  const link = await card.findByRole('link', { name: '#42 Ship the fix' });
  expect(link).toHaveAttribute('href', savedLink.pr.url);
  expect(link).toHaveAttribute('target', '_blank');
  expect(card.queryByRole('img', { name: /PR status:/ })).toBeNull();
  expect(card.getByText('Linked pull requests', { exact: true })).toBeVisible();
  expect(prWorkflowApi.metadata).toHaveBeenCalledExactlyOnceWith('preview', 'r-box:opencode', expect.any(AbortSignal));

  act(() => link.focus());
  expect(link).toHaveFocus();
  resolve({ pullRequests: [{ ...savedLink, lastError: 'Older watch failure', pr: { ...savedLink.pr, status: 'merged' } }] });
  expect(await card.findByRole('img', { name: 'PR status: Merged' })).toBeVisible();
  expect(card.getByText('Linked pull requests', { exact: true })).toBeVisible();
  fireEvent.keyDown(link, { key: 'Escape' });
  expect(row).toHaveFocus();
  expect(screen.queryByTestId('sidebar-session-preview')).toBeNull();
});

it('uses the saved link instead of cached metadata when a refetch fails', async () => {
  const client = new QueryClient();
  client.setQueryData([PR_METADATA_KEY, 'opencode', 'preview', ['code.example.com/team/repo#42']], { pullRequests: [savedLink] });
  const merged = { ...savedLink, pr: { ...savedLink.pr, status: 'merged', title: 'Saved merged PR' } } as PRLink;
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [merged] });
  vi.mocked(prWorkflowApi.metadata).mockRejectedValue(new Error('offline'));
  const row = renderRow({}, { client });
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByText('Pull request status may be outdated.')).toBeVisible();
  expect(card.getByRole('link', { name: '#42 Saved merged PR' })).toBeVisible();
  expect(card.getByRole('img', { name: 'PR status: Merged, Last known' })).toHaveTextContent('?');
});

it('keeps saved PRs visible and marks them outdated when metadata fails', async () => {
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [savedLink] });
  vi.mocked(prWorkflowApi.metadata).mockRejectedValue(new Error('offline'));
  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByText('Pull request status may be outdated.')).toBeVisible();
  expect(card.getByRole('link', { name: '#42 Ship the fix' })).toBeVisible();
  expect(card.getByRole('img', { name: 'PR status: Open, Last known' })).toHaveTextContent('?');
});

it('marks a warm per-PR fallback as outdated without polling its old head', async () => {
  const client = new QueryClient();
  const cached = { ...savedLink, pr: { ...savedLink.pr, headSha: 'old' } };
  beginLinkedPRRead(client)([cached]);
  const checks = vi.spyOn(prWorkflowApi, 'checks').mockReturnValue(new Promise(() => {}));
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [savedLink] });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [{ ...savedLink, metadataUnavailable: true }] });
  const row = renderRow({}, { client });
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByText('Pull request status may be outdated.')).toBeVisible();
  expect(card.getByRole('img', { name: 'PR status: Open, Last known' })).toBeVisible();
  expect(checks).not.toHaveBeenCalled();
});

it('marks a per-PR fallback as outdated and does not link a non-web URL', async () => {
  const link = { ...savedLink, pr: { ...savedLink.pr, url: 'file:///local' } };
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [link] });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValue({ pullRequests: [{ ...link, metadataUnavailable: true }] });
  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByText('Pull request status may be outdated.')).toBeVisible();
  expect(card.getByText('#42 Ship the fix')).toBeVisible();
  expect(card.queryByRole('link')).toBeNull();
});

it('cancels the metadata request when the preview closes', async () => {
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [savedLink] });
  vi.mocked(prWorkflowApi.metadata).mockReturnValue(new Promise(() => {}));
  const row = renderRow();
  act(() => row.focus());
  await waitFor(() => expect(prWorkflowApi.metadata).toHaveBeenCalledOnce());
  const signal = vi.mocked(prWorkflowApi.metadata).mock.calls[0][2];
  expect(signal?.aborted).toBe(false);
  fireEvent.keyDown(row, { key: 'Escape' });
  expect(signal?.aborted).toBe(true);
});

it('cancels the PR request when the preview closes', () => {
  vi.mocked(prWorkflowApi.snapshot).mockReturnValue(new Promise(() => {}));
  const row = renderRow();
  act(() => row.focus());
  const signal = vi.mocked(prWorkflowApi.snapshot).mock.calls[0][2];
  expect(signal?.aborted).toBe(false);
  fireEvent.keyDown(row, { key: 'Escape' });
  expect(signal?.aborted).toBe(true);
});

it('keeps session details visible when PRs are unavailable', async () => {
  vi.mocked(prWorkflowApi.snapshot).mockRejectedValue(new Error('offline'));
  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByText('Pull requests unavailable.')).toBeVisible();
  expect(card.getByText(title)).toBeVisible();
});

it('explains when the owner does not support PR snapshots without requesting metadata', async () => {
  vi.mocked(prWorkflowApi.snapshot).mockResolvedValue({ pullRequests: [], snapshotStatus: 'unsupported' });
  const row = renderRow();
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(await card.findByText('The session owner does not support linked PR snapshots.')).toBeVisible();
  expect(prWorkflowApi.metadata).not.toHaveBeenCalled();
});

it.each(['linked', 'empty', 'unsupported', 'offline'] as const)('refreshes an open syncing preview until the snapshot is %s', async (outcome) => {
  vi.useFakeTimers();
  const snapshot = vi.mocked(prWorkflowApi.snapshot);
  snapshot.mockResolvedValueOnce({ pullRequests: [], snapshotStatus: 'pending' });
  if (outcome === 'offline') snapshot.mockRejectedValueOnce(new Error('offline'));
  else snapshot.mockResolvedValueOnce({ pullRequests: outcome === 'linked' ? [savedLink] : [], snapshotStatus: outcome === 'unsupported' ? 'unsupported' : undefined });
  const row = renderRow({ stale: false });
  act(() => row.focus());
  await act(() => vi.advanceTimersByTimeAsync(10));
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(card.getByText('Syncing linked pull requests…')).toBeVisible();
  expect(prWorkflowApi.metadata).not.toHaveBeenCalled();
  await act(() => vi.advanceTimersByTimeAsync(5_100));
  expect(card.queryByText('Syncing linked pull requests…')).toBeNull();
  if (outcome === 'linked') expect(card.getByRole('link', { name: '#42 Ship the fix' })).toBeVisible();
  if (outcome === 'offline') expect(card.getByText('Pull requests unavailable.')).toBeVisible();
  if (outcome === 'unsupported') expect(card.getByText('The session owner does not support linked PR snapshots.')).toBeVisible();
  if (outcome === 'empty') expect(card.queryByText('Linked pull requests')).toBeNull();
  await act(() => vi.advanceTimersByTimeAsync(5_100));
  expect(snapshot).toHaveBeenCalledTimes(2);
});

it('reconciles a fresh cached list if metadata discovers the hub is syncing again', async () => {
  vi.useFakeTimers();
  const client = new QueryClient({ defaultOptions: { queries: { staleTime: 60_000 } } });
  client.setQueryData(['sidebar-session-preview-prs', 'opencode', 'preview'], { pullRequests: [savedLink] });
  vi.mocked(prWorkflowApi.metadata).mockResolvedValueOnce({ pullRequests: [], snapshotStatus: 'pending' });
  const snapshot = vi.mocked(prWorkflowApi.snapshot);
  snapshot.mockResolvedValueOnce({ pullRequests: [], snapshotStatus: 'pending' });
  const row = renderRow({ stale: false }, { client });
  act(() => row.focus());
  await act(() => vi.advanceTimersByTimeAsync(10));
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(prWorkflowApi.metadata).toHaveBeenCalledOnce();
  expect(snapshot).toHaveBeenCalledOnce();
  expect(card.getByText('Syncing linked pull requests…')).toBeVisible();
  await act(() => vi.advanceTimersByTimeAsync(5_100));
  expect(card.queryByText('Syncing linked pull requests…')).toBeNull();
  expect(card.queryByText('#42 Ship the fix')).toBeNull();
  await act(() => vi.advanceTimersByTimeAsync(5_100));
  expect(snapshot).toHaveBeenCalledTimes(2);
});

it('labels a prepared draft timestamp as creation, not start', () => {
  const row = renderRow({}, { draft: true, syntheticDraft: true });
  act(() => row.focus());
  const card = within(screen.getByTestId('sidebar-session-preview'));
  expect(card.getByText('Draft created')).toBeVisible();
  expect(card.queryByText('Started')).toBeNull();
  expect(card.getByText(/Dec 1, (?:2026, )?14:32/)).toBeVisible();
  expect(prWorkflowApi.snapshot).not.toHaveBeenCalled();
});

it('still prefetches an inactive session when the pointer moves from its Git hint to its title', async () => {
  vi.useFakeTimers();
  const prefetch = vi.spyOn(api, 'session').mockRejectedValue(new Error('offline'));
  const row = renderRow({}, { dirty: true, active: false });
  const gitStatus = screen.getByRole('img', { name: /Uncommitted changes/ });
  fireEvent.pointerOver(gitStatus, { pointerType: 'mouse' });
  fireEvent.pointerMove(gitStatus, { pointerType: 'mouse' });
  fireEvent.pointerMove(within(row).getByText(title), { pointerType: 'mouse' });
  await act(() => vi.advanceTimersByTimeAsync(150));
  expect(prefetch).toHaveBeenCalledWith('preview', 30, 0, undefined, undefined, true);
});
