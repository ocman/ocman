// @vitest-environment jsdom
import { render, screen, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { accountColorSlots } from '../lib/subscriptionBurndown';
import type { SubscriptionHistoryGroup, SubscriptionHistorySeries } from '../lib/subscriptionHistorySeries';
import { SubscriptionBurndown } from './SubscriptionBurndown';
import { SubscriptionComparison } from './SubscriptionComparison';

const chart = vi.hoisted(() => vi.fn());
vi.mock('react-chartjs-2', () => ({ Line: (props: { 'aria-label': string }) => { chart(props); return <div role="img" aria-label={props['aria-label']} />; } }));

const DAY = 86_400_000;
const now = Date.parse('2026-12-16T12:00:00Z');
const range = { days: 7, min: now - 7 * DAY, now, sampleIntervalMs: 300_000 };
const quota = (label: string, y: number, left = 3 * DAY, at = now): SubscriptionHistorySeries => ({
  key: `window:${label}`, label, data: [{ x: at, y }], periods: [{ from: now - 2 * DAY, to: at, peak: y, resetsAt: now + left }],
});
function mount(View: typeof SubscriptionBurndown, series: SubscriptionHistorySeries[]) {
  const groups: SubscriptionHistoryGroup[] = [{ id: 'a', name: 'Work', platformName: 'Codex', series }];
  render(<View groups={groups} colors={new Map([['a', '#3987e5']])} range={range} projectionType="average" onProjectionChange={vi.fn()} />);
}

describe('SubscriptionBurndown', () => {
  beforeEach(() => vi.resetAllMocks());

  it('warns when the average pace empties the quota before its reset', () => {
    mount(SubscriptionBurndown, [quota('7 days', 80), quota('5 hours', 30, DAY / 12), quota('7 days · Fable', 0)]);
    const card = within(screen.getByRole('region', { name: 'Work' }));
    expect(card.getByText('20% left')).toBeInTheDocument();
    expect(card.getByText(/^At this pace, empty Dec 17/)).toHaveAttribute('data-tone', 'warning');
    expect(card.getByText(/^Resets Dec 19/)).toBeInTheDocument();
    expect(card.getByRole('img', { name: '5 hours: 1 window used, highest 30%' }).children).toHaveLength(1);
    expect(card.getByText('Not used in this period: 7 days · Fable')).toBeInTheDocument();
    const { data, options } = chart.mock.lastCall?.[0] ?? {};
    expect(data.datasets[0].data).toEqual([{ x: now, y: 20 }]);
    expect(data.datasets[2].data).toEqual([{ x: now, y: 20 }, { x: now + DAY, y: 0 }]);
    expect(options.scales.x.max).toBe(now + 3 * DAY);
  });

  it.each([
    ['On pace to last', quota('7 days', 40)],
    ['Too early to project', quota('7 days', 10, 6.5 * DAY)],
    ['Used up', quota('7 days', 100)],
  ])('explains "%s"', (note, series) => {
    mount(SubscriptionBurndown, [series]);
    expect(screen.getByText(note)).toBeInTheDocument();
  });

  it('dates an old reading instead of projecting it', () => {
    mount(SubscriptionBurndown, [quota('7 days', 40, 3 * DAY, now - DAY)]);
    expect(screen.getByText(/^Last reading Dec 15/)).toBeInTheDocument();
    expect(chart.mock.lastCall?.[0].data.datasets[2].data).toEqual([]);
  });

  it('names each plot of an account with several used quotas', () => {
    mount(SubscriptionBurndown, [quota('7 days', 40), quota('30 days', 20)]);
    expect(screen.getAllByRole('img').map(image => image.getAttribute('aria-label'))).toEqual(['Work 7 days subscription usage history', 'Work 30 days subscription usage history']);
  });

  it('keeps an account without readings in the period visible', () => {
    mount(SubscriptionBurndown, [quota('7 days', 40, DAY, now - 9 * DAY)]);
    expect(screen.getByText('No readings in this period.')).toBeInTheDocument();
    expect(chart).not.toHaveBeenCalled();
  });

  it('names an account whose quotas were all idle instead of plotting it', () => {
    mount(SubscriptionBurndown, [quota('7 days', 0)]);
    expect(screen.getByText('Not used in this period: 7 days')).toBeInTheDocument();
    expect(screen.queryByText('No readings in this period.')).not.toBeInTheDocument();
    expect(chart).not.toHaveBeenCalled();
  });

  it('shows a quota that was used before its latest reset as not used yet', () => {
    const reset = quota('7 days', 0);
    reset.data.unshift({ x: now - 3 * DAY, y: 50 });
    mount(SubscriptionBurndown, [reset]);
    expect(screen.getByText('Not used yet')).toBeInTheDocument();
  });
});

describe('SubscriptionComparison', () => {
  beforeEach(() => vi.resetAllMocks());

  it('plots usage per window and marks a missing latest reading', () => {
    const missing = quota('5 hours', 30);
    missing.data.push({ x: now + 1, y: null });
    mount(SubscriptionComparison, [quota('7 days', 40), missing, quota('7 days · Fable', 0)]);
    expect(within(screen.getByRole('region', { name: '7 days' })).getByRole('listitem')).toHaveTextContent('Work40% used');
    expect(within(screen.getByRole('region', { name: '5 hours' })).getByRole('listitem')).toHaveTextContent('WorkNo reading');
    expect(screen.getByText('Not used in this period: Work · 7 days · Fable')).toBeInTheDocument();
  });

  it('explains a period without readings', () => {
    mount(SubscriptionComparison, []);
    expect(screen.getByText('No readings in this period.')).toBeInTheDocument();
  });

  it('draws budgets of one account with different line styles', () => {
    mount(SubscriptionComparison, [{ ...quota('Monthly', 40), key: 'budget:1' }, { ...quota('Team', 20), key: 'budget:2' }]);
    const datasets = chart.mock.lastCall?.[0].data.datasets;
    expect(datasets[0].borderColor).toBe(datasets[1].borderColor);
    expect(datasets[0].borderDash).not.toEqual(datasets[1].borderDash);
    expect(screen.getAllByRole('listitem').map(item => item.querySelector('svg line')?.getAttribute('stroke-dasharray'))).toEqual([null, '6 3']);
  });

  it('keeps two current accounts apart after a longer range used up the palette', () => {
    const ids = Array.from({ length: 10 }, (_, index) => `account-${index}`);
    const slots = accountColorSlots(ids);
    const colors = new Map(ids.map(id => [id, `color-${Math.min(slots.get(id) ?? 0, 8)}`]));
    const groups = ids.slice(-2).map(id => ({ id, name: id, series: [quota('7 days', 40)] }));
    render(<SubscriptionComparison groups={groups} colors={colors} range={range} />);
    const strokes = chart.mock.lastCall?.[0].data.datasets.map((set: { borderColor: string; borderDash: number[] }) => `${set.borderColor} ${set.borderDash.join(' ')}`.trim());
    expect(new Set(strokes).size).toBe(2);
    const legend = screen.getAllByRole('listitem').map(item => {
      const line = item.querySelector('svg line');
      return `${line?.getAttribute('stroke')} ${line?.getAttribute('stroke-dasharray') ?? ''}`.trim();
    });
    expect(legend).toEqual(strokes);
  });
});
