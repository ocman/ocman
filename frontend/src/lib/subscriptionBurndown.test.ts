import { describe, expect, it } from 'vitest';
import { burndownLayout, burndownState, comparisonPanels, evenUseLine, quotaPeriodStart, timeTicks } from './subscriptionBurndown';
import type { SubscriptionHistoryGroup, SubscriptionHistorySeries } from './subscriptionHistorySeries';

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const now = Date.parse('2026-12-16T12:00:00Z');

function quota(label: string, used: number | null, options: { at?: number; resetsAt?: number; key?: string } = {}): SubscriptionHistorySeries {
  const at = options.at ?? now;
  return {
    key: options.key ?? `window:${label}`, label, data: [{ x: at, y: used }],
    periods: used === null ? [] : [{ from: at - DAY, to: at, peak: used, resetsAt: options.resetsAt }],
  };
}

describe('quotaPeriodStart', () => {
  it.each([
    ['7 days · Fable', '2026-12-20T08:00:00Z', '2026-12-13T08:00:00.000Z'],
    ['Workspace monthly budget', '2027-01-01T00:00:00Z', '2026-12-01T00:00:00.000Z'],
    ['Monthly', '2026-03-31T00:00:00Z', '2026-02-28T00:00:00.000Z'],
  ])('starts %s ending %s at %s', (label, reset, start) => {
    expect(new Date(quotaPeriodStart(label, Date.parse(reset)) ?? 0).toISOString()).toBe(start);
  });

  it('does not guess an unknown period or a missing reset', () => {
    expect(quotaPeriodStart('Rolling', now)).toBeUndefined();
    expect(quotaPeriodStart('7 days', undefined)).toBeUndefined();
  });
});

describe('burndownState', () => {
  const interval = 300_000;
  it.each([
    ['missing', quota('7 days', null)],
    ['stale', quota('7 days', 40, { at: now - HOUR, resetsAt: now + DAY })],
    ['stale', quota('7 days', 40, { resetsAt: now - 1 })],
    ['unused', quota('7 days', 0, { resetsAt: now + 7 * DAY })],
    ['empty', quota('7 days', 100, { resetsAt: now + DAY })],
    ['unknown', quota('Rolling', 40, { resetsAt: now + DAY })],
    ['unknown', quota('7 days', 40)],
    ['early', quota('7 days', 17, { resetsAt: now + 6.5 * DAY })],
  ])('reports %s', (kind, series) => {
    expect(burndownState(series, now, interval).kind).toBe(kind);
  });

  it('projects the average pace to the reset or to the moment nothing is left', () => {
    expect(burndownState(quota('7 days', 40, { resetsAt: now + 3 * DAY }), now, interval))
      .toMatchObject({ kind: 'lasts', left: 60, end: { x: now + 3 * DAY, y: 30 } });
    expect(burndownState(quota('7 days', 80, { resetsAt: now + 3 * DAY }), now, interval))
      .toMatchObject({ kind: 'runs-out', left: 20, end: { x: now + DAY, y: 0 } });
  });
});

describe('evenUseLine', () => {
  it('falls from full to empty, stops at an early reset, and skips unused periods', () => {
    const min = now - 10 * DAY;
    const line = evenUseLine('7 days', [
      { from: min, to: now - 5 * DAY, peak: 50, resetsAt: now - 3 * DAY },
      { from: now - 5 * DAY, to: now - 2 * DAY, peak: 0, resetsAt: now },
      { from: now - 2 * DAY, to: now, peak: 10, resetsAt: now + 5 * DAY },
    ], min, now + 5 * DAY);
    expect(line).toEqual([
      { x: min, y: 100 }, { x: now - 5 * DAY, y: 100 * 2 / 7 }, { x: now - 5 * DAY, y: null },
      { x: now - 2 * DAY, y: 100 }, { x: now + 5 * DAY, y: 0 }, { x: now + 5 * DAY, y: null },
    ]);
  });

  it('is empty for quotas without a known period or outside the range', () => {
    expect(evenUseLine('Rolling', [{ from: 0, to: 1, peak: 5, resetsAt: now }], 0, now)).toEqual([]);
    expect(evenUseLine('7 days', [{ from: 0, to: 1, peak: 5, resetsAt: now - DAY }], now, now + DAY)).toEqual([]);
  });
});

describe('burndownLayout', () => {
  const labels = (items: SubscriptionHistorySeries[]) => items.map(item => item.label);
  it('plots used long quotas, turns short windows into strips and names the unused ones', () => {
    const layout = burndownLayout([quota('5 hours', 10), quota('7 days', 20), quota('7 days · Fable', 0), quota('30 days', 5, { at: 0 })], now - DAY);
    expect([labels(layout.plots), labels(layout.strips), labels(layout.unused)]).toEqual([['7 days'], ['5 hours'], ['7 days · Fable']]);
  });

  it('plots a short window when there is nothing longer, and one quota when none was used', () => {
    expect(burndownLayout([quota('5 hours', 10)], 0)).toMatchObject({ plots: [{ label: '5 hours' }], strips: [] });
    const idle = burndownLayout([quota('7 days', 0), quota('7 days · Fable', 0)], 0);
    expect([labels(idle.plots), labels(idle.unused)]).toEqual([['7 days'], ['7 days · Fable']]);
  });
});

describe('comparisonPanels', () => {
  const group = (id: string, name: string, series: SubscriptionHistorySeries[], platformName?: string): SubscriptionHistoryGroup => ({ id, name, series, platformName });
  it('groups windows across accounts, shortest first, with budgets last and unused windows named', () => {
    const { panels, unused } = comparisonPanels([
      group('a', 'Work', [quota('7 days', 20), quota('5 hours', 10), quota('7 days · Fable', 0)], 'Claude Code'),
      group('b', 'Work', [quota('Rolling', 1), quota('7 days', 30)], 'Codex'),
      group('c', 'Zen', [quota('Monthly', 7, { key: 'budget:m' }), quota('5 hours', 3, { at: 0 })]),
    ], now - DAY);
    expect(panels.map(panel => [panel.title, panel.lines.map(line => `${line.label}=${line.latest}`)])).toEqual([
      ['5 hours', ['Work (Claude Code)=10']],
      ['7 days', ['Work (Claude Code)=20', 'Work (Codex)=30']],
      ['Rolling', ['Work (Codex)=1']],
      ['Budgets', ['Zen · Monthly=7']],
    ]);
    expect(unused).toEqual(['7 days · Fable']);
  });

  it('still shows windows when no account used any', () => {
    expect(comparisonPanels([group('a', 'Work', [quota('7 days', 0)])], 0)).toMatchObject({ panels: [{ title: '7 days' }], unused: [] });
  });
});

describe('timeTicks', () => {
  it.each([[1, false], [7, true], [90, true], [900, true]])('keeps %s days to at most nine ticks', (span, days) => {
    const ticks = timeTicks(now - span * DAY, now);
    expect(ticks.days).toBe(days);
    expect(ticks.values.length).toBeGreaterThan(5);
    expect(ticks.values.length).toBeLessThanOrEqual(9);
    if (days) expect(ticks.values.every(value => new Date(value).getHours() === 0)).toBe(true);
  });
});
