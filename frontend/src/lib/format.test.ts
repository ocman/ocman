import { describe, it, expect, vi } from 'vitest';
it('labels temporary one-off projects without their random workspace name', () => {
  expect(shortPath('/private/var/tmp/ocman-one-off-123456')).toBe('one-off');
});
import {
  formatCompactNumber,
  formatProjectActivity,
  formatNumber,
  formatPercent,
  formatCost,
  formatDayLabel,
  formatSeconds,
  durationScale,
  formatSubscriptionResetDate,
  timeUntilISO,
  formatTokensPerSecond,
  relativeTime,
  relativeTimeISO,
  formatDate,
  formatExactDate,
  renderModel,
  shortPath,
  shortSessionID,
} from './format';

describe('relative timestamp styles', () => {
  it.each([
    [-10_000, 'just now', '0s ago'],
    [12_000, 'just now', '12s ago'],
    [59_999, 'just now', '59s ago'],
    [60_000, '1m ago', '1m ago'],
    [3_600_000, '1h ago', '1h ago'],
    [86_400_000, '1d ago', '1d ago'],
    [31 * 86_400_000, null, '1mo ago'],
    [365 * 86_400_000, null, '1y ago'],
  ] as const)('keeps distinct short and extended output at %d ms', (age, short, extended) => {
    const now = Date.UTC(2026, 9, 23, 12);
    const clock = vi.spyOn(Date, 'now').mockReturnValue(now);
    try {
      const timestamp = now - age;
      expect(relativeTime(timestamp)).toBe(short ?? formatDate(timestamp));
      expect(relativeTimeISO(new Date(timestamp).toISOString())).toBe(extended);
    } finally {
      clock.mockRestore();
    }
  });

  it('rejects malformed ISO timestamps', () => {
    expect(relativeTimeISO('not a timestamp')).toBe('');
  });

});

describe('renderModel', () => {
  it('returns "unknown" for empty input', () => {
    expect(renderModel('')).toBe('unknown');
  });

  it('labels placeholder model ids instead of showing angle brackets', () => {
    expect(renderModel('anthropic/<synthetic>')).toBe('synthetic (no model call)');
  });

  it('returns the input unchanged when there is no slash', () => {
    expect(renderModel('claude-opus-4')).toBe('claude-opus-4');
  });

});

describe('formatTokensPerSecond', () => {
  it('rounds values >= 1 to whole numbers', () => {
    expect(formatTokensPerSecond(1)).toBe('1');
    expect(formatTokensPerSecond(1.4)).toBe('1');
    expect(formatTokensPerSecond(1.6)).toBe('2');
    expect(formatTokensPerSecond(42.7)).toBe('43');
    expect(formatTokensPerSecond(199.49)).toBe('199');
  });

  it('keeps one decimal for values below 1 so they don\'t collapse to 0', () => {
    expect(formatTokensPerSecond(0.94)).toBe('0.9');
    expect(formatTokensPerSecond(0.05)).toBe('0.1');
  });

  it('returns "0" for non-finite inputs', () => {
    expect(formatTokensPerSecond(Number.NaN)).toBe('0');
    expect(formatTokensPerSecond(Number.POSITIVE_INFINITY)).toBe('0');
  });
});

describe('formatNumber / formatCompactNumber', () => {
  it('formatNumber abbreviates thousands and millions', () => {
    expect(formatNumber(999)).toBe('999');
    expect(formatNumber(1500)).toBe('1.5K');
    expect(formatNumber(2_000_000)).toBe('2.0M');
  });
  it('formatCompactNumber adds a billions tier', () => {
    expect(formatCompactNumber(3_000_000_000)).toBe('3.0B');
    expect(formatCompactNumber(4_000_000)).toBe('4.0M');
    expect(formatCompactNumber(5000)).toBe('5.0K');
    expect(formatCompactNumber(12)).toBe('12');
  });
});

describe('timeUntilISO', () => {
  const now = Date.parse('2026-09-11T12:00:00Z');
  it.each([
    ['2026-09-13T14:00:00Z', '2d 2h'],
    ['2026-09-11T16:10:00Z', '4h 10m'],
    ['2026-09-11T12:00:30Z', '30s'],
    ['2026-09-11T11:59:00Z', ''],
    ['not-a-date', ''],
  ])('renders %s as %s', (iso, expected) => {
    expect(timeUntilISO(iso, now)).toBe(expected);
  });
});

