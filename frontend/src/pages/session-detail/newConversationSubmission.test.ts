import { describe, expect, it } from 'vitest';
import { durableStartRequest, type Ready } from './newConversationSubmission';

const ready = { catalog: { defaults: { worktree: 'current' } }, canWorktree: true, worktrees: [], platform: 'opencode', model: 'prov/m' } as unknown as Ready;
const params = { directory: '/repo', remoteId: 'local', platformForModel: () => 'opencode', inventoryKnown: false };

describe('durableStartRequest', () => {
  it('carries an explicit permission posture to the accepted draft', () => {
    const rules = [{ permission: '*', pattern: '*', action: 'allow' as const }];
    expect(durableStartRequest(ready, { model: 'prov/m' }, { ...params, permissionRules: rules }, 'hi').permissionRules).toEqual(rules);
  });

  it('uses the prepared account for durable start only if it matches and discovery has not ruled it out', () => {
    const prepared = { ...ready, platform: 'r-box:cnx_work' };
    const pending = { ...params, remoteId: 'box', platformForModel: () => undefined };
    const selected = { model: 'cnx_work:prov/m' };
    expect(durableStartRequest(prepared, selected, pending, 'hi').platform).toBe('r-box:cnx_work');
    expect(() => durableStartRequest(prepared, { model: 'cnx_other:prov/m' }, pending, 'hi')).toThrow('different connection');
    expect(() => durableStartRequest(prepared, selected, { ...pending, inventoryKnown: true }, 'hi')).toThrow('unavailable');
    expect(() => durableStartRequest(prepared, selected, { ...pending, platformForModel: () => 'r-other:cnx_work' }, 'hi')).toThrow('different connection');
  });

});
