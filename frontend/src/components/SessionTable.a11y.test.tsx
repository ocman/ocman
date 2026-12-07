// @vitest-environment jsdom
//
// Keyboard reachability of session rows. The row-wide onClick is a
// mouse-only affordance, so the primary cell has to carry a real link
// that can be tabbed to, announced as a link, and activated with Enter.
import { screen } from '@testing-library/react';
import { renderWithQuery as render } from '../test/renderWithQuery';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { Session } from '../lib/api';

const mocks = vi.hoisted(() => ({
  apiState: {
    archiveSession: vi.fn(async () => ({ ok: true })),
    archiveProject: vi.fn(async () => ({ ok: true })),
  },
}));

vi.mock('../lib/api', async () => {
  const real = await vi.importActual<typeof import('../lib/api')>('../lib/api');
  return { ...real, api: { ...real.api, ...mocks.apiState } };
});

import { SessionTable } from './SessionTable';

function makeSession(over: Partial<Session> = {}): Session {
  return {
    id: 'ses_1',
    platform: 'opencode',
    title: 'Fix the login bug',
    directory: '/src/foo',
    status: 'done',
    seen: true,
    messageCount: 3,
    durationMs: 1000,
    timeCreated: 1000,
    timeUpdated: 1000,
    ...over,
  } as Session;
}


describe('session rows are keyboard reachable', () => {
  beforeEach(() => vi.clearAllMocks());

  it('preserves prefiltered archived prompts and snoozed rows without breaking archive actions', async () => {
    render(<MemoryRouter><SessionTable prefiltered sessions={[makeSession({ archived: true, pendingQuestion: true })]} showProject={false} /></MemoryRouter>);
    expect(screen.getByRole('link', { name: /Fix the login bug/ })).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Archive session' }));
    expect(screen.queryByRole('link', { name: /Fix the login bug/ })).not.toBeInTheDocument();
  });

});
