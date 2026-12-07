// @vitest-environment jsdom

import { renderHook } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

vi.hoisted(() => {
  const mem = new Map<string, string>();
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: (key: string) => mem.get(key) ?? null,
      setItem: (key: string, value: string) => void mem.set(key, value),
      removeItem: (key: string) => void mem.delete(key),
    },
  });
});

import type { Project, Session } from '../../lib/api';
import { projectIdentityIndex, type ProjectResolution } from '../../lib/projectIdentity';

const resolutions: ProjectResolution[] = [];
vi.mock('../../lib/useProjectIdentityIndex', () => ({
  useProjectIdentityIndex: (projects: Parameters<typeof projectIdentityIndex>[0]) => projectIdentityIndex(projects, resolutions),
}));

const projects: Project[] = [
  { directory: '/repo/quiet', lastUsed: 5, archived: false } as Project,
  { directory: '/repo/hidden', lastUsed: 6, archived: true } as Project,
];
vi.mock('../../lib/queries', () => ({
  useProjects: () => ({ data: projects }),
}));

import { useSidebarProjectGroups } from './useSidebarProjectGroups';

const session = (over: Partial<Session>): Session => ({
  id: 'x', platform: 'opencode', directory: '/repo/a', title: 't', status: 'done',
  timeUpdated: 1, pinned: false, pinnedAt: 0, ...over,
} as Session);

describe('useSidebarProjectGroups', () => {
  it('uses the local project identity when only a remote checkout has recent sessions', () => {
    projects.push({ directory: '/local/repo', projectKey: 'git:shared' } as Project);
    resolutions.push({ checkout: { directory: '/remote/clone', remoteId: 'other' }, project: { directory: '/local/repo', key: 'git:shared' } });
    try {
      const { result } = renderHook(() => useSidebarProjectGroups({ recentSessions: [
        session({ directory: '/remote/clone', remoteId: 'other', remoteName: 'Other', platform: 'r-other:opencode' }),
      ] }));
      expect(result.current.sidebarProjectGroups.find(g => g.key === 'git:shared')).toMatchObject({
        directory: '/local/repo', remoteId: 'local', remoteName: undefined, platform: undefined,
      });
    } finally {
      projects.pop();
      resolutions.pop();
    }
  });
  it('groups backend-resolved checkouts', () => {
    const shared = [
      { directory: '/local/repo', projectKey: 'git:shared', lastUsed: 1 },
    ] as Project[];
    projects.push(...shared);
    resolutions.push({ checkout: { directory: '/local/repo', remoteId: 'other' }, project: { directory: '/local/repo', key: 'git:shared' } });
    try {
      const recentSessions = [
        session({ directory: '/local/repo' }),
        session({ id: 'remote', directory: '/local/repo', remoteId: 'other', platform: 'r-other:opencode' }),
      ];
      const { result } = renderHook(() => useSidebarProjectGroups({ recentSessions }));
      const groups = result.current.sidebarProjectGroups.filter(g => g.sessions.length);
      expect(groups).toHaveLength(1);
      expect(groups[0]).toMatchObject({ key: 'git:shared', directory: '/local/repo', remoteId: 'local' });
      expect(groups[0].sessions).toHaveLength(2);
    } finally {
      projects.splice(-shared.length);
      resolutions.pop();
    }
  });

  it('keeps unrelated sessions at identical paths on different owners separate', () => {
    const { result } = renderHook(() => useSidebarProjectGroups({ recentSessions: [
      session({ id: 'local' }), session({ id: 'remote', remoteId: 'other' }),
    ] }));
    const groups = result.current.sidebarProjectGroups.filter(g => g.sessions.length);
    expect(groups).toHaveLength(2);
    expect(new Set(groups.map(g => g.key)).size).toBe(2);
  });

});
