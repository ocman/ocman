// @vitest-environment jsdom
import { render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, expect, it, vi } from 'vitest';
import type { NotifyEntry, Session } from '../lib/api';
import { useSidebarSessionList } from '../lib/sessionsCache';
import { useNotifySnapshot } from '../lib/useNotifyData';
import { useUiStore } from '../lib/uiStore';
import { MainNav } from './MainNav';
import { useInbox } from '../lib/queries';

vi.mock('../lib/queries', () => ({ useInbox: vi.fn() }));
vi.mock('../lib/useNotifyData', () => ({ useNotifySnapshot: vi.fn() }));
vi.mock('../lib/sessionsCache', () => ({ useSidebarSessionList: vi.fn() }));
vi.mock('../pages/SubscriptionUsage', () => ({ SubscriptionUsageContent: () => null }));
vi.mock('../features', () => ({ featureNav: [], featureNavigation: [], featureFooterNavigation: [] }));
vi.mock('./PhoneNavigation', () => ({ PhoneNavigation: ({ unreadSessions, unreadTotal }: { unreadSessions: number; unreadTotal: number }) => <><output aria-label="Phone unread sessions">{unreadSessions}</output><output aria-label="Phone unread inbox">{unreadTotal}</output></> }));

const unread: NotifyEntry = { id: 'one', platform: 'opencode', status: 'waiting', seen: false };
function snapshot(entries?: NotifyEntry[]) {
  vi.mocked(useNotifySnapshot).mockReturnValue(entries ? { entries, fetchedAt: 100 } : undefined);
}
function mount(onMobileClose?: () => void) {
  return render(<MemoryRouter><MainNav onMobileClose={onMobileClose} /></MemoryRouter>);
}
beforeEach(() => {
  vi.mocked(useInbox).mockReturnValue({ data: { items: [{ id: 'new' }], unreadTotal: 7 } } as never);
  useUiStore.setState({ mainNavCollapsed: false });
  vi.mocked(useSidebarSessionList).mockReturnValue([]);
  snapshot([]);
});

it.each([undefined, [], [{ id: 'read', readAt: 1 }, { id: 'archived', archivedAt: 1 }]])('hides the Inbox badge without unread active items: %j', (items) => {
  vi.mocked(useInbox).mockReturnValue({ data: items ? { items, unreadTotal: 7 } : undefined } as never);
  mount();
  expect(screen.getByRole('link', { name: 'Inbox' })).toHaveTextContent(/^Inbox$/);
});

it('counts only unread unarchived Inbox items and caps the collapsed badge', () => {
  useUiStore.setState({ mainNavCollapsed: true });
  vi.mocked(useInbox).mockReturnValue({ data: { items: [
    ...Array.from({ length: 120 }, (_, id) => ({ id: String(id) })),
    { id: 'read', readAt: 1 }, { id: 'archived', archivedAt: 1 },
  ], unreadTotal: 0 } } as never);
  mount();
  const inbox = screen.getByRole('link', { name: 'Inbox, 120 unread messages' });
  expect(inbox).toHaveTextContent('99+');
  expect(inbox).toHaveAttribute('title', 'Inbox, 120 unread messages');
  expect(within(inbox).getByText('99+')).toHaveAttribute('aria-hidden', 'true');
});

it('caps the visible badge but announces the full count when collapsed', () => {
  useUiStore.setState({ mainNavCollapsed: true });
  const entries = Array.from({ length: 120 }, (_, id) => ({ ...unread, id: String(id) }));
  snapshot(entries);
  vi.mocked(useSidebarSessionList).mockReturnValue(entries as Session[]);
  mount();
  const home = screen.getByRole('link', { name: 'Home, 120 unread sessions' });
  expect(home).toHaveTextContent('99+');
  expect(home).toHaveAttribute('title', 'Home, 120 unread sessions');
});

it('counts only actionable recent sidebar rows using their current state', () => {
  snapshot([unread, ...['stale', 'viewed', 'factory', 'child', 'routine', 'plugin', 'archive', 'sleeping']
    .map(id => ({ ...unread, id, status: 'interrupted' })),
  { ...unread, id: 'prompt', seen: true, pendingQuestion: true }]);
  vi.mocked(useSidebarSessionList).mockReturnValue([
    unread,
    { ...unread, id: 'stale', status: 'busy' },
    { ...unread, id: 'viewed', seen: true },
    { ...unread, id: 'factory', factoryAttemptId: 'attempt' },
    { ...unread, id: 'child', parentId: 'factory' },
    { ...unread, id: 'routine', routineId: 'run' },
    { ...unread, id: 'plugin', origin: 'plugin' },
    { ...unread, id: 'archive', archived: true },
    { ...unread, id: 'sleeping', snoozedUntil: Date.now() + 60_000 },
    { ...unread, id: 'prompt', seen: true, pendingQuestion: true },
  ] as Session[]);
  mount();
  expect(screen.getByRole('link', { name: 'Home, 2 unread sessions' })).toHaveTextContent('2');
  expect(screen.getByLabelText('Phone unread sessions')).toHaveTextContent('2');
});

