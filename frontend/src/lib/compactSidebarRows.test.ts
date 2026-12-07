import { expect, it } from 'vitest';
import type { Session } from './api';
import { beginCompactSidebarRead, finishCompactSidebarRead, markCompactSidebarUpdate, preserveCompactSidebarRows } from './compactSidebarRows';

const row = (id: string, platform = 'local') => ({ id, platform, title: 'old', timeCreated: 1 } as Session);

it('preserves changed rows and insertions, not stale HTTP values', () => {
  const old = row('one');
  const read = beginCompactSidebarRead();
  try {
    const next = { ...old, title: 'new' };
    const added = { ...row('two'), lastUserPromptAt: 10 };
    markCompactSidebarUpdate(next);
    markCompactSidebarUpdate(added);
    expect(preserveCompactSidebarRows([old], [next, added], read)).toEqual([added, next]);
  } finally { finishCompactSidebarRead(read); }
});
it('keeps event removals removed without conflating owners', () => {
  const old = row('same');
  const remote = row('same', 'remote');
  const read = beginCompactSidebarRead();
  try {
    markCompactSidebarUpdate(old);
    expect(preserveCompactSidebarRows([old, remote], [remote], read)).toEqual([remote]);
  } finally { finishCompactSidebarRead(read); }
});
