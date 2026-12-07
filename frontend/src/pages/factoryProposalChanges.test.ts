import { expect, it } from 'vitest';
import type { FactoryIssue, FactoryProposal } from '../lib/api';
import { proposalBaseline, proposalChanges } from './factoryProposalChanges';

const issue = (id: string, overrides: Partial<FactoryIssue> = {}): FactoryIssue => ({ id, epicId: 'epic', project: '/repo', kind: 'task', title: id, status: 'open', ...overrides });
const manifest = (issues: FactoryIssue[]): FactoryProposal['manifest'] => ({ epicId: 'epic', molId: 'mol', project: '/repo', nodes: [], issues });

it('highlights first-amendment reparenting and new-task containment against the materialized baseline', () => {
  const old: FactoryProposal['manifest'] = { epicId: 'epic', molId: 'mol', project: '/repo', nodes: [{ key: 'work', type: 'implementation', requirement: 'required' }] };
  const baseIssues = [issue('old-parent', { kind: 'mol' }), issue('new-parent', { kind: 'mol' }), issue('runtime-work', { manifestKey: 'work', parentId: 'old-parent' })];
  const next = { ...manifest([baseIssues[0], baseIssues[1], { ...baseIssues[2], parentId: 'new-parent' }, issue('new-task', { parentId: 'new-parent' })]), baseIssues };
  expect(proposalChanges(next, old).addedIssues).toEqual(new Set(['new-task']));
  expect(proposalChanges(next, old).addedEdges).toEqual(new Set(['hierarchy:new-parent->runtime-work', 'hierarchy:new-parent->new-task']));
});

it('compares to the approved baseline even when newer unapproved revisions exist', () => {
  const baseline: FactoryProposal = { revision: 2, contentHash: 'base', manifest: manifest([issue('old')]) };
  const intermediate: FactoryProposal = { revision: 3, contentHash: 'middle', manifest: manifest([issue('old'), issue('first')]) };
  const current: FactoryProposal = { revision: 4, contentHash: 'new', manifest: { ...manifest([issue('old'), issue('first'), issue('second')]), baseRevision: 2 } };
  expect(proposalBaseline(current, [intermediate, current, baseline])).toBe(baseline);
  expect(proposalChanges(current.manifest, baseline.manifest).addedIssues).toEqual(new Set(['first', 'second']));
  expect(proposalBaseline({ ...current, manifest: { ...current.manifest, baseRevision: 0 } }, [baseline, intermediate])).toBeUndefined();
  expect(proposalBaseline({ ...current, manifest: manifest([]) }, [baseline, intermediate])).toBe(intermediate);
});

it('does not label existing Formula scaffolding or materialized work as additions', () => {
  const old: FactoryProposal['manifest'] = { epicId: 'epic', molId: 'mol', project: '/repo', nodes: [{ key: 'work', type: 'implementation', requirement: 'required' }] };
  const next = manifest([issue('mol', { kind: 'mol' }), issue('approve', { kind: 'gate' }), issue('runtime', { manifestKey: 'work', dependsOn: [{ id: 'approve', type: 'blocks' }] }), issue('verify', { workflow: { key: 'verify', kind: 'verification', config: {} } })]);
  expect(proposalChanges(next, old).addedIssues.size).toBe(0);
  expect(proposalChanges(next, old).addedEdges.size).toBe(0);
  expect(proposalChanges(old).addedIssues).toEqual(new Set(['work']));
});