describe('formatSubscriptionResetDate', () => {
  it.each([
    [1, 'Tuesday Sept 1st 2026, 13:08:06'],
    [2, 'Wednesday Sept 2nd 2026, 13:08:06'],
    [3, 'Thursday Sept 3rd 2026, 13:08:06'],
    [4, 'Friday Sept 4th 2026, 13:08:06'],
    [11, 'Friday Sept 11th 2026, 13:08:06'],
    [12, 'Saturday Sept 12th 2026, 13:08:06'],
    [13, 'Sunday Sept 13th 2026, 13:08:06'],
    [21, 'Monday Sept 21st 2026, 13:08:06'],
  ])('formats September %i with the correct ordinal', (day, expected) => {
    const iso = new Date(2026, 8, day, 13, 8, 6).toISOString();
    expect(formatSubscriptionResetDate(iso)).toBe(expected);
  });

  it('preserves the invalid date fallback', () => {
    expect(formatSubscriptionResetDate('not-a-date')).toBe('Invalid Date');
  });
});

describe('shortSessionID', () => {

  it('compresses long ids to first-4 + ... + last-8', () => {
    expect(shortSessionID('1234567890abcdef0123456789')).toBe('1234...23456789');
  });
});

describe('formatExactDate', () => {
  const now = new Date(2026, 9, 28, 12).getTime();
  it('returns an empty string for invalid input', () => {
    expect(formatExactDate('not a date', now)).toBe('');
  });
});

describe('formatCount and formatProjectActivity', () => {
  it('never renders the zero timestamp as a date', () => {
    expect(formatProjectActivity(0, 0)).toBe('No sessions yet');
    expect(formatProjectActivity(2, 0)).toBe('2 sessions');
    expect(formatProjectActivity(1, 940_000, 1_000_000)).toBe('1 session · 1m ago');
  });
});

describe('formatSeconds rounding carries', () => {
  it.each([
    [239.6, '4m 0s'],
    [59.6, '1m 0s'],
    [3599.7, '1h 0m'],
    [119.5, '2m 0s'],
  ])('normalises %s seconds to %s instead of a 60s remainder', (seconds, expected) => {
    expect(formatSeconds(seconds)).toBe(expected);
  });
});

describe('formatPercent', () => {
  it.each([
    [0, '0%'],
    [1 / 449, '0.2%'],
    [0.00001, '<0.1%'],
    [0.98, '98%'],
    [0.9996, '>99.9%'],
    [0.996, '99.6%'],
    [1, '100%'],
    [Number.NaN, '0%'],
  ])('formats rate %s as %s', (value, expected) => {
    expect(formatPercent(value)).toBe(expected);
  });
  it('keeps explicit precision', () => {
    expect(formatPercent(0.1234, 2)).toBe('12.34%');
  });
});

describe('durationScale', () => {
  it.each([
    [0, 'Seconds', 1],
    [23, 'Seconds', 1],
    [600, 'Minutes', 60],
    [7200, 'Hours', 3600],
  ])('picks a readable axis unit for a %s second maximum', (max, unit, divisor) => {
    expect(durationScale(max)).toEqual({ unit, divisor });
  });
});

describe('formatCost', () => {
  it.each([
    [0, '$0'],
    [Number.NaN, '$0'],
    [35.4777, '$35.48'],
    [1204.4, '$1,204'],
    [0.6785, '$0.68'],
    [0.5, '$0.50'],
    [0.0792, '$0.079'],
    [0.0002, '$0.0002'],
    [0.00001, '<$0.0001'],
  ])('formats %s as %s', (value, expected) => {
    expect(formatCost(value)).toBe(expected);
  });
});

describe('formatDayLabel', () => {
  it('shortens ISO days and leaves unparseable labels alone', () => {
    expect(formatDayLabel('2026-10-19')).toBe('Oct 19');
    expect(formatDayLabel('day-1')).toBe('day-1');
  });
});
