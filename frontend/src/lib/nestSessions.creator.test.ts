import { describe, expect, it } from 'vitest';
import { nestSessions } from './nestSessions';

describe('creator-linked sidebar nesting', () => {

  it('does not attach to the same ID on a different machine', () => {
    const child = { id: 'ocm_child', platform: 'opus', creator: { platform: 'remote:planning', sessionId: 'ocm_parent' } };
    expect(nestSessions([child, { id: 'ocm_parent', platform: 'planning' }])[0].depth).toBe(0);
  });


  it('keeps sessions a plugin launched as top-level rows', () => {
    const child = { id: 'ocm_child', platform: 'local', creator: { platform: 'local', sessionId: 'ocm_assistant', origin: 'plugin' } };
    expect(nestSessions([child, { id: 'ocm_assistant', platform: 'local', origin: 'plugin' }]).map(row => row.depth)).toEqual([0, 0]);
  });
});
