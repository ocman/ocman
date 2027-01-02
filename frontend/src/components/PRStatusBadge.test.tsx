// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { PRStatusBadge } from './PRStatusBadge';

it.each([
  ['unknown', 'draft', 'Draft', false],
  ['success', 'draft', 'Draft', false],
  ['pending', 'pending', 'Draft, Checks running', false],
  ['failure', 'failure', 'Draft, Some checks failed', false],
] as const)('keeps the draft pencil when CI is %s', (ci, tone, label, slashed) => {
  render(<PRStatusBadge status="draft" ci={ci} mergeable={true} />);

  const badge = screen.getByRole('img', { name: `PR status: ${label}` });
  expect(badge).toHaveAttribute('data-pr-tone', tone);
  expect(badge.querySelector('i')).toHaveClass('bi-pencil');
  expect(badge.querySelector('[data-slashed]') !== null).toBe(slashed);
});

const failedWithOneRunning = [{ name: 'lint', state: 'failure' }, { name: 'build', state: 'pending' }] as const;

it('shows an unslashed yellow open badge for failed checks while other checks run', () => {
  render(<PRStatusBadge status="open" ci="failure" checks={failedWithOneRunning} />);

  const badge = screen.getByRole('img', { name: /Checks running, Some checks failed/ });
  expect(badge).toHaveAttribute('data-pr-tone', 'pending');
  expect(badge.querySelector('i')).toHaveClass('bi-circle-half');
  expect(badge.querySelector('[data-slashed]')).toBeNull();
});

// Regression: a check that never reported back kept a failed draft "running" for weeks.
it('does not show a draft with failed checks as running', () => {
  render(<PRStatusBadge status="draft" ci="failure" checks={failedWithOneRunning} />);

  const badge = screen.getByRole('img', { name: 'PR status: Draft, Some checks failed' });
  expect(badge).toHaveAttribute('data-pr-tone', 'failure');
  expect(badge.querySelector('i')).toHaveClass('bi-pencil');
});

it.each([
  ['open', 'pending', 'Open, Checks running'],
  ['draft', 'success', 'Draft'],
] as const)('slashes an explicitly unmergeable %s PR even if CI is %s', (status, ci, label) => {
  render(<PRStatusBadge status={status} ci={ci} mergeable={false} />);

  const badge = screen.getByRole('img', { name: `PR status: ${label}, Not mergeable` });
  expect(badge.querySelector('[data-slashed]')).toBeInTheDocument();
});

it.each([
  ['open', 'unverified'],
  ['draft', 'unverified'],
  ['merged', 'merged'],
  ['closed', 'closed'],
] as const)('shows a last known %s status with the %s tone', (status, tone) => {
  render(<PRStatusBadge status={status} verification="status-unverified" />);
  expect(screen.getByRole('img', { name: /Last known/ })).toHaveAttribute('data-pr-tone', tone);
});
