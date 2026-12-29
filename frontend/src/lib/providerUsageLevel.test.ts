import { describe, expect, it } from 'vitest';
import { isUsageStale, providerUsageLevel, quotaPace } from './providerUsageLevel';

describe('providerUsageLevel', () => {
  it.each([
    ['ahead of pace', 55, 36, 'warning'],
    ['slightly ahead of pace', 50.1, 50, 'warning'],
    ['on pace', 50, 50, 'normal'],
    ['high but lasting until the reset', 88, 95, 'normal'],
    ['used up', 100, 99, 'danger'],
    ['too early to project', 14, 5, 'normal'],
    ['nearly used up too early to project', 85, 5, 'warning'],
    ['high without a known period', 85, undefined, 'warning'],
    ['ahead without a known period', 55, undefined, 'normal'],
  ])('colors a quota %s', (_, used, elapsed, level) => {
    expect(providerUsageLevel(used, elapsed).level).toBe(level);
  });

  it.each([
    [100, 99, 'Used up'], [55, 36, 'Runs out before the reset at this pace'],
    [85, 5, 'More than 80% used'], [85, undefined, 'More than 80% used'], [50, 50, undefined],
  ])('says why %s percent used at %s percent elapsed is colored', (used, elapsed, note) => {
    expect(providerUsageLevel(used, elapsed).note).toBe(note);
  });
});

describe('quotaPace', () => {
  const reset = Date.parse('2026-11-12T15:00:00Z');
  const at = (hours: number) => reset - (5 - hours) * 3_600_000;
  const pace = (readAt: number, now: number) => quotaPace('5 hours', 50, new Date(reset).toISOString(), { readAt, now });

  it('keeps the warning of an old reading while the elapsed time advances', () => {
    expect(pace(at(2), at(2))).toMatchObject({ elapsed: 40, level: 'warning' });
    expect(pace(at(2), at(3))).toMatchObject({ elapsed: 60, level: 'warning' });
    expect(pace(at(3), at(3))).toMatchObject({ elapsed: 60, level: 'normal' });
  });

  it('stops projecting once the reset passed or without a reading time', () => {
    expect(pace(at(2), at(5))).toEqual({ elapsed: undefined, level: 'normal' });
    expect(pace(NaN, at(2))).toEqual({ elapsed: 40, level: 'normal' });
  });
});

it('marks usage stale after five minutes', () => {
  expect(isUsageStale({ readAt: 0, now: 300_000 })).toBe(false);
  expect(isUsageStale({ readAt: 0, now: 300_001 })).toBe(true);
});
