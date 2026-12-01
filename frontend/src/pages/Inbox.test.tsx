// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom';
import { vi, describe, it, expect, beforeEach } from 'vitest';
import { api, type InboxItem } from '../lib/api';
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

  it('restores the selected remote item from its URL instead of opening the first item', async () => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [items[0], { ...items[1], id: '1', readAt: undefined }], unreadTotal: 2 });
    renderInbox('/inbox?item=laptop%3A1');
    expect(await screen.findByRole('heading', { name: 'Remote note' })).toBeInTheDocument();
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('1', 'laptop'));
    expect(api.markInboxItemRead).not.toHaveBeenCalledWith('1', 'local');
  });

  it('resolves an owner-qualified MCP link on the emitting dashboard', async () => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [items[0], { ...items[1], id: '1' }], localInstanceId: 'owner-box', unreadTotal: 1 });
    renderInbox('/inbox?item=owner-box%3A1');
    expect(await screen.findByRole('heading', { name: /Build/ })).toBeVisible();
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('1', 'local'));
  });

  it('updates the item URL, restores it on reload, and supports browser history', async () => {
    const view = renderInbox('/inbox?category=all');
    await screen.findByRole('heading', { name: 'Build finished' });
    fireEvent.click(screen.getByRole('button', { name: /Remote note/ }));
    const url = screen.getByLabelText('Current URL').textContent!;
    expect(new URL(url, 'https://example.com').searchParams.get('item')).toBe('laptop:2');
    expect(new URL(url, 'https://example.com').searchParams.get('category')).toBe('all');
    fireEvent.click(screen.getByRole('button', { name: 'History back' }));
    await screen.findByRole('heading', { name: 'Build finished' });
    view.unmount();
    renderInbox(url);
    await screen.findByRole('heading', { name: 'Remote note' });
    fireEvent.click(screen.getByRole('button', { name: 'Back to messages' }));
    expect(new URL(screen.getByLabelText('Current URL').textContent!, 'https://example.com').searchParams.has('item')).toBe(false);
  });

  it('marks a message read again when history reopens it after marking unread', async () => {
    renderInbox('/inbox?item=laptop%3A2');
    await screen.findByRole('heading', { name: 'Remote note' });
    vi.mocked(api.inbox).mockResolvedValue({ items: items.map((item) => item.id === '2' ? { ...item, readAt: undefined } : item), unreadTotal: 2 });
    fireEvent.click(screen.getByRole('button', { name: 'Mark unread' }));
    await screen.findByText('Select a message');
    fireEvent.click(screen.getByRole('button', { name: 'History back' }));
    await screen.findByRole('heading', { name: 'Remote note' });
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('2', 'laptop'));
  });

  it('restores archived selection and does not replace a missing linked item', async () => {
    vi.mocked(api.inbox).mockImplementation(async (_signal, archived) => ({ items: archived ? [{ ...items[1], archivedAt: Date.now() }] : items, unreadTotal: 0 }));
    const view = renderInbox('/inbox?status=archived&item=laptop%3A2');
    await screen.findByRole('heading', { name: 'Remote note' });
    expect(statusFilter('Archived')).toBeChecked();
    expect(api.markInboxItemRead).not.toHaveBeenCalled();
    view.unmount();
    renderInbox('/inbox?item=local%3Amissing');
    await screen.findByRole('button', { name: /Build.*finished/ });
    expect(screen.getByText('Select a message')).toBeInTheDocument();
    expect(screen.getByLabelText('Current URL')).toHaveTextContent('item=local%3Amissing');
  });

  it('opens a linked message on narrow screens without selecting a message on plain arrival', async () => {
    vi.stubGlobal('innerWidth', 600);
    try {
      const view = renderInbox();
      await screen.findByRole('button', { name: /Remote note/ });
      expect(screen.getByText('Select a message')).toBeInTheDocument();
      view.unmount();
      renderInbox('/inbox?item=laptop%3A2');
      await screen.findByRole('heading', { name: 'Remote note' });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('opens markdown in the reading pane, marks unread items read, and archives selection', async () => {
    renderInbox();
    const title = await screen.findByRole('button', { name: /Build.*finished/ });
    // The row shows no category name — the icon carries the category.
    expect(within(title).queryByText('Primary')).toBeNull();
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument();
    fireEvent.click(title);
    expect(screen.getByRole('link', { name: 'details' })).toHaveAttribute('href', 'https://example.com');
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('1', 'local'));
    fireEvent.click(screen.getByRole('checkbox', { name: /Build/ }));
    expect(within(screen.getByRole('region', { name: 'Message body' })).getByRole('link', { name: 'details' })).toBeInTheDocument();
    expect(title).toHaveAttribute('aria-current', 'true');
    fireEvent.click(inboxAction('Archive selected (1)'));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledWith([{ id: '1', remoteId: 'local' }]));
  });

  it('opens the newest message on arrival and archives it with Delete or Backspace', async () => {
    renderInbox();
    const reader = screen.getByRole('region', { name: 'Message body' });
    expect(within(await within(reader).findByTestId('inbox-message-header')).getByRole('heading', { name: 'Build finished' })).toBeInTheDocument();
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('1', 'local'));

    fireEvent.keyDown(document.body, { code: 'Backspace', key: 'Backspace' });
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledWith([{ id: '1', remoteId: 'local' }]));
    await within(reader).findByRole('heading', { name: 'Remote note' });
    vi.mocked(api.archiveInboxItems).mockClear();
    fireEvent.keyDown(document.body, { code: 'Delete', key: 'Delete' });
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledWith([{ id: '2', remoteId: 'laptop' }]));
  });

  it('archives a row from its inline button and opens the next message', async () => {
    renderInbox();
    const row = (await screen.findByRole('button', { name: /Build.*finished/ })).closest('article')!;
    await within(screen.getByRole('region', { name: 'Message body' })).findByTestId('inbox-message-header');
    // Reader markup can appear before the auto-selection effects settle.
    // Wait for the selection's read mutation, as the keyboard test does.
    await waitFor(() => expect(api.markInboxItemRead).toHaveBeenCalledWith('1', 'local'));
    fireEvent.click(within(row).getByRole('button', { name: 'Archive' }));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledWith([{ id: '1', remoteId: 'local' }]));
    await screen.findByRole('heading', { name: 'Remote note' });
    expect(new URL(screen.getByLabelText('Current URL').textContent!, 'https://example.com').searchParams.get('item')).toBe('laptop:2');
    // Archived rows can't be re-archived.
    fireEvent.click(statusFilter('Archived'));
    await waitFor(() => expect(screen.getByRole('button', { name: /Remote note/ })).toBeInTheDocument());
    expect(screen.queryByRole('button', { name: 'Archive' })).toBeNull();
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

  it('does not middle-click archive archived messages', async () => {
    renderInbox('/inbox?status=archived');
    const other = await screen.findByRole('button', { name: /Remote note/ });
    fireEvent(other, new MouseEvent('auxclick', { bubbles: true, button: 1 }));
    expect(api.archiveInboxItems).not.toHaveBeenCalled();
  });

  it('does not middle-click archive again while an archive is pending', async () => {
    vi.mocked(api.archiveInboxItems).mockImplementation(() => new Promise(() => {}));
    renderInbox();
    const other = await screen.findByRole('button', { name: /Remote note/ });
    fireEvent(other, new MouseEvent('auxclick', { bubbles: true, button: 1 }));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledTimes(1));
    fireEvent(other, new MouseEvent('auxclick', { bubbles: true, button: 1 }));
    expect(api.archiveInboxItems).toHaveBeenCalledTimes(1);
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

  it('moves a newly pinned message to the top immediately', async () => {
    renderInbox();
    const first = await screen.findByRole('button', { name: /Build.*finished/ });
    const second = screen.getByRole('button', { name: /Remote note/ });
    vi.mocked(api.inbox).mockImplementation(() => new Promise(() => {}));
    fireEvent.click(within(second.closest('article')!).getByRole('button', { name: 'Pin message' }));
    await waitFor(() => expect(second.compareDocumentPosition(first)).toBe(Node.DOCUMENT_POSITION_FOLLOWING));
  });

  it('leaves the archived view alone when Delete is pressed', async () => {
    renderInbox();
    await screen.findByText('Remote note');
    fireEvent.click(statusFilter('Archived'));
    fireEvent.keyDown(document.body, { code: 'Delete', key: 'Delete' });
    expect(api.archiveInboxItems).not.toHaveBeenCalled();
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

  it('disables archive all read when no shown item is read', async () => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [items[1], items[0]], unreadTotal: 1 });
    renderInbox();
    await screen.findByRole('button', { name: /Remote note/ });
    fireEvent.click(screen.getByRole('radio', { name: 'Primary' }));
    expect(inboxAction('Archive all read')).toBeDisabled();
  });

  it('archives only selected items the filters show', async () => {
    renderInbox();
    fireEvent.click(await screen.findByRole('checkbox', { name: /Build/ }));
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Remote note' }));
    fireEvent.click(screen.getByRole('radio', { name: 'Factory' }));
    fireEvent.click(inboxAction('Archive selected (1)'));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalledWith([{ id: '2', remoteId: 'laptop' }]));
  });

  it('selects one message type at a time and labels only the active type', async () => {
    renderInbox();
    await screen.findByText('Remote note');
    const factoryFilter = screen.getByRole('radio', { name: 'Factory' });
    expect(factoryFilter).toHaveAttribute('title', 'Factory');
    expect(factoryFilter.closest('label')?.textContent).toBe('');
    expect(factoryFilter.closest('label')?.querySelector('i')).toHaveClass('bi-buildings');
    fireEvent.click(statusFilter('Unread'));
    expect(screen.queryByText('Remote note')).not.toBeInTheDocument();
    expect(statusFilter('Unread')).toBeChecked();
    expect(statusFilter('Unread').closest('label')).toHaveTextContent('Unread');
    expect(statusFilter('All').closest('label')?.textContent).toBe('');
    fireEvent.click(factoryFilter);
    const typeGroup = screen.getByRole('radiogroup', { name: 'Message type' });
    expect(within(typeGroup).getAllByRole('radio').map((radio) => radio.getAttribute('title'))).toEqual(['All', 'Primary', 'Factory', 'Routines', 'Permissions']);
    expect(within(typeGroup).getAllByRole('radio', { checked: true })).toEqual([factoryFilter]);
    expect(factoryFilter.closest('label')).toHaveTextContent('Factory');
    expect(within(typeGroup).getByRole('radio', { name: 'All' }).closest('label')?.textContent).toBe('');
    expect(screen.getByText('No messages match these filters.')).toBeInTheDocument();
    fireEvent.click(statusFilter('All'));
    expect(screen.getByText('Remote note')).toBeInTheDocument();
    expect(screen.queryByText('Build **finished**')).not.toBeInTheDocument();
    fireEvent.click(within(typeGroup).getByRole('radio', { name: 'All' }));
    expect(factoryFilter.closest('label')?.textContent).toBe('');
    fireEvent.click(statusFilter('All'));
    expect(screen.getByText('Build **finished**')).toBeInTheDocument();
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

  it('clears the reader when no other filtered message remains', async () => {
    renderInbox();
    await screen.findByRole('button', { name: /Build.*finished/ });
    fireEvent.click(screen.getByRole('radio', { name: 'Primary' }));
    fireEvent.click(screen.getByRole('button', { name: /Build.*finished/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Archive message' }));
    await screen.findByText('Select a message');
    expect(api.markInboxItemRead).not.toHaveBeenCalledWith('2', 'laptop');
  });

  it('keeps the open message when another row is archived', async () => {
    renderInbox();
    const other = (await screen.findByRole('button', { name: /Remote note/ })).closest('article')!;
    await screen.findByRole('heading', { name: 'Build finished' });
    fireEvent.click(within(other).getByRole('button', { name: 'Archive' }));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalled());
    expect(screen.getByRole('heading', { name: 'Build finished' })).toBeInTheDocument();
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

  it.each([['C', 'D'], ['D', 'C']])('archives hidden unread row %s and opens its neighbor %s', async (target, expected) => {
    let currentItems: InboxItem[] = ['A', 'B', 'C', 'D'].map((title) => ({ ...items[0], id: title, title }));
    vi.mocked(api.inbox).mockImplementation(async () => ({ items: currentItems, unreadTotal: 4 }));
    vi.mocked(api.markInboxItemRead).mockImplementation(async (id) => {
      currentItems = currentItems.map((item) => item.id === id ? { ...item, readAt: Date.now() } : item);
    });
    renderInbox();
    await screen.findByRole('heading', { name: 'A' });
    fireEvent.click(statusFilter('Unread'));
    const list = within(screen.getByRole('region', { name: 'Inbox messages' }));
    fireEvent.click((await list.findByText(target)).closest('button')!);
    await waitFor(() => expect(list.queryByText(target)).toBeNull());
    fireEvent.click(screen.getByRole('button', { name: 'Archive message' }));
    await screen.findByRole('heading', { name: expected });
  });

  it.each(['open another', 'change filter'])('preserves navigation during a pending archive: %s', async (action) => {
    let complete!: () => void;
    vi.mocked(api.archiveInboxItems).mockImplementation(() => new Promise<void>((resolve) => { complete = resolve; }));
    renderInbox();
    await screen.findByRole('heading', { name: 'Build finished' });
    fireEvent.click(screen.getByRole('button', { name: 'Archive message' }));
    await waitFor(() => expect(api.archiveInboxItems).toHaveBeenCalled());
    if (action === 'open another') fireEvent.click(screen.getByRole('button', { name: /Remote note/ }));
    else fireEvent.click(screen.getByRole('radio', { name: 'Factory' }));
    complete();
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Archive' })[0]).not.toBeDisabled());
    const reader = screen.getByRole('region', { name: 'Message body' });
    if (action === 'open another') expect(within(reader).getByRole('heading', { name: 'Remote note' })).toBeInTheDocument();
    else expect(within(reader).getByText('Select a message')).toBeInTheDocument();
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

  it('shows loading and empty states', async () => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [], unreadTotal: 0 });
    renderInbox();
    expect(screen.getByRole('status')).toHaveTextContent('Loading inbox');
    await screen.findByText('Your inbox is empty.');
    expect(inboxAction('Archive all read')).toBeDisabled();
  });

  it('says what arrives in an empty inbox instead of asking to select a message', async () => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [], unreadTotal: 0 });
    renderInbox();
    // The mailbox is the only pane phones show without an open message.
    const mailbox = await screen.findByRole('region', { name: 'Inbox messages' });
    expect(await within(mailbox).findByText('Nothing needs you right now')).toBeInTheDocument();
    expect(within(mailbox).getByRole('link', { name: 'Set up a routine' })).toHaveAttribute('href', '/routines');
    expect(screen.queryByText('Select a message')).not.toBeInTheDocument();
  });

  it('treats older messages without a category as general', async () => {
    vi.mocked(api.inbox).mockResolvedValue({ items: [{ ...items[0], category: undefined }], unreadTotal: 1 });
    renderInbox();
    const message = await screen.findByRole('button', { name: /Build.*finished/ });
    expect(screen.getByRole('checkbox', { name: /Build/ }).querySelector('i')).toHaveClass('bi-chat-left-text');
    fireEvent.click(screen.getByRole('radio', { name: 'Primary' }));
    expect(message).toBeInTheDocument();
    fireEvent.click(screen.getByRole('radio', { name: 'Factory' }));
    expect(screen.getByText('No messages match these filters.')).toBeInTheDocument();
  });

  it('reports load errors without showing an empty inbox', async () => {
    vi.mocked(api.inbox).mockRejectedValue(new Error('offline'));
    renderInbox();
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not load inbox.');
    expect(screen.queryByText('Your inbox is empty.')).not.toBeInTheDocument();
    vi.mocked(api.inbox).mockResolvedValue({ items: [], unreadTotal: 0 });
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await screen.findByText('Your inbox is empty.');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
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

  it('fuzzy searches message titles and bodies and clears the selected message', async () => {
    renderInbox();
    fireEvent.click(await screen.findByRole('button', { name: /Remote note/ }));
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search inbox' }), { target: { value: 'bldfsh' } });
    await waitFor(() => expect(screen.queryByText('Remote note')).not.toBeInTheDocument());
    expect(screen.getByText('Build **finished**')).toBeInTheDocument();
    expect(screen.getByText('Select a message')).toBeInTheDocument();
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search inbox' }), { target: { value: 'bdy' } });
    await waitFor(() => expect(screen.queryByText('Build **finished**')).not.toBeInTheDocument());
    expect(screen.getByText('Remote note')).toBeInTheDocument();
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

  it('shows an explicit missing-session label for legacy messages', async () => {
    renderInbox();
    fireEvent.click(await screen.findByRole('button', { name: /Build.*finished/ }));
    expect(within(screen.getByTestId('inbox-message-header')).getByText('Originating session unavailable')).toBeInTheDocument();
  });

  it('browses archived messages without changing unread counts or offering resolved permission actions', async () => {
    const permission = { platform: 'opencode', sessionId: 'session', permissionId: 'request', permission: 'bash', patterns: [] };
    vi.mocked(api.inbox).mockImplementation(async (_signal, archived) => archived
      ? { items: [{ ...items[0], title: 'Archived permission', archivedAt: Date.now(), permission }], unreadTotal: 0 }
      : { items, unreadTotal: 1 });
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
});
