import { describe, it, expect } from 'vitest';
import { period, csv } from './analyticsView';

describe('analytics view', () => {
  it('aligns calendar days across leap year and ignores malformed ranges', () => {
    const today = '2024-03-02';
    expect(period(new URLSearchParams('from=2024-03-01&to=2024-03-02'), today).previous).toEqual({
      from: '2024-02-28',
      to: '2024-02-29',
    });
    expect(period(new URLSearchParams('from=2024-02-31&to=2024-03-01&days=7'), today).range?.from).toBe('2024-02-25');
    expect(period(new URLSearchParams('days=0'), today).previous).toBeUndefined();
  });
  it('quotes CSV fields, prevents formula execution and keeps negative numbers numeric', () => {
    expect(csv([{ name: ' =1,"a"', cost: -1 }])).toBe(`"name","cost"\r\n"' =1,""a""","-1"`);
  });
});

import { compareRows } from './spend';

it('separates fallback cost from reported spend, including prior-only groups', () => {
  const row = { name: 'one', date: '2026-01-01', effective: 3, requestEffective: 2, reported: 2, requests: 2, tokens: 10, savings: 0.1 };
  const [current, retired] = compareRows([row, { ...row, date: '2026-01-02' }], [row, { ...row, name: 'old' }]);
  expect(current).toMatchObject({ effective: 6, estimated: 2, change: 3, unit: 1, perMillion: 300000, savings: 0.2 });
  expect(retired).toMatchObject({ change: -3, unit: null, perMillion: null, savings: undefined });
  expect(compareRows([row])[0].change).toBeNull();
});

import { outlook } from './spend';

it('excludes incomplete days, rejects gaps and flags exceptional increases', () => {
  const days = Array.from({ length: 9 }, (_, i) => `2026-01-0${i + 1}`);
  const costs = [1, 1, 1, 1, 1, 1, 1, 20, 90];
  expect(outlook(days, costs, days[8])).toEqual({ projection: 26, spikes: [days[7]] });
  expect(outlook(days, [1, 1, 1, null, 1, 1, 1, 20, 90], days[8])).toEqual({ projection: null, spikes: [] });
});
