// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import type { Session } from '../../lib/api';
import { checkoutKey } from '../../lib/projectIdentity';
import { runningSidebarDrawers, useSidebarDrawers } from './useSidebarDrawers';

const session = (id: string, patch: Partial<Session> = {}) => ({
  id, platform: 'local', title: id, directory: '/repo', status: 'busy', timeCreated: 1, ...patch,
}) as Session;

describe('running sidebar drawers', () => {
  it.each([
    ['archived', { archived: true }],
    ['factory', { factoryAttemptId: 'attempt' }],
    ['routines', { routineId: 'routine' }],
    ['plugins', { origin: 'plugin' }],
    ['snoozed', { snoozedUntil: 9999999999999 }],
  ] as const)('keeps %s keyboard navigation in parent-first display order', (drawer, patch) => {
    const parent = session('parent', patch);
    const child = session('child', { ...patch, parentId: parent.id });
    const grandchild = session('grandchild', { ...patch, creator: { platform: child.platform, sessionId: child.id, createdAt: 1 } });
    const { result } = renderHook(() => useSidebarDrawers([grandchild, child, parent], '', {}));
    expect(result.current.sections).toEqual([]);
    act(() => result.current.toggle(drawer));
    expect(result.current.sections).toEqual([[parent, child, grandchild]]);
  });

  it('does not move descendants of another owner into Background', () => {
    const rows = [session('parent', { archived: true }), session('child', { platform: 'remote', parentId: 'parent' })];
    expect(runningSidebarDrawers(rows, '', {})[0].sessions.map(row => row.id)).toEqual(['parent']);
  });

  it('leaves a session started by an archived plugin session out of every drawer', () => {
    const rows = [session('assistant', { origin: 'plugin', archived: true }),
      session('started', { origin: 'user', creator: { platform: 'local', sessionId: 'assistant', createdAt: 1 } })];
    expect(runningSidebarDrawers(rows, '', {}).map(drawer => [drawer.id, drawer.sessions.map(row => row.id)])).toEqual([['plugins', ['assistant']]]);
  });

  it('drops settled descendants and terminates cyclic archive ancestry', () => {
    const rows = [session('parent', { archived: true, parentId: 'child', status: 'done' }),
      session('child', { parentId: 'parent', status: 'done' })];
    expect(runningSidebarDrawers(rows, '', {})).toEqual([]);
    expect(runningSidebarDrawers(rows, '', {}, 'child')[0].sessions.map(row => row.id)).toEqual(['child', 'parent']);
  });

  it.each([
    ['archived', { archived: true }],
    ['snoozed', { archived: true, snoozedUntil: 9999999999999 }],
  ] as const)('does not open the %s drawer when the current session is dismissed', (drawer, patch) => {
    const row = session('current');
    const { result, rerender } = renderHook(({ rows, activeId }) => useSidebarDrawers(rows, '', {}, activeId),
      { initialProps: { rows: [row, session('next')], activeId: 'current' } });
    rerender({ rows: [{ ...row, ...patch }, session('next')], activeId: 'current' });
    expect(result.current.drawers.find(d => d.id === drawer)?.active).toBe(true);
    expect(result.current.expanded.has(drawer)).toBe(false);
    rerender({ rows: [{ ...row, ...patch }, session('next')], activeId: 'next' });
    expect(result.current.expanded.has(drawer)).toBe(false);
  });

  it('opens and highlights only the selected owner across same-ID categories', () => {
    const rows = [session('shared', { factoryAttemptId: 'attempt' }),
      session('shared', { platform: 'remote', routineId: 'routine' })];
    const { result, rerender } = renderHook(({ platform }) => useSidebarDrawers(rows, '', {}, 'shared', platform),
      { initialProps: { platform: 'remote' } });
    expect(result.current.drawers.filter(drawer => drawer.active).map(drawer => drawer.id)).toEqual(['routines']);
    expect(result.current.expanded.has('routines')).toBe(true);
    expect(result.current.expanded.has('factory')).toBe(false);
    act(() => result.current.toggle('routines'));
    rerender({ platform: 'remote' });
    expect(result.current.expanded.has('routines')).toBe(false);
    rerender({ platform: 'local' });
    expect(result.current.expanded.has('factory')).toBe(true);
    expect(result.current.drawers.find(drawer => drawer.active)?.id).toBe('factory');
    rerender({ platform: 'remote' });
    expect(result.current.expanded.has('routines')).toBe(true);
  });

  it('inherits origins across descendants and keeps identities separate by owner', () => {
    const result = runningSidebarDrawers([
      session('parent', { origin: 'plugin', status: 'done' }), session('child', { parentId: 'parent' }),
      session('grandchild', { parentId: 'child' }), session('parent', { platform: 'remote', archived: true }),
      session('routine', { routineId: 'r', status: 'done' }), session('run-child', { parentId: 'routine' }),
    ], '', {});
    expect(result.map((drawer) => [drawer.id, drawer.sessions.map((row) => row.id)])).toEqual([
      ['archived', ['parent']], ['routines', ['run-child']], ['plugins', ['child', 'grandchild']],
    ]);
  });

  it('shares title, directory and owner-qualified branch search for ordinary drawer rows', () => {
    const rows = [session('archive', { archived: true, title: 'Deploy fix' }),
      session('plugin', { origin: 'plugin', directory: '/other', remoteId: 'box', branch: 'stored' })];
    const infos = { [checkoutKey('/other', 'box')]: { branch: 'feature/search', ahead: 0, behind: 0, dirty: false } };
    expect(runningSidebarDrawers(rows, 'Deploy', {}).flatMap((drawer) => drawer.sessions).map((row) => row.id)).toEqual(['archive']);
    expect(runningSidebarDrawers(rows, '/other', {}).map((drawer) => drawer.id)).toEqual(['plugins']);
    expect(runningSidebarDrawers(rows, 'feature/search', infos).map((drawer) => drawer.id)).toEqual(['plugins']);
    expect(runningSidebarDrawers(rows, 'stored', {}).map((drawer) => drawer.id)).toEqual(['plugins']);
    expect(runningSidebarDrawers(rows, 'absent', {})).toEqual([]);
  });

  it('opens the selected category on navigation without undoing manual collapse on refresh', () => {
    const rows = [session('routine', { routineId: 'r', status: 'done' }), session('plugin', { origin: 'plugin' })];
    const { result, rerender } = renderHook(({ activeId }) => useSidebarDrawers(rows, '', {}, activeId), { initialProps: { activeId: 'routine' } });
    expect(result.current.expanded.has('routines')).toBe(true);
    expect(result.current.keys.has('local:routine')).toBe(true);
    act(() => result.current.toggle('routines'));
    rerender({ activeId: 'routine' });
    expect(result.current.expanded.has('routines')).toBe(false);
    rerender({ activeId: 'plugin' });
    expect(result.current.expanded.has('plugins')).toBe(true);
    expect(result.current.drawers.find(drawer => drawer.active)?.id).toBe('plugins');
  });

});
