// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import { RelativeTime } from './RelativeTime';

describe('RelativeTime', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-01-01T12:00:00Z'));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('clears its timer on unmount', () => {
    const { unmount } = render(<RelativeTime iso="2026-01-01T11:59:55Z" />);
    expect(vi.getTimerCount()).toBe(1);
    unmount();
    expect(vi.getTimerCount()).toBe(0);
  });

  it('refreshes compact timestamps at the activity boundary rather than mount time', () => {
    render(<RelativeTime iso="2026-01-01T11:59:01Z" compact />);
    expect(screen.getByText('now')).toBeInTheDocument();
    act(() => { vi.advanceTimersByTime(2_000); });
    expect(screen.getByText('1m')).toBeInTheDocument();
    act(() => { vi.advanceTimersByTime(59_000); });
    expect(screen.getByText('2m')).toBeInTheDocument();
  });
});

