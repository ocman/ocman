// @vitest-environment jsdom
import { describe, it, expect, vi } from 'vitest';
import {
  BAR_OPTIONS_TOKS,
  BAR_OPTIONS_DURATION,
  BAR_OPTIONS_WAIT_TIME,
  BAR_OPTIONS_STACKED,
  BAR_OPTIONS_COST_BY_MODEL,
  BAR_OPTIONS_TOKENS_BY_MODEL,
  LINE_OPTIONS_CACHE,
} from './chartConfig';

describe('chartConfig', () => {

  it('leaves colours unset outside a document', async () => {
    vi.stubGlobal('document', undefined);
    try {
      vi.resetModules();
      const bare = await import('./chartConfig');
      expect(bare.CHART_COLORS.every((color) => color === '')).toBe(true);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('formats Tok/s on the y-axis of BAR_OPTIONS_TOKS', () => {
    const cb = BAR_OPTIONS_TOKS.scales.y.ticks.callback as (v: number) => string;
    expect(cb(42)).toBe('42Tok/s');
  });

  it('formats seconds on BAR_OPTIONS_DURATION', () => {
    const cb = BAR_OPTIONS_DURATION.scales.y.ticks.callback as (v: number) => string;
    expect(cb(5)).toBe('5s');
  });

  it('stacks waiting time horizontally and formats durations', () => {
    expect(BAR_OPTIONS_WAIT_TIME.indexAxis).toBe('y');
    expect(BAR_OPTIONS_WAIT_TIME.scales.x.stacked).toBe(true);
    expect(BAR_OPTIONS_WAIT_TIME.scales.y.stacked).toBe(true);
    expect(BAR_OPTIONS_WAIT_TIME.scales.x.ticks.callback(5400)).toBe('1h 30m');
    const label = BAR_OPTIONS_WAIT_TIME.plugins.tooltip.callbacks.label;
    expect(label({ dataset: { label: 'Tools' }, parsed: { x: 90 } })).toBe('Tools: 1m 30s');
    expect(label({ dataset: {}, parsed: { x: null } })).toBe(': 0s');
  });

  it('caps cache-efficiency line chart at 100', () => {
    expect(LINE_OPTIONS_CACHE.scales.y.max).toBe(100);
  });

  it('shows the stacked total in tooltips', () => {
    const verticalFooter = BAR_OPTIONS_STACKED.plugins.tooltip.callbacks.footer;
    const horizontalFooter = BAR_OPTIONS_TOKENS_BY_MODEL.plugins.tooltip.callbacks.footer;
    expect(verticalFooter([{ parsed: { y: 3 } }, { parsed: { y: 7 } }])).toBe('Total: 10');
    expect(horizontalFooter([{ parsed: { x: 4 } }, { parsed: { x: 6 } }])).toBe('Total: 10');
    expect(BAR_OPTIONS_STACKED.interaction.mode).toBe('index');
  });

  it('hides zero-cost model entries from daily cost tooltips', () => {
    const filter = BAR_OPTIONS_COST_BY_MODEL.plugins.tooltip.filter;
    expect(filter({ parsed: { y: 0 } })).toBe(false);
    expect(filter({ parsed: { y: 0.01 } })).toBe(true);
  });

});
