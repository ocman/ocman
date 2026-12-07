import { describe, it, expect } from 'vitest';
import { buildScopeTree, matchesScope, type ScopeNode } from './projectTree';

// Helper: walk the tree depth-first and return [path, projectCount, depth]
// triples, useful for asserting overall shape without writing huge nested
// object literals in every test.
function flatten(tree: ScopeNode[], depth = 0): Array<[string, number, number]> {
  const out: Array<[string, number, number]> = [];
  for (const node of tree) {
    out.push([node.path, node.projectCount, depth]);
    out.push(...flatten(node.children, depth + 1));
  }
  return out;
}

describe('buildScopeTree', () => {

  it('skips empty / blank directories', () => {
    const tree = buildScopeTree([
      { directory: '' },
      { directory: '   ' },
      { directory: '/real/project' },
    ]);
    const paths = flatten(tree).map((r) => r[0]);
    expect(paths).toEqual(['/real/project']);
  });

});

describe('matchesScope', () => {

  it('treats a trailing slash on the scope as the same scope', () => {
    expect(matchesScope('/repo/foo', '/repo/foo/')).toBe(true);
    expect(matchesScope('/repo/foo/sub', '/repo/foo/')).toBe(true);
    expect(matchesScope('/repo/foobar', '/repo/foo/')).toBe(false);
  });
});
