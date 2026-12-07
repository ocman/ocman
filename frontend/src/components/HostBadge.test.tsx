// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import { HostBadge } from './HostBadge';

// useMultiHost gates the badge; control it per test.
const multiHost = vi.fn();
vi.mock('../lib/useCapabilities', () => ({
  useMultiHost: () => multiHost(),
}));

describe('HostBadge', () => {

  it('marks a stale (offline) host', () => {
    multiHost.mockReturnValue(true);
    render(<HostBadge remoteName="Workstation" remoteId="r1" stale />);
    const badge = screen.getByText(/Workstation/);
    expect(badge).toHaveClass('stale');
    expect(badge).toHaveTextContent('offline');
    expect(badge.getAttribute('title')).toContain('offline');
  });
});
