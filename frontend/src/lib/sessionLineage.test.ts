import { describe, expect, it } from 'vitest';
import type { Session } from './api';
import { lineageKey, sessionLineage } from './sessionLineage';

const row = (id: string, overrides: Partial<Session> = {}) => ({ id, platform: 'connection-a', timeCreated: 0, ...overrides }) as Session;

describe('sessionLineage', () => {
  it('combines native and creator links while respecting owner and order', () => {
    const root = row('root');
    const current = row('current', { parentId: root.id, timeCreated: 2 });
    const sibling = row('sibling', { parentId: root.id, timeCreated: 1 });
    const child = row('child', { platform: 'connection-b', creator: { platform: current.platform, sessionId: current.id, createdAt: 3 } });
    const other = row('other', { platform: 'connection-b', parentId: current.id });
    const family = sessionLineage(current, [root, current], [current, sibling, child, other]);
    expect(family.root).toEqual(root);
    expect([...family.path]).toEqual([lineageKey(current), lineageKey(root)]);
    expect(family.children.get(lineageKey(root))).toEqual([sibling, current]);
    expect(family.children.get(lineageKey(current))).toEqual([child]);
    expect(family.unavailableParent).toBe(false);
  });

  it('keeps Ocman children under a conversation that switched platforms', () => {
    const root = row('ocm_00000000-0000-4000-8000-000000000001', { platform: 'claude' });
    const before = row('ocm_00000000-0000-4000-8000-000000000002', { platform: 'codex', parentId: root.id, timeCreated: 1 });
    const launched = row('ocm_00000000-0000-4000-8000-000000000003', { platform: 'future', creator: { platform: 'codex', sessionId: root.id, createdAt: 2 }, timeCreated: 2 });
    const family = sessionLineage(before, [], [root, before, launched]);
    expect(family.root).toEqual(root);
    expect(family.unavailableParent).toBe(false);
    expect(family.children.get(lineageKey(root))).toEqual([before, launched]);
  });

  it('cuts ancestor cycles and ignores self-links', () => {
    const a = row('a', { parentId: 'b' });
    const b = row('b', { parentId: 'a' });
    const family = sessionLineage(a, [b], []);
    expect(family.root).toEqual(b);
    expect(family.children.get(lineageKey(b))).toEqual([a]);
    expect(family.children.has(lineageKey(a))).toBe(false);
    expect(sessionLineage(row('a', { parentId: 'a' }), [], []).children.size).toBe(0);
  });

  it('takes live state from the catalog, except for native subagents', () => {
    const current = row('current', { parentId: 'root', sourceChild: true, status: 'busy' });
    const agent = row('agent', { parentId: 'current', sourceChild: true, status: 'done' });
    const family = sessionLineage(current, [row('root', { status: 'busy', seen: false }), agent], [
      row('root', { status: 'done', seen: true }), { ...agent, status: 'busy' }, { ...current, status: 'done' },
    ]);
    expect(family.root).toMatchObject({ status: 'done', seen: true });
    expect(family.children.get(lineageKey(current))).toMatchObject([{ status: 'done' }]);
    expect(family.children.get(lineageKey(family.root))).toMatchObject([{ status: 'busy' }]);
  });
});
