// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, fireEvent, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import { SessionTableRow } from './SessionTableRow';
import { PREFETCH_DELAY_MS } from '../pages/session-detail/sessionPrefetch';
import { api, type Session } from '../lib/api';

function makeSession(id: string): Session {
  return {
    id,
    platform: 'opencode',
    title: `Table row ${id}`,
    directory: '/repo/demo',
    status: 'done',
    timeCreated: 1_700_000_000_000,
    timeUpdated: 1_700_000_000_000,
    messageCount: 3,
    durationMs: 1200,
    totalCost: 0.01,
    liveConnection: true,
  } as unknown as Session;
}

function renderRow(session: Session, extra?: { snippet?: string; summaryOnly?: boolean }) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <table>
          <tbody>
            <SessionTableRow session={session} depth={0} archiving={false} onArchive={vi.fn()} {...extra} />
          </tbody>
        </table>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('SessionTableRow hover and focus prefetch', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.spyOn(api, 'session').mockImplementation(async (id) => ({
      session: makeSession(id),
      sessionTree: [makeSession(id)],
      messages: [],
      parts: [],
      totalMessages: 0,
    }));
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('prefetches after pointer dwell and cancels when pointer leaves early', () => {
    const session = makeSession('ses_pointer_cold');
    const { container } = renderRow(session);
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

  it('prefetches on uninterrupted title-link focus dwell on a cold cache', () => {
    const session = makeSession('ses_focus_dwell_cold');
    renderRow(session);
    const link = screen.getByRole('link');

    fireEvent.focus(link);
    vi.advanceTimersByTime(PREFETCH_DELAY_MS);
    expect(api.session).toHaveBeenCalledTimes(1);
    expect(api.session).toHaveBeenCalledWith(session.id, 30, 0, undefined, undefined, true);
  });

  it('cancels title-link focus dwell on early blur before prefetch fires', () => {
    const session = makeSession('ses_focus_blur_cold');
    renderRow(session);
    const link = screen.getByRole('link');

    fireEvent.focus(link);
    vi.advanceTimersByTime(PREFETCH_DELAY_MS - 20);
    fireEvent.blur(link);
    vi.advanceTimersByTime(PREFETCH_DELAY_MS * 2);
    expect(api.session).not.toHaveBeenCalled();
  });

  it('renders a search snippet and hides unknown status, start time, metrics and archive controls on summary-only rows', () => {
    const session = { ...makeSession('ses_summary'), timeCreated: 0 };
    const { container } = renderRow(session, { snippet: '…matched message excerpt…', summaryOnly: true });
    expect(screen.getByText('…matched message excerpt…')).toBeInTheDocument();
    expect(screen.getAllByText('—')).toHaveLength(4);
    expect(container.querySelector('.status-badge')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Archive session' })).not.toBeInTheDocument();
  });
});
