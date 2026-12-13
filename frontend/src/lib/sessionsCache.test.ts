// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { type Session } from './api';
import { useApiStore } from './apiStore';
import { queryClient } from './queryClient';
import {
  SIDEBAR_SESSIONS_KEY, getSidebarSessions, patchSessionLists, seedSessionLists, setSidebarSessions,
} from './sessionsCache';

const row = (id: string, extra: Partial<Session> = {}) =>
  ({ id, platform: 'opencode', directory: '/repo', status: 'done', timeCreated: 1, timeUpdated: 1, seen: true, seenTimeUpdated: 1, ...extra }) as Session;

describe('session cache', () => {

  it('applies model-only sidebar updates and removals but skips identical lists', () => {
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [row('a', { lastModel: 'anthropic/claude-old' })]);
    setSidebarSessions([row('a', { lastModel: 'anthropic/claude-new' })]);
    expect(getSidebarSessions()[0].lastModel).toBe('anthropic/claude-new');
    const kept = getSidebarSessions();
    setSidebarSessions([row('a', { lastModel: 'anthropic/claude-new' })]);
    expect(getSidebarSessions()).toBe(kept);
    setSidebarSessions([row('a')]);
    expect(getSidebarSessions()[0].lastModel).toBeUndefined();
  });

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

  it('advances status revision when notice changes or clears even with unchanged status', () => {
    queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, [row('n', { status: 'busy' })]);
    const key = 'opencode:n';
    const before = useApiStore.getState().recentStatusRevisions[key] ?? 0;
    patchSessionLists('n', { status: 'busy', notice: { kind: 'retry', message: 'Retrying', retryAt: 0, attempt: 1 } }, 'opencode');
    const afterSet = useApiStore.getState().recentStatusRevisions[key] ?? 0;
    expect(afterSet).toBe(before + 1);
    patchSessionLists('n', { status: 'busy', notice: undefined }, 'opencode');
    const afterClear = useApiStore.getState().recentStatusRevisions[key] ?? 0;
    expect(afterClear).toBe(afterSet + 1);
    // True no-op does not bump revision.
    patchSessionLists('n', { status: 'busy', notice: undefined }, 'opencode');
    expect(useApiStore.getState().recentStatusRevisions[key] ?? 0).toBe(afterClear);
  });
});
