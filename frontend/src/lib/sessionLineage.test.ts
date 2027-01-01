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

  it('drops finished work and notices the live catalog omits', () => {
    const current = row('current', { parentId: 'root', sourceChild: true });
    const stale = { backgroundTaskCount: 1, backgroundServiceCount: 1, resetsAt: 9, notice: { kind: 'rate_limit', message: 'old', retryAt: 9, attempt: 1 } };
    const { root } = sessionLineage(current, [row('root', stale)], [row('root', { status: 'done' })]);
    expect(root.backgroundTaskCount).toBeUndefined();
    expect(root.backgroundServiceCount).toBeUndefined();
    expect(root.resetsAt).toBeUndefined();
    expect(root.notice).toBeUndefined();
    expect(sessionLineage(row('root', stale), [], [row('root')]).root.backgroundTaskCount).toBeUndefined();
    // Without a catalog row the snapshot is all there is.
    expect(sessionLineage(current, [row('root', stale)], []).root.backgroundTaskCount).toBe(1);
  });

  it('takes prompt flags from the catalog for every listed session', () => {
    const prompt = { pendingPermission: true, pendingQuestion: false };
    const none = { pendingPermission: false, pendingQuestion: false };
    const current = row('current', none);
    const agent = row('agent', { parentId: 'current', sourceChild: true, ...none });
    const family = sessionLineage(current, [current, agent], [{ ...current, ...prompt }, { ...agent, ...prompt }]);
    expect(family.root).toMatchObject(prompt);
    expect(family.children.get(lineageKey(current))).toMatchObject([prompt]);
  });

  it.each(['root', 'child'])('keeps the open session’s own state as the %s when the catalog does not list it', (position) => {
    const parentId = position === 'child' ? 'parent' : undefined;
    const current = row('current', { parentId, backgroundTaskCount: 1, pendingPermission: true });
    // The tree copy lacks the watch count that the server adds to the detail.
    const copy = row('current', { parentId, pendingPermission: false, sourceChild: position === 'child' });
    const family = sessionLineage(current, [row('parent'), copy], []);
    const own = position === 'child' ? family.children.get(lineageKey(family.root))?.[0] : family.root;
    expect(own).toMatchObject({ id: 'current', backgroundTaskCount: 1, pendingPermission: true });
  });
});
