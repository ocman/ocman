// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import type { Session } from '../../lib/api';
import { SidebarSessionRow } from './SidebarSessionRow';

vi.mock('../../lib/useCapabilities', () => ({ useMultiHost: () => false }));

function renderRow(remoteId: string, stale = false, onNavigateToSession = vi.fn()) {
  const session = { id: 'remote-session', platform: 'opencode', directory: '/projects/repo',
    title: 'Remote work', status: 'done', timeCreated: 1, timeUpdated: 1,
    remoteId, remoteName: 'Build host', stale } as Session;
  return render(<MemoryRouter><SidebarSessionRow session={session}
    active={false} activeId={undefined} activeDisplayStatus="done" archiving={false}
    draft={false} debugMode={false} gitInfo={undefined} onNavigateToSession={onNavigateToSession}
    onArchiveSession={vi.fn()} onPinSession={vi.fn()} /></MemoryRouter>);
}

it('keeps the host pill display-only and preserves mouse and keyboard row navigation', () => {
  const navigate = vi.fn();
  renderRow('r1', false, navigate);
  fireEvent.click(screen.getByLabelText('Build host'));
  fireEvent.keyDown(screen.getByRole('button', { name: /Remote work/ }), { key: 'Enter' });
  expect(navigate).toHaveBeenNthCalledWith(1, 'remote-session', 'opencode');
  expect(navigate).toHaveBeenNthCalledWith(2, 'remote-session', 'opencode');
});
