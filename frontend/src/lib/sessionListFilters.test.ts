import { describe, expect, it } from 'vitest';
import type { Session } from './api';
import { SESSION_FILTER_DEFAULTS, hiddenSessionOrigins, lineageParents, matchesSessionListFilters, type SessionListFilters } from './sessionListFilters';

const row = (value: Partial<Session> = {}) => ({ id: 'session', platform: 'local', ...value }) as Session;

describe('shared session filters', () => {

  it('hides children of a routine conversation that switched platforms', () => {
    const root = 'ocm_00000000-0000-4000-8000-000000000001';
    const child = 'ocm_00000000-0000-4000-8000-000000000002';
    const sessions = [row({ id: root, platform: 'claude', routineId: 'routine' }), row({ id: child, platform: 'codex', parentId: root })];
    expect([...hiddenSessionOrigins(sessions, { showFactory: true, showRoutines: false, showPlugins: true })].sort())
      .toEqual([`claude\0${root}`, `codex\0${child}`]);
  });

  it('hides origin descendants without crossing owners and terminates on cycles', () => {
    const sessions = [row({ id: 'root', routineId: 'routine', parentId: 'grandchild' }), row({ id: 'child', parentId: 'root' }),
      row({ id: 'grandchild', parentId: 'child' }), row({ id: 'root', platform: 'remote' }), row({ id: 'child', platform: 'remote', parentId: 'root' }),
      row({ id: 'factory', factoryAttemptId: 'attempt' })];
    const show = (showFactory: boolean, showRoutines: boolean) => ({ showFactory, showRoutines, showPlugins: true });
    expect([...hiddenSessionOrigins(sessions, show(false, false))].sort()).toEqual(['local\0child', 'local\0factory', 'local\0grandchild', 'local\0root']);
    expect([...hiddenSessionOrigins(sessions, show(true, true))]).toEqual([]);
    expect([...hiddenSessionOrigins(sessions, show(false, true))]).toEqual(['local\0factory']);
    expect(hiddenSessionOrigins(sessions, show(true, false)).has('local\0factory')).toBe(false);
  });

  it('hides plugin sessions and their children unless shown', () => {
    const sessions = [row({ id: 'background', origin: 'plugin', originId: 'org.example.background' }), row({ id: 'sub', parentId: 'background' }), row({ id: 'user', origin: 'user' })];
    expect([...hiddenSessionOrigins(sessions, { showFactory: true, showRoutines: true, showPlugins: false })].sort()).toEqual(['local\0background', 'local\0sub']);
    expect([...hiddenSessionOrigins(sessions, { showFactory: true, showRoutines: true, showPlugins: true })]).toEqual([]);
  });

  it('applies origin filters to creator-linked descendants with explicit owner scope', () => {
    const sessions = [row({ id: 'ocm_parent', platform: 'planner', routineId: 'routine' }),
      row({ id: 'ocm_child', creator: { platform: 'planner', sessionId: 'ocm_parent', createdAt: 1 } }),
      row({ id: 'ocm_other', creator: { platform: 'remote:planner', sessionId: 'ocm_parent', createdAt: 1 } })];
    expect([...hiddenSessionOrigins(sessions, { showFactory: false, showRoutines: false, showPlugins: false })].sort())
      .toEqual(['local\0ocm_child', 'planner\0ocm_parent']);
  });

  it('renders a plugin session\'s launches as top-level rows, not children', () => {
    const plugin = { platform: 'local', sessionId: 'assistant', origin: 'plugin', createdAt: 1 };
    const started = row({ id: 'started', origin: 'user', creator: plugin });
    expect(matchesSessionListFilters(started, { ...SESSION_FILTER_DEFAULTS, showChildren: false }, new Set())).toBe(true);
    expect(matchesSessionListFilters(row({ id: 'child', origin: 'user', creator: { platform: 'local', sessionId: 'parent', origin: 'user', createdAt: 1 } }),
      { ...SESSION_FILTER_DEFAULTS, showChildren: false }, new Set())).toBe(false);
    expect(lineageParents([started])(started)).toBeUndefined();
  });

  it('keeps sessions that a plugin session or its subagent started for the user', () => {
    const by = (sessionId: string) => ({ creator: { platform: 'local', sessionId, createdAt: 1 } });
    const sessions = [row({ id: 'assistant', origin: 'plugin' }), row({ id: 'subagent', parentId: 'assistant' }),
      row({ id: 'started', origin: 'user', ...by('assistant') }), row({ id: 'started-subagent', parentId: 'started' }),
      row({ id: 'started-by-subagent', origin: 'user', ...by('subagent') }), row({ id: 'own', origin: 'plugin', ...by('assistant') })];
    expect([...hiddenSessionOrigins(sessions, { showFactory: false, showRoutines: false, showPlugins: false })].sort())
      .toEqual(['local\0assistant', 'local\0own', 'local\0subagent']);
  });

  it.each<[{ session?: Partial<Session>; filters?: Partial<SessionListFilters>; search?: boolean; active?: string; hidden?: boolean }, boolean]>([
    [{}, true],
    [{ session: { archived: true } }, false],
    [{ session: { archived: true }, filters: { showArchived: true } }, true],
    [{ session: { parentId: 'parent' } }, true],
    [{ session: { parentId: 'parent' }, filters: { showChildren: false } }, false],
    [{ session: { creator: { platform: 'local', sessionId: 'parent', createdAt: 1 } } }, true],
    [{ session: { creator: { platform: 'local', sessionId: 'parent', createdAt: 1 } }, filters: { showChildren: false } }, false],
    [{ search: false }, false],
    [{ hidden: true }, false],
    [{ session: { pinned: true }, hidden: true, search: false }, true],
    [{ active: 'session', hidden: true, search: false }, true],
    [{ session: { pendingQuestion: true, archived: true, parentId: 'parent' }, hidden: true, search: false, filters: { showChildren: false } }, true],
    [{ session: { pendingPermission: true, archived: true }, hidden: true }, true],
    [{ session: { pendingQuestion: true, archived: true }, filters: { alwaysShowPrompts: false } }, false],
    [{ session: { snoozedUntil: 123, archived: true, pinned: true, pendingQuestion: true }, active: 'session' }, false],
    [{ session: { snoozedUntil: 123, archived: true }, filters: { showSnoozed: true } }, true],
    [{ session: { archived: true }, filters: { showSnoozed: true } }, false],
  ])('applies the shared visibility rules for %j', (testCase, expected) => {
    expect(matchesSessionListFilters(row(testCase.session), { ...SESSION_FILTER_DEFAULTS, ...testCase.filters },
      new Set(testCase.hidden ? ['local\0session'] : []), testCase.search ?? true, testCase.active)).toBe(expected);
  });
});
