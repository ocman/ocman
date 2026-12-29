import { describe, expect, it } from 'vitest';
import { providerUsageLevel } from './providerUsageLevel';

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
    expect(providerUsageLevel(used, elapsed)).toBe(level);
  });
});
