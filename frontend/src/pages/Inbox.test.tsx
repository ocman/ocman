// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom';
import { vi, describe, it, expect, beforeEach } from 'vitest';
import { APIError, api, type InboxItem } from '../lib/api';
import { useArchivedInboxRefresh } from '../lib/inboxQueries';
import { useShortcutDispatcher } from '../lib/shortcutRegistry';
import { Inbox } from './Inbox';
import { useBetaFeatures } from '../lib/betaFeatures';

beforeEach(() => useBetaFeatures.setState({ factory: true }));

/** Routes keydown events to registered shortcuts, as App does. */
function Shortcuts() {
  useShortcutDispatcher();
  return null;
}

const items = [{ id: '1', title: 'Build **finished**', body: 'See [details](https://example.com).', createdAt: Date.now(), remoteId: 'local', category: 'general' as const }, { id: '2', title: 'Remote note', body: 'body', createdAt: Date.now() - 1_000, readAt: Date.now(), remoteId: 'laptop', category: 'factory' as const }];

function Location() {
  const location = useLocation();
  const navigate = useNavigate();
  return <><div aria-label="Current URL">{location.pathname}{location.search}</div><button onClick={() => navigate(-1)}>History back</button></>;
}

function renderInbox(url = '/inbox') {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return { client, ...render(<QueryClientProvider client={client}><MemoryRouter initialEntries={[url]}><Location /><Shortcuts /><Inbox /></MemoryRouter></QueryClientProvider>) };
}

function inboxAction(name: string) {
  const toggle = screen.getByLabelText('Inbox actions');
  if (!toggle.closest('details')?.open) fireEvent.click(toggle);
  return screen.getByRole('button', { name });
}

function statusFilter(name: string) {
  return within(screen.getByRole('radiogroup', { name: 'Message status' })).getByRole('radio', { name });
}

