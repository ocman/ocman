// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { queryClient } from '../lib/queryClient';
import { api, type Session } from '../lib/api';
import { ProjectDetail } from './ProjectDetail';

vi.mock('../lib/api', () => ({ api: {
  projects: vi.fn().mockResolvedValue([{ directory: '/repo', projectKey: 'repo' }]),
  sessions: vi.fn(),
} }));
vi.mock('../lib/useIsPhone', () => ({ useIsPhone: () => false }));
vi.mock('../lib/useCapabilities', () => ({ useMultiHost: () => false }));

const session = (over: Partial<Session> = {}) => ({
  id: 'session', platform: 'opencode', title: 'Ready session', directory: '/repo',
  status: 'busy', timeCreated: 1000, timeUpdated: 2000, messageCount: 0, durationMs: 0,
  ...over,
} as Session);

afterEach(() => {
  cleanup();
  queryClient.clear();
  vi.clearAllMocks();
});

function CurrentSearch() {
  return <output aria-label="Current URL query">{useLocation().search}</output>;
}

function renderProject(search = '') {
  render(<QueryClientProvider client={queryClient}>
    <MemoryRouter initialEntries={[`/project/%2Frepo${search}`]}>
      <CurrentSearch />
      <Routes><Route path="/project/:dir" element={<ProjectDetail />} /></Routes>
    </MemoryRouter>
  </QueryClientProvider>);
}

it('clears session filters without losing the explicit owner or other URL context', async () => {
  vi.mocked(api.sessions).mockResolvedValue([session()]);
  renderProject('?q=missing&t=0&a=1&remoteId=local&context=keep');
  await screen.findByRole('heading', { name: 'No matching sessions' });
  fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
  expect(screen.getByLabelText('Current URL query')).toHaveTextContent(/^\?remoteId=local&context=keep$/);
  expect(await screen.findByRole('link', { name: /Ready session/ })).toBeInTheDocument();
});

it('offers retry instead of an empty result when session inventory is initially unavailable', async () => {
  vi.mocked(api.sessions).mockRejectedValue(new Error('HTTP 503: unavailable'));
  renderProject();
  const alert = await screen.findByRole('alert', {}, { timeout: 4000 });
  expect(alert).toHaveTextContent('Sessions are unavailable');
  expect(screen.queryByText('No active sessions found')).not.toBeInTheDocument();
  vi.mocked(api.sessions).mockResolvedValue([session()]);
  fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }));
  expect(await screen.findByRole('link', { name: /Ready session/ })).toBeInTheDocument();
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
});

it.each([true, false])('keeps the last successful result (populated: %s) after a failed refresh', async populated => {
  vi.mocked(api.sessions).mockResolvedValue(populated ? [session()] : []);
  renderProject();
  const result = () => populated
    ? screen.findByRole('link', { name: /Ready session/ })
    : screen.findByText('No active sessions found');
  await result();
  vi.mocked(api.sessions).mockRejectedValue(new Error('HTTP 503: unavailable'));
  await act(() => queryClient.invalidateQueries({ queryKey: ['sessions', { limit: 0 }] }));
  const warning = (await screen.findByText('Could not refresh sessions. Showing the last loaded results.')).closest<HTMLElement>('[role="status"]')!;
  expect(await result()).toBeInTheDocument();
  vi.mocked(api.sessions).mockResolvedValue([session({ title: 'Fresh session' })]);
  fireEvent.click(within(warning).getByRole('button', { name: 'Retry' }));
  expect(await screen.findByRole('link', { name: /Fresh session/ })).toBeInTheDocument();
  expect(warning).not.toBeInTheDocument();
});

