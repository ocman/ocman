import { describe, expect, it } from 'vitest';
import { compileFile, regressions, staleAllowances } from './check-react-compiler.mjs';

describe('compileFile', () => {
  it('compiles a component with a defaulted prop', async () => {
    expect(await compileFile('Probe.tsx', 'export function Probe({ size = 12 }: { size?: number }) { return <b title={`${size}`} />; }'))
      .toEqual({ compiled: 1, skipped: [] });
  });

  it('reports a function the compiler skips once, with its line and first reason', async () => {
    const code = `import { useRef } from 'react';
export function Probe({ a, b }: { a: number; b: number }) {
  const first = useRef(a);
  const second = useRef(b);
  first.current = a;
  second.current = b;
  return <b title={\`\${a}\${b}\`} />;
}`;
    expect(await compileFile('Probe.tsx', code))
      .toEqual({ compiled: 0, skipped: [{ line: 2, reason: 'Cannot access refs during render' }] });
  });

  it('ignores files without components or hooks', async () => {
    expect(await compileFile('plain.ts', 'export const sum = (a: number, b: number) => a + b;'))
      .toEqual({ compiled: 0, skipped: [] });
  });
});

describe('regressions', () => {
  const skipped = [{ line: 2, reason: 'first' }, { line: 9, reason: 'second' }];

  it('accepts files at or below their baseline', () => {
    expect(regressions([
      { file: 'src/a.tsx', skipped }, { file: 'src/b.tsx', skipped: [] }, { file: 'src/c.tsx', skipped: [] },
    ], { 'src/a.tsx': 2, 'src/b.tsx': 1 })).toEqual([]);
  });

  it('names every skip in files above their baseline and in unlisted files', () => {
    expect(regressions([{ file: 'src/a.tsx', skipped }, { file: 'src/new.tsx', skipped: [skipped[0]] }], { 'src/a.tsx': 1 }))
      .toEqual([
        'src/a.tsx: 2 skipped, baseline allows 1\n    line 2: first\n    line 9: second',
        'src/new.tsx: 1 skipped, baseline allows 0\n    line 2: first',
      ]);
  });
});

it('reports allowances left behind by removed skips and files', () => {
  const skipped = [{ line: 2, reason: 'first' }];
  expect(staleAllowances([{ file: 'src/a.tsx', skipped }, { file: 'src/b.tsx', skipped }], { 'src/a.tsx': 1, 'src/b.tsx': 2, 'src/gone.tsx': 1 }))
    .toEqual(['src/b.tsx: baseline allows 2, 1 skipped', 'src/gone.tsx: baseline allows 1, 0 skipped']);
});
