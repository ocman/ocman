import { describe, expect, it } from 'vitest';
import { filterVisibleSessions } from './sessionVisibility';

describe('filterVisibleSessions', () => {
  it('returns [] for null input', () => {
    // Regression: /api/sessions can serialize a Go nil slice as JSON
    // `null`. Reaching this helper used to crash with
    // `null is not an object (evaluating 'sessions.length')`.
    expect(filterVisibleSessions(null)).toEqual([]);
  });

});
