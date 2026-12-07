import { describe, it, expect } from 'vitest';
import {
  projectRootForDirectory,
  sessionsForWorktree,
} from './worktrees';
import type { Session, WorktreeEntry } from './api';

describe('sessionsForWorktree', () => {
  const wt: WorktreeEntry = {
    path: '/repo/.worktrees/feature',
    branch: 'feature',
    head: 'abc',
    bare: false,
    locked: false,
    main: false,
  };

  // The same absolute path can exist on several machines: only sessions
  // on the worktree's owner belong to it (local by default).
  it('associates sessions by owner as well as directory', () => {
    const sessions = [
      { id: 'local', directory: '/repo/.worktrees/feature', remoteId: 'local', timeUpdated: 100 } as Session,
      { id: 'legacy', directory: '/repo/.worktrees/feature', timeUpdated: 150 } as Session,
      { id: 'b', directory: '/repo/.worktrees/feature', remoteId: 'B', timeUpdated: 300 } as Session,
    ];
    expect(sessionsForWorktree(wt, sessions).sessions.map((s) => s.id)).toEqual(['local', 'legacy']);
    const remote = sessionsForWorktree(wt, sessions, 'B');
    expect(remote.sessions.map((s) => s.id)).toEqual(['b']);
    expect(remote.lastActivity).toBe(300);
    expect(sessionsForWorktree(wt, sessions, 'A').sessions).toEqual([]);
  });

  it('returns empty stats when sessions are null', () => {
    const stats = sessionsForWorktree(wt, null);
    expect(stats.sessions).toEqual([]);
    expect(stats.lastActivity).toBeNull();
  });

});

describe('projectRootForDirectory', () => {

  it('strips a trailing slash but only one', () => {
    expect(projectRootForDirectory('/Users/me/src/x/repo/')).toBe('/Users/me/src/x/repo');
  });

  it('leaves malformed worktree-like layouts alone (missing slug)', () => {
    // <prefix>/.worktrees/<repo>  — no slug component yet, can't
    // confidently resolve a repo. Return as-is.
    const input = '/Users/me/src/x/.worktrees/repo';
    expect(projectRootForDirectory(input)).toBe(input);
  });

  it('does not collapse a path that just happens to contain ".worktrees" at the very start', () => {
    // No prefix segments before .worktrees -> nothing to fold to.
    expect(projectRootForDirectory('/.worktrees/repo/feature')).toBe('/.worktrees/repo/feature');
  });

});
