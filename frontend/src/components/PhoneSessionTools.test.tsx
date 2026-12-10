// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import type { Session } from '../lib/api';
import { PhoneSessionTools } from './PhoneSessionTools';

vi.mock('./ProjectQuickSettings', () => ({ ProjectQuickSettings: ({ children, directory, remoteId }: { children: React.ReactNode; directory: string; remoteId?: string }) => <div data-testid="project" data-directory={directory} data-owner={remoteId}>{children}</div> }));
vi.mock('./HostBadge', () => ({ HostBadge: () => <span>Machine</span> }));

it.each([undefined, 'remote-one'])('keeps project settings scoped to the session owner %s', (remoteId) => {
  render(<MemoryRouter><PhoneSessionTools session={{ directory: '/repos/project', remoteId } as Session} /></MemoryRouter>);
  expect(screen.getByTestId('project')).toHaveAttribute('data-directory', '/repos/project');
  if (remoteId) expect(screen.getByTestId('project')).toHaveAttribute('data-owner', remoteId);
  expect(document.getElementById('phone-session-tools-slot')).toBeInTheDocument();
  expect(screen.queryByRole('button', { name: /Explore/ })).not.toBeInTheDocument();
});
