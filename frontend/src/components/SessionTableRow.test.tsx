// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { SessionTableRow } from './SessionTableRow';
import { PREFETCH_DELAY_MS } from '../pages/session-detail/sessionPrefetch';
import { api, type Session } from '../lib/api';

const session = {
  id: 'ses_table_prefetch',
  platform: 'opencode',
  title: 'Table row session',
  directory: '/repo/demo',
  status: 'done',
  timeCreated: 1_700_000_000_000,
  timeUpdated: 1_700_000_000_000,
  messageCount: 3,
  durationMs: 1200,
  totalCost: 0.01,
  liveConnection: true,
} as unknown as Session;

function renderRow() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <table>
          <tbody>
            <SessionTableRow session={session} depth={0} archiving={false} onArchive={vi.fn()} />
          </tbody>
        </table>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('SessionTableRow hover and focus prefetch', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.spyOn(api, 'session').mockResolvedValue({
      session,
      sessionTree: [session],
      messages: [],
      parts: [],
      totalMessages: 0,
    });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('prefetches after pointer dwell and cancels when pointer leaves early', () => {
    const { container } = renderRow();
    const row = container.querySelector('tr')!;

    // Sweep across row and leave before dwell expires: no prefetch.
    fireEvent.pointerEnter(row);
    vi.advanceTimersByTime(PREFETCH_DELAY_MS - 20);
    fireEvent.pointerLeave(row);
    vi.advanceTimersByTime(PREFETCH_DELAY_MS * 2);
    expect(api.session).not.toHaveBeenCalled();

    // Dwell past threshold: triggers peek prefetch.
    fireEvent.pointerEnter(row);
    vi.advanceTimersByTime(PREFETCH_DELAY_MS);
    expect(api.session).toHaveBeenCalledTimes(1);
    expect(api.session).toHaveBeenCalledWith(session.id, 30, 0, undefined, undefined, true);
  });

  it('cancels focus dwell on blur before prefetch fires', () => {
    const { container } = renderRow();
    const row = container.querySelector('tr')!;

    fireEvent.focus(row);
    vi.advanceTimersByTime(PREFETCH_DELAY_MS - 20);
    fireEvent.blur(row);
    vi.advanceTimersByTime(PREFETCH_DELAY_MS * 2);
    expect(api.session).not.toHaveBeenCalled();
  });
});
