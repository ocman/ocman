import { describe, expect, it } from 'vitest';
import { coverageNote, sessionStarts, totalChange } from './sessionStarts';

const day = (date: string, sessions: number) => ({ date, sessions, messages: 0, userMessages: 0 });
// The first day is the rolling cutoff's partly counted day.
const activity = [day('2026-08-31', 9), day('2026-09-01', 2), day('2026-09-02', 0), day('2026-09-03', 5)];

describe('sessionStarts', () => {
  it('waits for activity', () => {
    expect(sessionStarts(undefined, undefined, 0)).toBeUndefined();
  });

  it('counts sessions started inside the range', () => {
    expect(sessionStarts(activity, { from: '2026-09-02', to: '2026-09-03' }, 2)).toEqual({
      labels: ['2026-09-02', '2026-09-03'],
      counts: [0, 5],
      total: 5,
      covered: 2,
      complete: true,
    });
  });

  it('uses every retained day without a range, excluding the clipped first day', () => {
    expect(sessionStarts(activity, undefined, 0)).toMatchObject({ total: 7, covered: 3, complete: false });
  });

  it('does not treat the clipped first day as covered', () => {
    expect(sessionStarts(activity, { from: '2026-08-31', to: '2026-09-01' }, 2)).toMatchObject({
      total: 2,
      covered: 1,
      complete: false,
    });
  });

  it('reports ranges outside retained history as uncovered', () => {
    expect(sessionStarts(activity, { from: '2025-01-01', to: '2025-01-07' }, 7)).toMatchObject({
      total: 0,
      covered: 0,
      complete: false,
    });
  });
});

describe('coverageNote', () => {
  const starts = (range: { from: string; to: string } | undefined, days: number) => sessionStarts(activity, range, days)!;

  it.each([
    ['all time', undefined, 0, 'Last 12 months'],
    ['full range', { from: '2026-09-01', to: '2026-09-03' }, 3, undefined],
    ['partial range', { from: '2026-08-30', to: '2026-09-02' }, 4, 'Retained from 2026-09-01'],
    ['outside history', { from: '2025-01-01', to: '2025-01-02' }, 2, 'Outside retained history'],
  ])('%s', (_, range, days, expected) => {
    expect(coverageNote(starts(range, days), !!range)).toBe(expected);
  });
});

describe('totalChange', () => {
  it.each([
    [5, undefined, '—'],
    [5, 4, '+25.0%'],
    [2, 4, '-50.0%'],
    [3, 0, 'New'],
    [0, 0, 'No change'],
  ])('%s against %s is %s', (value, before, expected) => {
    expect(totalChange(value, before)).toBe(expected);
  });
});
