// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { type Session } from './api';
import { queryClient } from './queryClient';
import {
  SIDEBAR_SESSIONS_KEY, getSidebarSessions, patchSessionLists, seedSessionLists,
} from './sessionsCache';

const row = (id: string, extra: Partial<Session> = {}) =>
  ({ id, platform: 'opencode', directory: '/repo', status: 'done', timeCreated: 1, timeUpdated: 1, seen: true, seenTimeUpdated: 1, ...extra }) as Session;

describe('session cache', () => {

  it('scopes a patch to the owning platform and leaves other rows untouched', () => {
    const remote = row('a', { platform: 'r-x:opencode' });
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [row('a'), remote]);
    patchSessionLists('a', { archived: true }, 'r-x:opencode');
    expect(getSidebarSessions().map((s) => [s.platform, !!s.archived])).toEqual([['opencode', false], ['r-x:opencode', true]]);
  });

  it('never patches another owner holding the same session id', () => {
    const local = row('a');
    const remote = row('a', { platform: 'r-x:opencode' });
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [local, remote]);
    queryClient.setQueryData(['sessions', { limit: 100 }], [local, remote]);
    // Unqualified and ambiguous: nothing changes.
    patchSessionLists('a', { title: 'Renamed' });
    expect(getSidebarSessions().map((s) => s.title)).toEqual([undefined, undefined]);
    // Qualified: only that owner's rows, in every list.
    patchSessionLists('a', { title: 'Renamed' }, 'r-x:opencode');
    for (const list of [getSidebarSessions(), queryClient.getQueryData<Session[]>(['sessions', { limit: 100 }])!]) {
      expect(list.find((s) => s.platform === 'opencode')?.title).toBeUndefined();
      expect(list.find((s) => s.platform === 'r-x:opencode')?.title).toBe('Renamed');
    }
  });

  it('seeds a new session into the sidebar and loaded lists, not into unloaded ones', () => {
    queryClient.setQueryData(['sessions', { limit: 100 }], [row('old')]);
    queryClient.setQueryData(['sessions', { dir: '/elsewhere' }], [row('x', { directory: '/elsewhere' })]);
    seedSessionLists(row('new'));
    expect(getSidebarSessions().map((s) => s.id)).toEqual(['new']);
    expect(queryClient.getQueryData<Session[]>(['sessions', { limit: 100 }])?.map((s) => s.id)).toEqual(['new', 'old']);
    expect(queryClient.getQueryData<Session[]>(['sessions', { dir: '/elsewhere' }])?.map((s) => s.id)).toEqual(['x']);
    expect(queryClient.getQueryData(['sessions', { sinceHours: 1 }])).toBeUndefined();
  });
});
