// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useProviderUsageHistory } from '../lib/providerUsageHistory';
import { SubscriptionUsageHistory } from './SubscriptionUsageHistory';

const chart = vi.hoisted(() => vi.fn());
vi.mock('../lib/providerUsageHistory', () => ({ useProviderUsageHistory: vi.fn() }));
vi.mock('react-chartjs-2', () => ({ Line: (props: { 'aria-label': string }) => { chart(props); return <div role="img" aria-label={props['aria-label']} />; } }));

function Location() { return <div data-testid="location">{useLocation().search}</div>; }
function mount(path = '/analytics/subscription') {
  return render(<MemoryRouter initialEntries={[path]}><SubscriptionUsageHistory /><Location /></MemoryRouter>);
}
const data = { sampleIntervalMs: 300000, samples: [{ sampledAt: 1793548800000, provider: {
  id: 'codex', name: 'Codex', status: 'ok', windows: [{ name: '5 hours', usedPercent: 20 }],
} }] };

describe('SubscriptionUsageHistory', () => {
  beforeEach(() => {
    vi.resetAllMocks();
    vi.useFakeTimers({ now: 1793548800000 });
  });
  afterEach(() => vi.useRealTimers());

  it('graphs observed utilization and preserves URL scope when changing period', () => {
    vi.mocked(useProviderUsageHistory).mockReturnValue({ data, dataUpdatedAt: 1793548800000, refetch: vi.fn() } as never);
    mount('/analytics/subscription?days=90&subscriptionDays=30&remoteId=local');
    expect(useProviderUsageHistory).toHaveBeenCalledWith(30);
    expect(screen.getByRole('heading', { name: 'Subscription burndown' })).toBeInTheDocument();
    expect(screen.getByRole('img', { name: 'Codex subscription usage history' })).toBeInTheDocument();
    const props = chart.mock.lastCall?.[0];
    expect(props.data.datasets[0]).toMatchObject({ label: '5 hours', pointRadius: 0, spanGaps: false, data: [{ x: 1793548800000, y: 80 }] });
    fireEvent.change(screen.getByRole('combobox', { name: 'History period' }), { target: { value: '1' } });
    expect(useProviderUsageHistory).toHaveBeenLastCalledWith(1);
    expect(screen.getByTestId('location')).toHaveTextContent('?days=90&subscriptionDays=1&remoteId=local');
  });

  it('shows initial loading, then explains why new histories are empty', () => {
    vi.mocked(useProviderUsageHistory).mockReturnValue({ isLoading: true } as never);
    const view = mount('/analytics/subscription?subscriptionDays=invalid');
    expect(useProviderUsageHistory).toHaveBeenCalledWith(7);
    expect(screen.getByRole('status', { name: 'Loading subscription history' })).toBeInTheDocument();
    vi.mocked(useProviderUsageHistory).mockReturnValue({ data: { ...data, samples: [] } } as never);
    view.rerender(<MemoryRouter><SubscriptionUsageHistory /></MemoryRouter>);
    expect(screen.getByText(/History starts with the next successful platform reading/)).toBeInTheDocument();
  });

  it('shows a dedicated error with Retry when history could not be loaded', () => {
    const refetch = vi.fn();
    vi.mocked(useProviderUsageHistory).mockReturnValue({ error: new Error('History read failed'), refetch } as never);
    mount();
    expect(screen.getByRole('alert', { name: 'Subscription history unavailable' })).toHaveTextContent('History read failed');
    expect(screen.queryByText(/History starts with/)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(refetch).toHaveBeenCalledOnce();
  });

  it('keeps the last successful graph visible during refresh failures and retries', () => {
    const refetch = vi.fn();
    vi.mocked(useProviderUsageHistory).mockReturnValue({ data, dataUpdatedAt: 1793548800000, error: new Error('History read failed'), isLoading: true, refetch } as never);
    mount();
    expect(screen.getByRole('img')).toBeInTheDocument();
    expect(screen.queryByRole('status', { name: 'Loading subscription history' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }));
    expect(refetch).toHaveBeenCalledTimes(2);
  });

  it('switches to the account comparison and keeps the view in the URL', () => {
    vi.mocked(useProviderUsageHistory).mockReturnValue({ data, dataUpdatedAt: 1793548800000, refetch: vi.fn() } as never);
    mount('/analytics/subscription?subscriptionDays=30');
    expect(screen.getByRole('tab', { name: 'Burndown' })).toHaveAttribute('aria-selected', 'true');
    fireEvent.mouseDown(screen.getByRole('tab', { name: 'Compare accounts' }));
    expect(screen.getByTestId('location')).toHaveTextContent('?subscriptionDays=30&subscriptionView=compare');
    expect(screen.getByRole('img', { name: '5 hours usage by account' })).toBeInTheDocument();
    expect(screen.queryByRole('img', { name: 'Codex subscription usage history' })).not.toBeInTheDocument();
  });

  it('restores the comparison from the URL and starts all history at its first reading', () => {
    vi.setSystemTime(1793548800000 + 86_400_000);
    vi.mocked(useProviderUsageHistory).mockReturnValue({ data, dataUpdatedAt: 1793548800000 + 86_400_000, refetch: vi.fn() } as never);
    mount('/analytics/subscription?subscriptionDays=0&subscriptionView=compare');
    expect(screen.getByRole('tab', { name: 'Compare accounts' })).toHaveAttribute('aria-selected', 'true');
    expect(chart.mock.lastCall?.[0].options.scales.x).toMatchObject({ min: 1793548800000, max: 1793548800000 + 86_400_000 });
  });

  it('switches the projection and summary together and expires the selected line when stale', () => {
    const at = 1793548800000;
    const sampleIntervalMs = 300_000;
    const reset = at + 3 * 86_400_000;
    const week = { sampleIntervalMs, samples: [2, 1, 0].map(offset => ({
      sampledAt: at - offset * sampleIntervalMs,
      provider: { id: 'codex', name: 'Codex', status: 'ok', windows: [
        { name: '7 days', usedPercent: 40 - offset, resetsAt: new Date(reset).toISOString() },
      ] },
    })) };
    vi.mocked(useProviderUsageHistory).mockReturnValue({ data: week, dataUpdatedAt: at, error: new Error('Offline'), refetch: vi.fn() } as never);
    mount('/analytics/subscription?remoteId=local');
    expect(screen.getByRole('radio', { name: 'Average pace' })).toBeChecked();
    expect(screen.getByText('On pace to last')).toBeInTheDocument();
    expect(chart.mock.lastCall?.[0].data.datasets.slice(2)).toMatchObject([
      { label: 'Average-pace projection', data: [{ x: at, y: 60 }, { x: reset, y: 30 }] },
    ]);
    fireEvent.click(screen.getByRole('radio', { name: 'Recent pace' }));
    expect(screen.getByRole('radio', { name: 'Recent pace' })).toBeChecked();
    expect(screen.getByTestId('location')).toHaveTextContent('?remoteId=local&subscriptionProjection=recent');
    expect(screen.getByText(/^At this pace, empty/)).toBeInTheDocument();
    expect(chart.mock.lastCall?.[0].data.datasets.slice(2)).toMatchObject([
      { label: 'Recent-pace projection', data: [{ x: at, y: 60 }, { x: at + 60 * sampleIntervalMs, y: 0 }] },
    ]);
    fireEvent.click(screen.getByRole('radio', { name: 'Average pace' }));
    expect(screen.getByText('On pace to last')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('radio', { name: 'Recent pace' }));
    act(() => { vi.advanceTimersByTime(16 * 60_000); });
    expect(screen.queryByText('On pace to last')).not.toBeInTheDocument();
    expect(screen.getByText(/^Last reading/)).toBeInTheDocument();
    expect(screen.getByText('60% left')).toBeInTheDocument();
    expect(chart.mock.lastCall?.[0].data.datasets.slice(2)).toMatchObject([{ label: 'Recent-pace projection', data: [] }]);
  });

  it('restores recent pace from the URL and explains when more readings are needed', () => {
    const sample = data.samples[0];
    const windows = [{ name: '7 days', usedPercent: 40, resetsAt: new Date(sample.sampledAt + 86_400_000).toISOString() }];
    const history = { ...data, samples: [{ ...sample, provider: { ...sample.provider, windows } }] };
    vi.mocked(useProviderUsageHistory).mockReturnValue({ data: history, dataUpdatedAt: sample.sampledAt, refetch: vi.fn() } as never);
    mount('/analytics/subscription?subscriptionProjection=recent');
    expect(screen.getByRole('radio', { name: 'Recent pace' })).toBeChecked();
    expect(screen.getByText('Needs more readings to project')).toBeInTheDocument();
    expect(chart.mock.lastCall?.[0].data.datasets.slice(2)).toMatchObject([{ label: 'Recent-pace projection', data: [] }]);
  });
});