describe('Inbox', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.spyOn(api, 'inbox').mockResolvedValue({ items, unreadTotal: 1 });
    vi.spyOn(api, 'archivedInbox').mockResolvedValue({ items: [], unreadTotal: 0 });
    vi.spyOn(api, 'markInboxItemRead').mockResolvedValue(undefined);
    vi.spyOn(api, 'markInboxItemUnread').mockResolvedValue(undefined);
    vi.spyOn(api, 'pinInboxItem').mockResolvedValue(undefined);
    vi.spyOn(api, 'respondPermission').mockResolvedValue(undefined);
    vi.spyOn(api, 'archiveInboxItems').mockResolvedValue(undefined);
  });

  it('hides disabled Factory messages, deep links and filters and restores them on opt-in', async () => {
    useBetaFeatures.setState({ factory: false });
    renderInbox('/inbox?category=factory&item=laptop%3A2');
    await screen.findByRole('button', { name: /Build \*\*finished\*\*/ });
    expect(screen.queryByRole('radio', { name: 'Factory' })).not.toBeInTheDocument();
    expect(screen.queryByText('Remote note')).not.toBeInTheDocument();
    expect(api.markInboxItemRead).not.toHaveBeenCalled();
    act(() => useBetaFeatures.setState({ factory: true }));
    expect(await screen.findByRole('heading', { name: 'Remote note' })).toBeInTheDocument();
    expect(screen.getByRole('radio', { name: 'Factory' })).toBeChecked();
  });

  it('resolves an owner-qualified MCP link on the emitting dashboard', async () => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [items[0], { ...items[1], id: '1' }], localInstanceId: 'owner-box', unreadTotal: 1 });
    renderInbox('/inbox?item=owner-box%3A1');
    expect(await screen.findByRole('heading', { name: /Build/ })).toBeVisible();
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('1', 'local'));
  });

  it('middle-click archives another message without opening it and ignores right-click', async () => {
    renderInbox();
    await screen.findByRole('heading', { name: 'Build finished' });
    const other = screen.getByRole('button', { name: /Remote note/ });
    fireEvent(other, new MouseEvent('auxclick', { bubbles: true, button: 2 }));
    expect(api.archiveInboxItems).not.toHaveBeenCalled();
    const down = new MouseEvent('mousedown', { bubbles: true, cancelable: true, button: 1 });
    fireEvent(other, down);
    expect(down.defaultPrevented).toBe(true);
    fireEvent(other, new MouseEvent('auxclick', { bubbles: true, button: 1 }));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledWith([{ id: '2', remoteId: 'laptop' }]));
    expect(screen.getByRole('heading', { name: 'Build finished' })).toBeInTheDocument();
  });

  it('pins and unpins a message from its row', async () => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [{ ...items[0], pinned: false }, { ...items[1], pinned: true, pinnedAt: Date.now() }], unreadTotal: 1 });
    renderInbox();
    const first = (await screen.findByRole('button', { name: /Build.*finished/ })).closest('article')!;
    fireEvent.click(within(first).getByRole('button', { name: 'Pin message' }));
    await waitFor(() => expect(api.pinInboxItem).toHaveBeenCalledWith('1', 'local', true));
    const second = screen.getByRole('button', { name: /Remote note/ }).closest('article')!;
    fireEvent.click(within(second).getByRole('button', { name: 'Unpin message' }));
    await waitFor(() => expect(api.pinInboxItem).toHaveBeenCalledWith('2', 'laptop', false));
  });

  it('keeps the actions menu open on a focusless click inside and closes it on an outside click', async () => {
    renderInbox();
    const menu = screen.getByLabelText('Inbox actions').closest('details')!;
    menu.open = true;
    // Safari: clicking a menu button blurs the summary without a relatedTarget.
    fireEvent.blur(menu.querySelector('summary')!, { relatedTarget: null });
    expect(menu.open).toBe(true);
    fireEvent.mouseDown(document.body);
    expect(menu.open).toBe(false);
  });

  it('archives only the read items the filters show', async () => {
    const readPrimary = { ...items[0], id: '3', title: 'Read primary', readAt: Date.now() };
    vi.mocked(api.inbox).mockResolvedValue({ items: [...items, readPrimary], unreadTotal: 1 });
    renderInbox();
    await screen.findByText('Remote note');
    fireEvent.click(screen.getByRole('radio', { name: 'Factory' }));
    fireEvent.click(inboxAction('Archive all read'));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledWith([{ id: '2', remoteId: 'laptop' }]));
  });

  it('switches messages, returns to the list, and clears the reader when filtering', async () => {
    renderInbox();
    fireEvent.click(await screen.findByRole('button', { name: /Build.*finished/ }));
    fireEvent.click(screen.getByRole('button', { name: /Remote note/ }));
    const reader = screen.getByRole('region', { name: 'Message body' });
    expect(within(reader).getByRole('heading', { name: 'Remote note' })).toBeInTheDocument();
    expect(within(reader).queryByRole('link', { name: 'details' })).not.toBeInTheDocument();
    expect(api.markInboxItemRead).not.toHaveBeenCalledWith('2', 'laptop');
    fireEvent.click(screen.getByRole('button', { name: 'Back to messages' }));
    expect(within(reader).getByText('Select a message')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /Remote note/ }));
    fireEvent.click(statusFilter('Unread'));
    expect(within(reader).getByText('Select a message')).toBeInTheDocument();
  });

  it('archives the last message and opens the message above', async () => {
    renderInbox();
    fireEvent.click(await screen.findByRole('button', { name: /Remote note/ }));
    vi.mocked(api.inbox).mockResolvedValue({ items: [items[0]], unreadTotal: 1 });
    fireEvent.click(screen.getByRole('button', { name: 'Archive message' }));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledWith([{ id: '2', remoteId: 'laptop' }]));
    await screen.findByRole('heading', { name: 'Build finished' });
  });

  it.each(['row', 'reader', 'keyboard'])('opens the next filtered message when archiving through %s', async (action) => {
    const next = { ...items[0], id: '3', title: 'Build next', body: 'Next body' };
    vi.mocked(api.inbox).mockResolvedValue({ items: [...items, next], unreadTotal: 2 });
    renderInbox();
    await screen.findByRole('button', { name: /Build.*finished/ });
    fireEvent.click(screen.getByRole('radio', { name: 'Primary' }));
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search inbox' }), { target: { value: 'Build' } });
    const first = await screen.findByRole('button', { name: /Build.*finished/ });
    fireEvent.click(first);
    vi.mocked(api.markInboxItemRead).mockClear();
    if (action === 'row') fireEvent.click(within(first.closest('article')!).getByRole('button', { name: 'Archive' }));
    else if (action === 'reader') fireEvent.click(screen.getByRole('button', { name: 'Archive message' }));
    else fireEvent.keyDown(document.body, { code: 'Delete', key: 'Delete' });
    await screen.findByRole('heading', { name: 'Build next' });
    expect(screen.getByRole('button', { name: /Build next/ })).toHaveAttribute('aria-current', 'true');
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('3', 'local'));
  });

  it('uses the unread filter even when reading hides the current row', async () => {
    const next = { ...items[0], id: '3', title: 'Unread next' };
    let currentItems: InboxItem[] = [...items, next];
    vi.mocked(api.inbox).mockImplementation(async () => ({ items: currentItems, unreadTotal: 2 }));
    vi.mocked(api.markInboxItemRead).mockImplementation(async (id) => {
      currentItems = currentItems.map((item) => item.id === id ? { ...item, readAt: Date.now() } : item);
    });
    renderInbox();
    await screen.findByRole('heading', { name: 'Build finished' });
    fireEvent.click(statusFilter('Unread'));
    fireEvent.click(await screen.findByRole('button', { name: /Unread next/ }));
    await waitFor(() => expect(screen.queryByRole('button', { name: /Unread next/ })).toBeNull());
    fireEvent.click(screen.getByRole('button', { name: 'Archive message' }));
    await screen.findByText('Select a message');
    expect(screen.queryByRole('heading', { name: 'Remote note' })).toBeNull();
  });

  it('keeps matching IDs from different sources independent and allows deselection', async () => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [items[0], { ...items[1], id: '1' }], unreadTotal: 1 });
    renderInbox();
    const first = await screen.findByRole('checkbox', { name: /Build/ });
    fireEvent.click(first);
    fireEvent.click(first);
    expect(inboxAction('Archive selected')).toBeDisabled();
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Remote note' }));
    fireEvent.click(inboxAction('Archive selected (1)'));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledWith([{ id: '1', remoteId: 'laptop' }]));
  });

  it('does not show filtered empty results on an Inbox error, but offers to clear filters after retry succeeds', async () => {
    vi.mocked(api.inbox).mockRejectedValue(new Error('offline'));
    renderInbox('/inbox?status=unread&category=general&q=Build&owner=laptop');
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not load inbox.');
    expect(screen.queryByText('No messages match these filters.')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Clear filters' })).not.toBeInTheDocument();

    vi.mocked(api.inbox).mockResolvedValue({ items: [], unreadTotal: 0 });
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Clear filters' }));
    expect(screen.getByLabelText('Current URL')).toHaveTextContent(/^\/inbox\?owner=laptop$/);
    expect(screen.getByText('Your inbox is empty.')).toBeInTheDocument();
  });

  it.each(['reader', 'keyboard'])('reports read and archive failures while keeping the message open through %s', async (action) => {
    vi.mocked(api.markInboxItemRead).mockRejectedValue(new Error('offline'));
    vi.mocked(api.archiveInboxItems).mockRejectedValue(new Error('offline'));
    renderInbox();
    fireEvent.click(await screen.findByRole('button', { name: /Build.*finished/ }));
    await screen.findByText('Could not mark the message as read. Open it again to retry.');
    if (action === 'reader') fireEvent.click(screen.getByRole('button', { name: 'Archive message' }));
    else fireEvent.keyDown(document.body, { code: 'Delete', key: 'Delete' });
    await screen.findByText('Could not archive messages. Please try again.');
    expect(screen.getByRole('link', { name: 'details' })).toBeInTheDocument();
  });

  it('marks the open message unread and returns to the list', async () => {
    renderInbox();
    fireEvent.click(await screen.findByRole('button', { name: /Remote note/ }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Mark unread' })).not.toBeDisabled());
    vi.mocked(api.inbox).mockResolvedValue({ items: items.map((item) => ({ ...item, readAt: undefined })), unreadTotal: 2 });
    fireEvent.click(screen.getByRole('button', { name: 'Mark unread' }));
    await waitFor(() => expect(api.markInboxItemUnread).toHaveBeenCalledWith('2', 'laptop'));
    await screen.findByText('Select a message');
    fireEvent.click(screen.getByRole('button', { name: /Remote note/ }));
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('2', 'laptop'));
  });

  it('keeps the reader and read state when marking unread fails', async () => {
    vi.mocked(api.markInboxItemUnread).mockRejectedValue(new Error('offline'));
    const { client } = renderInbox();
    fireEvent.click(await screen.findByRole('button', { name: /Remote note/ }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Mark unread' })).not.toBeDisabled());
    fireEvent.click(screen.getByRole('button', { name: 'Mark unread' }));
    await screen.findByText('Could not mark the message as unread. Please try again.');
    expect(screen.getByRole('heading', { name: 'Remote note' })).toBeInTheDocument();
    expect(client.getQueryData(['inbox'])).toMatchObject({ unreadTotal: 1 });
  });

  it('shows permission actions and routes replies to the owning platform', async () => {
    const permission = { platform: 'r-laptop:opencode', sessionId: 'child-session', permissionId: 'perm-1', permission: 'bash', patterns: ['git status'], metadata: { command: 'git status' } };
    vi.mocked(api.inbox).mockResolvedValue({ items: [{ ...items[1], category: 'permission', permission }], unreadTotal: 0 });
    renderInbox();
    fireEvent.click(await screen.findByRole('button', { name: /Remote note/ }));
    expect(screen.getByRole('button', { name: 'Allow once' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Allow always' })).toBeInTheDocument();
    expect(within(screen.getByTestId('inbox-message-header')).getByRole('link', { name: 'child-session' })).toHaveAttribute('href', '/session/child-session?platform=r-laptop%3Aopencode');
    vi.mocked(api.respondPermission).mockRejectedValueOnce(new Error('offline'));
    fireEvent.click(screen.getByRole('button', { name: 'Reject' }));
    await screen.findByText('Could not send your response. Please try again.');
    expect(api.respondPermission).toHaveBeenCalledWith('child-session', 'perm-1', 'reject', 'r-laptop:opencode');
    expect(screen.getByRole('heading', { name: 'Remote note' })).toBeInTheDocument();
    vi.mocked(api.inbox).mockResolvedValue({ items: [], unreadTotal: 0 });
    fireEvent.click(screen.getByRole('button', { name: 'Reject' }));
    await screen.findByText('Nothing needs you right now');
    expect(screen.queryByRole('button', { name: 'Reject' })).not.toBeInTheDocument();
  });

  it.each([
    ['general', 'chat-left-text'], ['factory', 'buildings'], ['routine', 'clock-history'], ['permission', 'shield-lock'],
  ] as const)('shows the %s icon as the selection control and a session link in the header', async (category, icon) => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [{ ...items[0], category, session: { platform: 'r-laptop:opencode', sessionId: 'ses/source', title: 'Fix deployment' } }], unreadTotal: 1 });
    renderInbox();
    const message = await screen.findByRole('button', { name: /Build.*finished/ });
    const select = screen.getByRole('checkbox', { name: /Build/ });
    expect(select.querySelector('i')).toHaveClass(`bi-${icon}`);
    expect(select.querySelector('i')).toHaveAttribute('aria-hidden', 'true');
    // Selecting swaps the category icon for a check mark.
    fireEvent.click(select);
    expect(select).toHaveAttribute('aria-checked', 'true');
    expect(select.querySelector('i')).toHaveClass('bi-check-square-fill');
    fireEvent.click(select);
    fireEvent.click(message);
    expect(within(screen.getByTestId('inbox-message-header')).getByRole('link', { name: 'Fix deployment' })).toHaveAttribute('href', '/session/ses%2Fsource?platform=r-laptop%3Aopencode');
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search inbox' }), { target: { value: 'Fix deployment' } });
    expect(await screen.findByRole('button', { name: /Build.*finished/ })).toBeInTheDocument();
  });

  it('browses archived messages without changing unread counts or offering resolved permission actions', async () => {
    const permission = { platform: 'opencode', sessionId: 'session', permissionId: 'request', permission: 'bash', patterns: [] };
    vi.mocked(api.archivedInbox).mockResolvedValue({ items: [{ ...items[0], title: 'Archived permission', archivedAt: Date.now(), permission }], unreadTotal: 0 });
    const { client } = renderInbox();
    await screen.findByText('Remote note');
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('1', 'local'));
    fireEvent.click(statusFilter('Archived'));
    // Ignore the read from auto-selecting the first message on load.
    vi.mocked(api.markInboxItemRead).mockClear();
    fireEvent.click(await screen.findByRole('button', { name: /Archived permission/ }));
    expect(api.markInboxItemRead).not.toHaveBeenCalled();
    expect(client.getQueryData(['inbox'])).toMatchObject({ unreadTotal: 1 });
    expect(screen.queryByRole('region', { name: 'Permission actions' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Mark unread' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Archive message' })).toBeDisabled();
    expect(inboxAction('Archive all read')).toBeDisabled();
    fireEvent.keyDown(screen.getByLabelText('Inbox actions'), { key: 'Escape' });
    expect(screen.getByLabelText('Inbox actions').closest('details')).not.toHaveAttribute('open');
    fireEvent.click(statusFilter('All'));
    expect(await screen.findByText('Remote note')).toBeInTheDocument();
    expect(screen.queryByText('Archived permission')).not.toBeInTheDocument();
  });

  describe('archived pages', () => {
    const archivedPage = (from: number, count: number) => Array.from({ length: count }, (_, i) => ({
      id: `a${from + i}`, title: `Archived ${from + i}`, body: 'body', createdAt: 1_000 - from - i, archivedAt: 1, readAt: 1, remoteId: 'local', category: 'general' as const,
    }));
    const pages: Record<string, { items: InboxItem[]; nextCursor?: string; unreadTotal: number }> = {
      first: { items: archivedPage(1, 2), nextCursor: 'c1', unreadTotal: 0 },
      c1: { items: archivedPage(3, 2), unreadTotal: 0 },
    };
    beforeEach(() => {
      vi.mocked(api.archivedInbox).mockImplementation(async (before) => pages[before ?? 'first']);
    });

    it('reads the archive one page at a time and only when it is shown', async () => {
      renderInbox();
      await screen.findByText('Remote note');
      expect(api.archivedInbox).not.toHaveBeenCalled();
      fireEvent.click(statusFilter('Archived'));
      expect(await screen.findByText('Archived 2')).toBeInTheDocument();
      expect(api.archivedInbox).toHaveBeenCalledTimes(1);
      expect(screen.queryByText('Archived 3')).not.toBeInTheDocument();
      fireEvent.click(screen.getByRole('button', { name: 'Load older messages' }));
      expect(await screen.findByText('Archived 4')).toBeInTheDocument();
      expect(vi.mocked(api.archivedInbox).mock.calls.map(([before]) => before)).toEqual([undefined, 'c1']);
      expect(screen.queryByRole('button', { name: 'Load older messages' })).not.toBeInTheDocument();
    });

    it('offers a retry when an older page fails', async () => {
      vi.mocked(api.archivedInbox).mockImplementation(async (before) => {
        if (before) throw new Error('offline');
        return pages.first;
      });
      renderInbox('/inbox?status=archived');
      fireEvent.click(await screen.findByRole('button', { name: 'Load older messages' }));
      expect(await screen.findByText('Could not load older messages.')).toBeInTheDocument();
      vi.mocked(api.archivedInbox).mockImplementation(async (before) => pages[before ?? 'first']);
      fireEvent.click(screen.getByRole('button', { name: /retry/i }));
      expect(await screen.findByText('Archived 4')).toBeInTheDocument();
    });

    it('opens a linked archived message that is not on a loaded page', async () => {
      vi.spyOn(api, 'inboxItem').mockResolvedValue({ ...archivedPage(90, 1)[0], id: 'old', title: 'Old archived note', remoteId: 'laptop' });
      renderInbox('/inbox?status=archived&q=nothing&item=laptop%3Aold');
      expect(await screen.findByRole('heading', { name: 'Old archived note' })).toBeInTheDocument();
      expect(vi.mocked(api.inboxItem).mock.calls[0].slice(0, 2)).toEqual(['laptop', 'old']);
      expect(api.markInboxItemRead).not.toHaveBeenCalled();
      expect(api.archivedInbox).toHaveBeenCalledTimes(1);
    });

    it('does not open or read a live message linked under Archived', async () => {
      vi.spyOn(api, 'inboxItem').mockResolvedValue({ ...items[0], id: 'live', title: 'Live note', remoteId: 'laptop' });
      renderInbox('/inbox?status=archived&q=nothing&item=laptop%3Alive');
      await waitFor(() => expect(api.inboxItem).toHaveBeenCalled());
      await act(async () => {});
      expect(screen.queryByRole('heading', { name: 'Live note' })).not.toBeInTheDocument();
      expect(api.markInboxItemRead).not.toHaveBeenCalled();
    });

    it('opens a linked archived message even when the archive list fails', async () => {
      vi.mocked(api.archivedInbox).mockRejectedValue(new Error('remote down'));
      vi.spyOn(api, 'inboxItem').mockResolvedValue({ ...archivedPage(90, 1)[0], id: 'old', title: 'Old archived note', remoteId: 'laptop' });
      renderInbox('/inbox?status=archived&item=laptop%3Aold');
      expect(await screen.findByRole('heading', { name: 'Old archived note' })).toBeInTheDocument();
      expect(screen.getByText('Could not load inbox.')).toBeInTheDocument();
    });

    it('explains a link to a machine that must be updated', async () => {
      vi.spyOn(api, 'inboxItem').mockRejectedValue(new APIError('remote laptop must be updated', 501));
      renderInbox('/inbox?status=archived&q=nothing&item=laptop%3Aold');
      expect(await screen.findByText(/must be updated before it can be opened from a link/)).toBeInTheDocument();
    });

    it('restarts the archive when an older page cursor is rejected', async () => {
      vi.mocked(api.archivedInbox).mockImplementation(async (before) => {
        if (before) throw new APIError('invalid cursor', 400);
        return pages.first;
      });
      renderInbox('/inbox?status=archived');
      fireEvent.click(await screen.findByRole('button', { name: 'Load older messages' }));
      await screen.findByText('Could not load older messages.');
      vi.mocked(api.archivedInbox).mockClear();
      fireEvent.click(within(screen.getByText('Could not load older messages.').closest('[data-inline-alert]') as HTMLElement).getByRole('button', { name: 'Retry' }));
      await waitFor(() => expect(api.archivedInbox).toHaveBeenCalledTimes(1));
      expect(vi.mocked(api.archivedInbox).mock.calls[0][0]).toBeUndefined();
    });

    it('names machines left out of the archive', async () => {
      vi.mocked(api.archivedInbox).mockResolvedValue({ ...pages.c1, unavailableRemotes: ['laptop'] });
      renderInbox('/inbox?status=archived');
      expect(await screen.findByText("Archived messages from laptop can't be listed until it is updated.")).toBeInTheDocument();
    });

    it('offers a retry after a failed archive refresh', async () => {
      try {
        const { client } = renderInbox('/inbox?status=archived');
        await screen.findByText('Archived 1');
        act(() => useArchivedInboxRefresh.setState({ failed: client }));
        const alert = screen.getByText('Could not refresh archived messages. Showing the last loaded list.');
        fireEvent.click(within(alert.closest('[data-inline-alert]') as HTMLElement).getByRole('button', { name: 'Retry' }));
        await waitFor(() => expect(screen.queryByText(/Could not refresh archived messages/)).not.toBeInTheDocument(), { timeout: 3000 });
        expect(api.archivedInbox).toHaveBeenCalledTimes(2);
      } finally {
        useArchivedInboxRefresh.setState({ failed: null });
      }
    });

    it('loads the next page on scroll, but not while filtering', async () => {
      const observers: { callback: IntersectionObserverCallback; disconnected: boolean }[] = [];
      vi.stubGlobal('IntersectionObserver', class {
        entry: { callback: IntersectionObserverCallback; disconnected: boolean };
        constructor(callback: IntersectionObserverCallback) { this.entry = { callback, disconnected: false }; observers.push(this.entry); }
        observe() {}
        disconnect() { this.entry.disconnected = true; }
      });
      try {
        renderInbox('/inbox?status=archived&q=Archived');
        await screen.findByText('Archived 1');
        expect(observers.filter((o) => !o.disconnected)).toHaveLength(0);
        fireEvent.change(screen.getByRole('searchbox', { name: 'Search inbox' }), { target: { value: '' } });
        await waitFor(() => expect(observers.filter((o) => !o.disconnected)).toHaveLength(1));
        const live = observers.find((o) => !o.disconnected)!;
        act(() => live.callback([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver));
        expect(await screen.findByText('Archived 4')).toBeInTheDocument();
      } finally {
        vi.unstubAllGlobals();
      }
    });
  
    it('stops loading on scroll after a batch shows nothing new', async () => {
      useBetaFeatures.setState({ factory: false });
      const factoryPage = archivedPage(3, 2).map((item) => ({ ...item, category: 'factory' as const }));
      vi.mocked(api.archivedInbox).mockImplementation(async (before) => before === 'c1'
        ? { items: factoryPage, nextCursor: 'c2', unreadTotal: 0 }
        : before ? pages.c1 : pages.first);
      const observers: { callback: IntersectionObserverCallback; disconnected: boolean }[] = [];
      vi.stubGlobal('IntersectionObserver', class {
        entry: { callback: IntersectionObserverCallback; disconnected: boolean };
        constructor(callback: IntersectionObserverCallback) { this.entry = { callback, disconnected: false }; observers.push(this.entry); }
        observe() {}
        disconnect() { this.entry.disconnected = true; }
      });
      try {
        renderInbox('/inbox?status=archived');
        await screen.findByText('Archived 1');
        await waitFor(() => expect(observers.filter((o) => !o.disconnected)).toHaveLength(1));
        act(() => observers.find((o) => !o.disconnected)!.callback([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver));
        await waitFor(() => expect(api.archivedInbox).toHaveBeenCalledTimes(2));
        expect(await screen.findByRole('button', { name: 'Load older messages' })).toBeEnabled();
        expect(observers.filter((o) => !o.disconnected)).toHaveLength(0);
        expect(screen.queryByText('Archived 3')).not.toBeInTheDocument();
      } finally {
        vi.unstubAllGlobals();
      }
    });
  });
});
