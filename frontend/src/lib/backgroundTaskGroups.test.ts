import { describe, expect, it } from 'vitest';
import type { BackgroundTask } from './backgroundTasks';
import { groupBackgroundTasks } from './backgroundTaskGroups';

function task(id: string, overrides: Partial<BackgroundTask> = {}): BackgroundTask {
  return { id, key: 'scan', title: 'Scan', kind: 'history', ownerId: 'local', status: 'succeeded',
    createdAt: 1000, updatedAt: 2000, progress: { phase: 'Checking', completed: 0, total: null, counters: {} }, ...overrides };
}

describe('background task grouping', () => {
  it('keeps owners, kinds, keys and scopes separate and falls back to title for unkeyed work', () => {
    const tasks = [task('one'), task('two'), task('remote', { ownerId: 'remote' }), task('kind', { kind: 'import' }),
      task('key', { key: 'other' }), task('scope', { scope: 'project' }), task('title', { key: undefined })];
    const groups = groupBackgroundTasks(tasks);
    expect(groups).toHaveLength(6);
    expect(groups.find(group => group.runs.length === 2)?.runs.map(run => run.id)).toEqual(['one', 'two']);
    expect(groupBackgroundTasks([...tasks].reverse()).map(group => group.key)).toEqual(groups.map(group => group.key));
    expect(tasks.map(run => run.id)).toEqual(['one', 'two', 'remote', 'kind', 'key', 'scope', 'title']);
  });

});
