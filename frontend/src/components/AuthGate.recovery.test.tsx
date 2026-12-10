// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { AuthGate } from './AuthGate';
import { useAuthStore } from '../lib/authStore';
import { api } from '../lib/api';

describe('AuthGate automatic recovery after failed forced Retry', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    sessionStorage.clear();
    useAuthStore.setState({
      checking: true,
      authRequired: false,
      authenticated: true,
      error: null,
      submitting: false,
    });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    sessionStorage.clear();
  });

  it('continues automatic 2s recovery after a manual forced Retry fails transiently', async () => {
    // 1st probe hangs past the 8s timeout; 2nd probe (forced Retry) fails transiently;
    // 3rd probe (automatic 2s retry) succeeds without another click.
    const stalled = new Promise<{ authRequired: boolean; authenticated: boolean }>(() => {});
    const authMeSpy = vi.spyOn(api, 'authMe')
      .mockReturnValueOnce(stalled)
      .mockRejectedValueOnce(new Error('backend still starting'))
      .mockResolvedValueOnce({ authRequired: false, authenticated: true });

    render(
      <AuthGate>
        <div>App ready</div>
      </AuthGate>,
    );

    // Advance past 8s timeout so the Retry button appears.
    await act(async () => { await vi.advanceTimersByTimeAsync(8_100); });
    const retryBtn = screen.getByRole('button', { name: /retry/i });

    // Click Retry: fires probe #2 which fails transiently.
    await act(async () => {
      fireEvent.click(retryBtn);
      await Promise.resolve();
    });
    expect(authMeSpy).toHaveBeenCalledTimes(2);
    expect(screen.queryByText('App ready')).toBeNull();

    // Without another click, automatic 2s backoff fires probe #3 and recovers.
    await act(async () => { await vi.advanceTimersByTimeAsync(2_100); });
    expect(authMeSpy).toHaveBeenCalledTimes(3);
    expect(screen.getByText('App ready')).toBeInTheDocument();
  });
});
