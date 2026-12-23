// @vitest-environment jsdom

import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { WorkingTreeChangesSidebar } from './WorkingTreeChangesSidebar';

vi.mock('../lib/useWorkingTreeDiff', () => ({
  useWorkingTreeDiff: () => ({
    data: {
      repo: '/repo',
      branch: 'main',
      ahead: 1,
      behind: 8,
      truncated: false,
      files: [{
        path: 'src/b.ts',
        oldPath: 'src/a.ts',
        status: 'renamed',
        additions: 1,
        deletions: 1,
        diff: 'diff --git a/src/a.ts b/src/b.ts',
        isBinary: false,
      }],
    },
    loading: false,
    error: null,
    notRepo: false,
    refresh: vi.fn(),
  }),
}));

it('passes structured rename paths to the fullscreen browser', async () => {
  let openFullscreen: () => void = () => {};
  render(<WorkingTreeChangesSidebar directory="/repo" onFullscreen={(open) => { openFullscreen = open; }} />);

  act(() => openFullscreen());

  const dialog = screen.getByRole('dialog', { name: 'Working tree' });
  const tree = within((await within(dialog).findByTestId('changed-files-tree')).shadowRoot as unknown as HTMLElement);
  expect(tree.getByRole('treeitem', { name: 'b.ts' })).toBeInTheDocument();
});

it('explains the branch, upstream counts, and working tree status on keyboard focus', async () => {
  render(<WorkingTreeChangesSidebar directory="/repo" />);
  const label = 'Current branch: main · 1 commit ahead of upstream · 8 commits behind upstream · Uncommitted changes';
  const gitStatus = screen.getByRole('img', { name: label });
  expect(screen.getByTitle('Renamed file')).toHaveTextContent('R');
  expect(gitStatus).toHaveAttribute('tabindex', '0');
  fireEvent.focus(gitStatus);
  expect(await screen.findByRole('tooltip')).toHaveTextContent(label);
});
