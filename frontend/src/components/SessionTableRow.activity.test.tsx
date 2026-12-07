// @vitest-environment jsdom
import { fireEvent, screen } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { renderWithQuery as render } from '../test/renderWithQuery';
import type { Session } from '../lib/api';
import { SessionTable } from './SessionTable';

vi.mock('../lib/useIsPhone', () => ({ useIsPhone: vi.fn(() => false) }));
vi.mock('../lib/useGitInfo', () => ({ useGitInfo: () => ({ infos: {} }) }));
vi.mock('../lib/clipboard', () => ({ copyTextToClipboard: vi.fn(async () => true) }));

function CurrentPath() {
  return <span>{useLocation().pathname}</span>;
}

const session = (over: Partial<Session>) => ({
  id: 'ses_1', platform: 'opencode', title: 'One prompt', directory: '/src/foo', status: 'done', seen: true,
  messageCount: 1, durationMs: 1_245_000, timeCreated: 1000, timeUpdated: 1000, ...over,
} as Session);

it('keeps copy clicks in the table and lets ordinary row clicks open the session', async () => {
  render(<MemoryRouter initialEntries={['/sessions']}>
    <CurrentPath />
    <SessionTable showProject={false} sessions={[session({})]} />
  </MemoryRouter>);
  fireEvent.click(screen.getByRole('button', { name: 'Copy session ID' }));
  expect(await screen.findByText('Copied!')).toBeInTheDocument();
  expect(screen.getByText('/sessions')).toBeInTheDocument();
  fireEvent.click(screen.getByTitle('1 prompt'));
  expect(screen.getByText('/session/ses_1')).toBeInTheDocument();
});
