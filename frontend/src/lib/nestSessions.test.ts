import { describe, it, expect } from 'vitest';
import { nestSessions } from './nestSessions';

type Row = { id: string; parentId?: string };


describe('nestSessions', () => {
  it('keeps distinct canonical sessions and their children separate across owners', () => {
    const rows = nestSessions([
      { id: 'ocm_local_parent', platform: 'local' },
      { id: 'ocm_remote_parent', platform: 'remote' },
      { id: 'ocm_child', parentId: 'ocm_remote_parent', platform: 'remote' },
      { id: 'ocm_orphan', parentId: 'ocm_missing', platform: 'local' },
    ]);
    expect(rows.map(({ session, depth }) => `${session.platform}:${session.id}:${depth}`))
      .toEqual(['local:ocm_local_parent:0', 'remote:ocm_remote_parent:0', 'remote:ocm_child:1', 'local:ocm_orphan:0']);
  });

  it('does not drop sessions caught in a pure cycle', () => {
    const rows = nestSessions<Row>([
      { id: 'ocm_a', parentId: 'ocm_b' },
      { id: 'ocm_b', parentId: 'ocm_a' },
    ]);
    // Neither is a root, but both must still appear exactly once.
    const ids = rows.map((r) => r.session.id).sort();
    expect(ids).toEqual(['ocm_a', 'ocm_b']);
    expect(rows).toHaveLength(2);
  });
});
