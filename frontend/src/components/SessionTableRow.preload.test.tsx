// @vitest-environment jsdom
import { fireEvent, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import type { Session } from '../lib/api';
import { renderWithQuery } from '../test/renderWithQuery';
import { SessionTableRow } from './SessionTableRow';

const load = vi.hoisted(() => vi.fn(() => { throw new Error('offline'); }));
vi.mock('../pages/session-detail', load);

// Vitest fails the run on an unhandled rejection, which is the regression here.
it('ignores a failed page preload, which the route reports when opened', async () => {
  const session = { id: 'ses_1', platform: 'opencode', title: 'Row', directory: '/repo', status: 'done', timeCreated: 1, timeUpdated: 1, messageCount: 1, durationMs: 1 } as Session;
  renderWithQuery(<MemoryRouter><table><tbody>
    <SessionTableRow session={session} depth={0} archiving={false} onArchive={vi.fn()} />
  </tbody></table></MemoryRouter>);
  for (const event of [fireEvent.focus, fireEvent.pointerEnter]) {
    load.mockClear();
    event(screen.getByRole('row'));
    await vi.waitFor(() => expect(load).toHaveBeenCalled());
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
});
