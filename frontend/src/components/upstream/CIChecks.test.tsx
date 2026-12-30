// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { CIChecks } from './CIChecks';

const failed = { state: 'pending' as const, checks: [{ name: 'build', state: 'pending' as const }], loading: false, loaded: true, error: true };

it('keeps loaded checks when a refresh fails and offers a retry', async () => {
  const retry = vi.fn();
  render(<CIChecks checks={{ ...failed, retry }} prNumber={1} />);
  expect(screen.getByText('build')).toBeInTheDocument();
  expect(screen.getByText('Could not refresh checks.')).toBeInTheDocument();
  await userEvent.click(screen.getByRole('button', { name: /retry|try again/i }));
  expect(retry).toHaveBeenCalledOnce();
});

it('reports a failed first load without a list', () => {
  render(<CIChecks checks={{ ...failed, checks: [], loaded: false }} prNumber={1} />);
  expect(screen.getByText('Failed to load checks.')).toBeInTheDocument();
  expect(screen.queryByRole('list')).not.toBeInTheDocument();
});
