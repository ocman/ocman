import type { Chart, Scale } from 'chart.js';
import { describe, expect, it, vi } from 'vitest';
import { nowMarker, subscriptionChartOptions, SUBSCRIPTION_AXIS_WIDTH } from './subscriptionChartOptions';

const now = new Date(2026, 11, 16, 12).getTime();
const DAY = 86_400_000;

describe('subscriptionChartOptions', () => {
  it('labels days or hours and pins the plot edges', () => {
    const week = subscriptionChartOptions(now - 7 * DAY, now, 'left');
    expect(week.scales.x.ticks.callback(now)).toBe('Dec 16');
    expect(subscriptionChartOptions(now - DAY, now, 'left').scales.x.ticks.callback(now)).toBe('12:00');
    const axis = { ticks: [], paddingLeft: 9, paddingRight: 9, width: 0 } as unknown as Scale;
    week.scales.x.afterBuildTicks(axis);
    week.scales.x.afterFit(axis);
    week.scales.y.afterFit(axis);
    expect(axis).toMatchObject({ paddingLeft: 0, paddingRight: 0, width: SUBSCRIPTION_AXIS_WIDTH });
    expect(axis.ticks).toHaveLength(7);
  });

  it.each([[25.49, '25%'], [25.5, '26%'], [0, '0%'], [100, '100%']])('rounds %s percent to %s', (value, expected) => {
    const options = subscriptionChartOptions(now - DAY, now, 'used');
    expect(options.scales.y.ticks.callback(value)).toBe(expected);
    const { title, label } = options.plugins.tooltip.callbacks;
    expect(label({ dataset: { label: 'Work' }, parsed: { y: value } })).toBe(`Work: ${expected} used`);
    expect(title([])).toBe('');
    expect(title([{ parsed: { x: now } }])).toContain('Dec 16, 2026');
  });
});

describe('nowMarker', () => {
  it.each([[50, 1], [100, 0]])('at pixel %s draws %s lines', (pixel, lines) => {
    const ctx = { save: vi.fn(), restore: vi.fn(), beginPath: vi.fn(), moveTo: vi.fn(), lineTo: vi.fn(), stroke: vi.fn(), fillText: vi.fn() };
    const chart = { ctx, chartArea: { top: 0, bottom: 80, right: 100 }, scales: { x: { getPixelForValue: () => pixel } } } as unknown as Chart<'line'>;
    void nowMarker(now).afterDatasetsDraw?.call({} as never, chart, {} as never, {} as never, false);
    expect(ctx.stroke).toHaveBeenCalledTimes(lines);
  });
});
