import { describe, expect, it } from 'vitest';
import { sessionStarts, totalChange } from './sessionStarts';

const day = (date: string, sessions: number) => ({ date, sessions, messages: 0, userMessages: 0 });
const activity = [day('2026-09-01', 2), day('2026-09-02', 0), day('2026-09-03', 5)];

describe('sessionStarts', () => {
  it('waits for activity', () => {
    expect(sessionStarts(undefined, undefined, 0)).toBeUndefined();
  });

  it('counts sessions started inside the range', () => {
    expect(sessionStarts(activity, { from: '2026-09-02', to: '2026-09-03' }, 2)).toEqual({
      labels: ['2026-09-02', '2026-09-03'],
      counts: [0, 5],
      total: 5,
      complete: true,
    });
  });

  it('uses all retained days without a range', () => {
    expect(sessionStarts(activity, undefined, 0)).toMatchObject({ total: 7, complete: true });
  });

  it('flags ranges retained history does not cover', () => {
    expect(sessionStarts(activity, { from: '2026-08-31', to: '2026-09-01' }, 2)).toMatchObject({ total: 2, complete: false });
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
