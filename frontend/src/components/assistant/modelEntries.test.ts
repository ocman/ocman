import { describe, expect, it } from 'vitest';
import { buildModelEntries } from './modelEntries';

describe('buildModelEntries', () => {
  it('lists a model reported twice once, keeping the first row', () => {
    const { entries } = buildModelEntries([], [
      { provider: '', model: 'gemini-4-hydrogen-high', recentRank: 1 },
      { provider: '', model: 'gemini-4-hydrogen-high', isSessionDefault: true },
      { provider: 'anthropic', model: 'claude-opus-5-5' },
    ], 'gemini-4-hydrogen-high');
    expect(entries.map((e) => [e.value, e.recentRank, e.isCurrent])).toEqual([
      ['gemini-4-hydrogen-high', 1, true],
      ['anthropic/claude-opus-5-5', 0, false],
    ]);
  });
});
