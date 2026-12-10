// @vitest-environment jsdom
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { DashboardLayout } from './Dashboard';
import { useDashboard } from './dashboard/context';
import { api, type Session } from '../lib/api';

function ProbeChild() {
  const { sessionsLoading, sessions, hasSessionsOutsideRange } = useDashboard();
  if (sessionsLoading) return <div>loading</div>;
  return (
    <div>
      <span data-testid="count">{sessions.length}</span>
      <span data-testid="outside">{String(hasSessionsOutsideRange)}</span>
    </div>
  );
}

describe('DashboardLayout trailing-slash /sessions/ route', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('runs both recent sessions and all-time probe on /sessions/ so older history shows filtered-empty state', async () => {
    const olderSession = { id: 'old_1', title: 'Old work', status: 'done', directory: '/repo' } as unknown as Session;
    const sessionsSpy = vi.spyOn(api, 'sessions').mockImplementation(async (params) => {
      if (params?.limit === 1) return [olderSession];
      return [];
    });
    vi.spyOn(api, 'projects').mockResolvedValue([]);

    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={['/sessions/']}>
          <Routes>
            <Route element={<DashboardLayout />}>
              <Route path="/sessions" element={<ProbeChild />} />
            </Route>
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId('count')).toHaveTextContent('0');
      expect(screen.getByTestId('outside')).toHaveTextContent('true');
    });
    expect(sessionsSpy).toHaveBeenCalledTimes(2);
  });
});
