// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { PRRow } from './PRRow';
import { usePRMergeability } from '../../lib/usePRMergeability';
import type { PR } from '../../lib/upstreamApi';

vi.mock('../../lib/usePRMergeability');

const pr = { number: 42, title: 'Approved PR', status: 'open', author: 'dries', host: 'example.com', repo: 'dries/ocman', url: 'https://example.com/pr/42' } as PR;

describe('PRRow approval indicator', () => {
  it.each([true, false, null, undefined])('shows a checkmark only for confirmed approval %s', (approved) => {
    vi.mocked(usePRMergeability).mockReturnValue({ mergeable: true, approved });
    render(<PRRow pr={pr} directory="/repo" remoteId="local" remote="origin" />);
    const badge = screen.getByRole('img', { name: approved === true ? 'PR status: Open, No CI status, Approved' : 'PR status: Open, No CI status' });
    expect(badge.querySelector('svg') !== null).toBe(approved === true);
    expect(screen.getAllByRole('img')).toEqual([badge]);
  });

  it('keeps the unmergeable slash when an approved PR has conflicts', () => {
    vi.mocked(usePRMergeability).mockReturnValue({ mergeable: false, approved: true });
    render(<PRRow pr={pr} directory="/repo" remoteId="local" remote="origin" />);
    const badge = screen.getByRole('img', { name: 'PR status: Open, No CI status, Not mergeable, Approved' });
    expect(badge).toBeVisible();
    expect(badge.querySelector('[data-slashed] svg')).toHaveAttribute('aria-hidden', 'true');
  });
});
