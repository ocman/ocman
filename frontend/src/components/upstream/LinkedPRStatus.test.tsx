// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { LinkedPRStatus } from './LinkedPRStatus';
import { usePRChecks } from '../../lib/usePRChecks';
import { prWorkflowApi, type PRLink } from '../../lib/prWorkflowApi';

vi.mock('../../lib/usePRChecks', async (original) => ({ ...await original<typeof import('../../lib/usePRChecks')>(), usePRChecks: vi.fn() }));
vi.mock('../../lib/prWorkflowApi', () => ({ prWorkflowApi: { checks: vi.fn() } }));
const link = { platform: 'r-box:opencode', sessionId: 's1', remote: { host: 'code.example.com', repo: 'other/repo', remote: '' }, remoteId: 'box', directory: '/repo', number: 42, watching: true, pr: { status: 'open', headSha: 'abcdef' } } as PRLink;
beforeEach(() => { vi.mocked(usePRChecks).mockReturnValue({ state: 'failure', checks: [], loaded: true, loading: false, error: false }); });
it.each(['open', 'draft', 'merged', 'closed'] as const)('uses one shared status badge for a %s PR', (status) => {
  render(<LinkedPRStatus link={{ ...link, pr: { ...link.pr, status } }} />);
  const expected = { open: 'Open', draft: 'Draft', merged: 'Merged', closed: 'Closed' }[status];
  const badge = screen.getByRole('img', { name: `PR status: ${expected}, Some checks failed` });
  expect(badge).toBeVisible();
  expect(screen.getByText('Some checks failed')).toBeVisible();
  expect(badge).toHaveAttribute('data-pr-tone', status === 'open' || status === 'draft' ? 'failure' : status);
  expect(screen.getAllByRole('img')).toEqual([badge]);
  expect(screen.getByText('Watching', { exact: true })).toHaveClass('watching');
});
it('reuses the owner-qualified shared check query and supports missing SHAs', () => {
  const { rerender } = render(<LinkedPRStatus link={link} />);
  const load = vi.mocked(usePRChecks).mock.calls.at(-1)![3];
  const controller = new AbortController(); load(controller.signal, true);
  expect(prWorkflowApi.checks).toHaveBeenCalledWith(link, controller.signal, true);
  rerender(<LinkedPRStatus link={{ ...link, watching: false, pr: { ...link.pr, headSha: undefined } }} />);
  expect(vi.mocked(usePRChecks).mock.calls.at(-1)![2]).toBe(false);
  expect(screen.getByText('Not watching')).not.toHaveClass('watching');
});
it('does not turn an unreadable check result into a red failure', () => {
  vi.mocked(usePRChecks).mockReturnValue({ state: 'unknown', checks: [], loaded: false, loading: false, error: true }); render(<LinkedPRStatus link={link} />);
  expect(screen.getByText('Could not load checks')).toBeVisible();
  expect(screen.getByRole('img', { name: 'PR status: Open, Could not load checks' })).toHaveAttribute('data-pr-tone', 'open');
});
it('shows running checks in text and keeps that result visible after a refresh fails', () => {
  const pending = { state: 'pending', checks: [], loaded: true, loading: false, error: false } as const;
  vi.mocked(usePRChecks).mockReturnValue({ ...pending, checks: [] });
  const draft = { ...link, pr: { ...link.pr, status: 'draft' as const } };
  const { rerender } = render(<LinkedPRStatus link={draft} />);
  expect(screen.getByText('Checks running')).toBeVisible();
  vi.mocked(usePRChecks).mockReturnValue({ ...pending, checks: [], error: true });
  rerender(<LinkedPRStatus link={draft} />);
  expect(screen.getByText('Checks running · Check refresh failed')).toBeVisible();
  expect(screen.getByRole('img', { name: 'PR status: Draft, Checks running, Check refresh failed' })).toHaveAttribute('data-pr-tone', 'pending');
});
it('names loading checks without implying they passed', () => {
  vi.mocked(usePRChecks).mockReturnValue({ state: 'unknown', checks: [], loaded: false, loading: true, error: false }); render(<LinkedPRStatus link={link} />);
  expect(screen.getByText('Loading checks…')).toBeVisible();
});
it.each([
  { state: 'failure' as const, loaded: true, error: false },
  { state: 'pending' as const, loaded: true, error: false },
  { state: 'unknown' as const, loaded: true, error: false },
  { state: 'success' as const, loaded: false, error: false },
  { state: 'success' as const, loaded: true, error: true },
])('hides merge for unverified checks %j', (checks) => {
  vi.mocked(usePRChecks).mockReturnValue({ ...checks, checks: [], loading: false });
  render(<LinkedPRStatus link={{ ...link, pr: { ...link.pr, mergeable: true } }} onMerge={vi.fn()} />);
  expect(screen.queryByRole('button', { name: 'Merge' })).not.toBeInTheDocument();
});
it.each(['open', 'draft'] as const)('keeps an %s badge neutral until its first checks arrive', (status) => {
  const checks = { state: 'unknown', checks: [], loaded: false, loading: true, error: false } as const;
  vi.mocked(usePRChecks).mockReturnValue({ ...checks, checks: [] });
  const current = { ...link, pr: { ...link.pr, status } };
  const { rerender } = render(<LinkedPRStatus link={current} />);
  expect(screen.getByRole('img', { name: /Loading checks/ })).toHaveAttribute('data-pr-tone', 'unverified');
  vi.mocked(usePRChecks).mockReturnValue({ ...checks, checks: [], state: 'success', loaded: true });
  rerender(<LinkedPRStatus link={current} />);
  expect(screen.getByRole('img')).toHaveAttribute('data-pr-tone', status);
});
it('does not wait for checks on a PR without a head commit', () => {
  vi.mocked(usePRChecks).mockReturnValue({ state: 'unknown', checks: [], loaded: false, loading: false, error: false });
  render(<LinkedPRStatus link={{ ...link, pr: { ...link.pr, headSha: undefined } }} />);
  expect(screen.getByRole('img')).toHaveAttribute('data-pr-tone', 'open');
});
