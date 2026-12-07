import { describe, expect, it } from 'vitest';
import { nestSessions } from './nestSessions';

describe('creator-linked sidebar nesting', () => {

  it('does not attach to the same ID on a different machine', () => {
    const child = { id: 'ocm_child', platform: 'opus', creator: { platform: 'remote:planning', sessionId: 'ocm_parent' } };
    expect(nestSessions([child, { id: 'ocm_parent', platform: 'planning' }])[0].depth).toBe(0);
  });

});
