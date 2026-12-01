// @vitest-environment jsdom
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { api, type Session } from '../../lib/api';
import { SidebarSessionRow } from './SidebarSessionRow';

vi.mock('../../lib/useCapabilities', () => ({ useMultiHost: () => false }));

const title = 'Refactor session sync to preserve unread state across worktrees';
const created = new Date(2026, 11, 1, 14, 32).getTime();
const updated = new Date(2026, 11, 1, 14, 53).getTime();
const lastMessage = updated - 240_000;

function renderRow(overrides: Partial<Session> = {}, { dirty = false, draft = false, syntheticDraft = false, active = true } = {}) {
  const session: Partial<Session> = {
    id: 'preview', platform: 'opencode', directory: '/projects/.worktrees/ocman/sync',
    title, status: 'done', timeCreated: created, timeUpdated: updated, lastMessageAt: lastMessage,
    branch: 'feat/session-sync', remoteId: 'r1', remoteName: 'studio-mini', stale: true, ...overrides,
  };
  render(<MemoryRouter><SidebarSessionRow session={session as Session} active={active} activeId="preview"
    activeDisplayStatus="busy" archiving={false} draft={draft} syntheticDraft={syntheticDraft} debugMode={false}
    gitInfo={dirty ? { branch: 'feat/session-sync', dirty, ahead: 1, behind: 0 } : undefined}
    onNavigateToSession={vi.fn()} onArchiveSession={vi.fn()} onPinSession={vi.fn()} />
  </MemoryRouter>);
  return screen.getByRole('button', { name: /Refactor session sync/ });
}

afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); });

it('waits for a 450 ms dwell and cancels short or touch hovers', () => {
  vi.useFakeTimers();
  vi.setSystemTime(updated);
  const row = renderRow();
  fireEvent.pointerMove(row, { pointerType: 'touch' });
  act(() => vi.advanceTimersByTime(450));
  expect(screen.queryByRole('tooltip')).toBeNull();

  fireEvent.pointerMove(row, { pointerType: 'mouse' });
  act(() => vi.advanceTimersByTime(449));
  expect(screen.queryByRole('tooltip')).toBeNull();
  fireEvent.pointerLeave(row);
  act(() => vi.advanceTimersByTime(1));
  expect(screen.queryByRole('tooltip')).toBeNull();

  fireEvent.pointerMove(row, { pointerType: 'mouse' });
  act(() => vi.advanceTimersByTime(450));
  const card = within(screen.getByRole('tooltip'));
  expect(card.getByText(title)).toBeVisible();
  expect(card.getByText('Busy')).toBeVisible();
  expect(card.getByText('ocman')).toBeVisible();
  expect(card.getByText('feat/session-sync')).toBeVisible();
  expect(card.getByText('studio-mini (offline)')).toBeVisible();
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
  act(() => vi.advanceTimersByTime(150));
  expect(screen.getByRole('tooltip')).toHaveTextContent('Uncommitted changes');
});

it('opens immediately on row focus and dismisses on Escape without moving focus', () => {
  const row = renderRow({ directory: '', branch: undefined, timeCreated: 0, remoteId: 'local', remoteName: undefined, stale: false }, { draft: true });
  act(() => row.focus());
  const card = within(screen.getByRole('tooltip'));
  expect(card.getByText('Local')).toBeVisible();
  expect(card.getByText('Unsent draft')).toBeVisible();
  expect(card.getByText('Started')).toBeVisible();
  expect(card.getAllByText('—')).toHaveLength(3);
  fireEvent.keyDown(row, { key: 'Escape' });
  expect(screen.queryByRole('tooltip')).toBeNull();
  expect(row).toHaveFocus();
  act(() => screen.getByRole('button', { name: 'Pin session' }).focus());
  expect(screen.queryByRole('tooltip')).toBeNull();
});

it('labels a prepared draft timestamp as creation, not start', () => {
  const row = renderRow({}, { draft: true, syntheticDraft: true });
  act(() => row.focus());
  const card = within(screen.getByRole('tooltip'));
  expect(card.getByText('Draft created')).toBeVisible();
  expect(card.queryByText('Started')).toBeNull();
  expect(card.getByText(/Dec 1, (?:2026, )?14:32/)).toBeVisible();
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
