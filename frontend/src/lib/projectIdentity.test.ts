import { describe, expect, it } from 'vitest';
import { checkoutKey, projectIdentityIndex } from './projectIdentity';

describe('projectIdentityIndex', () => {
  it('indexes final projects and folds worktrees without changing ownership', () => {
    const index = projectIdentityIndex([
      { directory: '/local/repo', projectKey: 'git:shared' },
      { directory: '/other', remoteId: 'box', remoteName: 'Box', projectKey: 'other' },
    ]);
    expect(index('/local/.worktrees/repo/topic')).toMatchObject({ key: 'git:shared', directory: '/local/repo' });
    expect(index('/other', 'box')).toMatchObject({ key: 'other', remoteName: 'Box' });
  });

  it('keeps unknown same-path checkouts on different hosts separate', () => {
    const index = projectIdentityIndex([]);
    expect(index('/repo').key).not.toBe(index('/repo', 'other').key);
    expect(index('/repo', 'local').key).toBe(index('/repo').key);
    expect(checkoutKey('/repo')).toBe(checkoutKey('/repo', 'local'));
  });
});
