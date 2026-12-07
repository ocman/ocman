// @vitest-environment jsdom
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import * as Toast from '@radix-ui/react-toast';
import { RateLimitBanner } from './RateLimitBanner';
import type { SessionNotice } from '../lib/api';

function makeNotice(overrides: Partial<SessionNotice> = {}): SessionNotice {
  return {
    kind: 'rate_limit',
    message: 'rate limit exceeded',
    retryAt: 0,
    attempt: 0,
    ...overrides,
  };
}

function renderBanner(notice: SessionNotice) {
  return render(
    <Toast.Provider>
      <RateLimitBanner notice={notice} onChangeModel={() => {}} />
      <Toast.Viewport />
    </Toast.Provider>,
  );
}

afterEach(() => {
  vi.useRealTimers();
});

describe('RateLimitBanner', () => {
  it('renders generic error notices', () => {
    renderBanner({ kind: 'error', message: 'x', retryAt: 0, attempt: 0 });
    expect(screen.getByText(/Error/)).toBeInTheDocument();
    expect(screen.getByText(/x/)).toBeInTheDocument();
  });

  it('names the model a session switched to', () => {
    renderBanner(makeNotice({ kind: 'model_switch', message: 'Switched to b/y: a ran out of quota' }));
    expect(screen.getByText(/Switched model/)).toBeInTheDocument();
    expect(screen.getByText(/Switched to b\/y/)).toBeInTheDocument();
  });

  it('counts down to the earliest recovery when every model is cooled down', () => {
    renderBanner(makeNotice({ kind: 'models_exhausted', message: 'nothing was sent', retryAt: Date.now() + 120_000 }));
    expect(screen.getByText(/All models cooled down/)).toBeInTheDocument();
    expect(screen.getByText(/Earliest recovers in/)).toBeInTheDocument();
    expect(screen.queryByText(/Retrying in/)).not.toBeInTheDocument();
  });

  it('labels live retry notices as retrying', () => {
    renderBanner({ kind: 'retry', message: 'provider request failed', retryAt: 0, attempt: 1 });
    expect(screen.getByText(/Retrying/)).toBeInTheDocument();
    expect(screen.getByText(/provider request failed/)).toBeInTheDocument();
  });

  it('suggests changing the model for rate limits', () => {
    const onChangeModel = vi.fn();
    render(
      <Toast.Provider>
        <RateLimitBanner notice={makeNotice()} onChangeModel={onChangeModel} />
        <Toast.Viewport />
      </Toast.Provider>,
    );

    expect(screen.getByText('Try another model to continue.')).toBeInTheDocument();
    screen.getByRole('button', { name: 'Change model' }).click();
    expect(onChangeModel).toHaveBeenCalledOnce();
  });

  it('stops showing the countdown once it reaches zero', () => {
    vi.useFakeTimers({ shouldAdvanceTime: false });
    vi.setSystemTime(new Date('2025-01-01T00:00:00Z'));

    const retryAt = Date.now() + 2_000; // 2 seconds
    renderBanner(makeNotice({ retryAt }));

    expect(screen.getByText(/Retrying in/)).toBeInTheDocument();

    // Advance past the deadline
    act(() => { vi.advanceTimersByTime(3_000); });
    expect(screen.queryByText(/Retrying in/)).not.toBeInTheDocument();
  });

  it('updates the countdown immediately when the notice changes', () => {
    vi.useFakeTimers();
    const { rerender } = render(<RateLimitBanner notice={makeNotice({ retryAt: Date.now() + 60_000 })} />);
    expect(screen.getByText(/~1m/)).toBeInTheDocument();
    rerender(<RateLimitBanner notice={makeNotice({ retryAt: 0 })} />);
    expect(screen.queryByText(/Retrying in/)).toBeNull();
  });

});
