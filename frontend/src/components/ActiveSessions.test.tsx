// @vitest-environment jsdom
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { ActiveSessions } from './ActiveSessions';
vi.mock('./BackgroundTaskCounter', () => ({ BackgroundTaskCounter: () => null }));
import { TOOLTIP_DELAY_MS } from './Tooltip';
import { projectIdentityIndex } from '../lib/projectIdentity';

const { useSessions, useProjects, refetch } = vi.hoisted(() => ({ useSessions: vi.fn(), useProjects: vi.fn(), refetch: vi.fn() }));
vi.mock('../lib/queries', () => ({ useSessions, useProjects, useRunningSessionCount: () => ({ data: { count: 3 } }) }));
vi.mock('../lib/useProjectIdentityIndex', () => ({
  useProjectIdentityIndex: (projects: Parameters<typeof projectIdentityIndex>[0]) => projectIdentityIndex(projects, [
    { checkout: { directory: '/checkout/alpha', remoteId: 'box' }, project: { key: 'alpha', directory: '/repo/alpha' } },
  ]),
}));

function Location() {
  const location = useLocation();
  return <output>{location.pathname}{location.search}</output>;
}

function mount(enabled = true) {
  return render(<MemoryRouter><ActiveSessions count={3} enabled={enabled} /><Location /></MemoryRouter>);
}

function advance(ms: number) { act(() => vi.advanceTimersByTime(ms)); }

beforeEach(() => {
  vi.useFakeTimers();
  useProjects.mockReturnValue({ data: [
    { directory: '/repo/alpha', projectKey: 'alpha' },
  ] });
  useSessions.mockReturnValue({ data: [
    { id: 'local', title: 'Local task', directory: '/repo/alpha', platform: 'opencode', status: 'busy' },
    { id: 'remote/id', title: 'Remote task', directory: '/checkout/alpha', remoteId: 'box', platform: 'r-box:opencode', status: 'busy', parentId: 'parent', archived: true },
    { id: 'other', title: 'Other task', directory: '/repo/beta', platform: 'claudecode', status: 'busy' },
    { id: 'done', title: 'Finished task', directory: '/repo/beta', platform: 'opencode', status: 'done' },
  ], isPending: false, isError: false, refetch });
});
afterEach(() => { vi.useRealTimers(); vi.clearAllMocks(); });

it('cancels short hovers and closes after leaving the popover', () => {
  mount();
  const trigger = screen.getByRole('button', { name: 'Total active sessions: 3' });
  fireEvent.mouseEnter(trigger);
  fireEvent.mouseLeave(trigger);
  advance(TOOLTIP_DELAY_MS);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  fireEvent.click(trigger);
  const panel = screen.getByRole('dialog');
  fireEvent.mouseLeave(within(panel).getByText('Local task').closest('section')!.parentElement!);
  advance(150);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});

it.each([
  [{ isPending: true }, 'Loading active sessions…'],
  [{ isError: true }, 'Could not load active sessions.'],
  [{ data: [] }, 'No active sessions'],
])('shows list state %j', (state, text) => {
  useSessions.mockReturnValue({ data: [], refetch, ...state });
  mount();
  fireEvent.click(screen.getByRole('button', { name: 'Total active sessions: 3' }));
  expect(screen.getByText(text, { exact: false })).toBeInTheDocument();
  if ('isError' in state && state.isError) {
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(refetch).toHaveBeenCalled();
  }
});

it('keeps keyboard navigation inside the panel and closes when focus leaves', () => {
  mount();
  const trigger = screen.getByRole('button', { name: 'Total active sessions: 3' });
  fireEvent.focus(trigger);
  const link = screen.getByRole('link', { name: 'Local task' });
  fireEvent.blur(trigger, { relatedTarget: link });
  expect(screen.getByRole('dialog')).toBeInTheDocument();
  fireEvent.blur(link, { relatedTarget: screen.getByRole('link', { name: 'Other task' }) });
  expect(screen.getByRole('dialog')).toBeInTheDocument();
  fireEvent.blur(link, { relatedTarget: document.body });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  fireEvent.focus(trigger);
  fireEvent.blur(trigger, { relatedTarget: document.body });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});

it('uses the session id when its title is empty and closes on outside click', () => {
  useSessions.mockReturnValue({ data: [{ id: 'untitled', title: '', directory: '/repo', platform: 'opencode', status: 'busy' }] });
  mount();
  fireEvent.click(screen.getByRole('button', { name: 'Total active sessions: 3' }));
  expect(screen.getByRole('link', { name: 'untitled' })).toBeInTheDocument();
  fireEvent.mouseDown(document.body);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});
