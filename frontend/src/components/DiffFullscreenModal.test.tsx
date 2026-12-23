// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { DiffFullscreenModal, type FullscreenDiffFile } from './DiffFullscreenModal';

const files: FullscreenDiffFile[] = [
  { key: 'a', path: 'src/one.ts', additions: 3, deletions: 1, body: <div>diff-one</div> },
  { key: 'b', path: 'src/deep/two.ts', additions: 0, deletions: 5, body: <div>diff-two</div> },
];

// The tree loads with the modal and renders inside a shadow root, which
// screen queries skip.
async function tree() {
  return within((await screen.findByTestId('changed-files-tree')).shadowRoot as unknown as HTMLElement);
}

describe('DiffFullscreenModal', () => {
  it('lets reviewers jump from file groups to the original diff', async () => {
    const user = userEvent.setup();
    const grouped = [{ ...files[0], path: '/home/docs/project/src/one.ts', label: 'src/one.ts' }, files[1], ...['README.md', 'src/one.test.ts', 'pnpm-lock.yaml'].map(path => ({
      ...files[0], key: path, path, body: <div>{`diff for ${path}`}</div>,
    }))];
    render(<DiffFullscreenModal title="Working tree" files={grouped} onClose={vi.fn()} />);
    await user.click(screen.getByText('Review guide', { exact: true }));
    await user.click(screen.getByText('Implementation and other files (2)', { exact: true }));
    expect(screen.getByRole('button', { name: 'src/one.ts' })).toBeVisible();
    expect(screen.getByText('Documentation (1)', { exact: true })).toBeVisible();
    await user.click(screen.getByText('Tests (1)', { exact: true }));
    await user.click(screen.getByRole('button', { name: 'src/one.test.ts' }));
    expect(screen.getByText('diff for src/one.test.ts')).toBeVisible();
    const fileTree = await tree();
    await waitFor(() => expect(fileTree.getByRole('treeitem', { name: /^one\.test\.ts(,|$)/ })).toHaveAttribute('aria-selected', 'true'));
  });

  it('nests files under their directories with change counts', async () => {
    render(<DiffFullscreenModal title="Working tree" files={files} onClose={vi.fn()} />);
    const t = await tree();
    expect(t.getByRole('treeitem', { name: /^src(,|$)/ })).toBeInTheDocument();
    expect(t.getByRole('treeitem', { name: /^deep(,|$)/ })).toBeInTheDocument();
    expect(t.getByRole('treeitem', { name: /^one\.ts(,|$)/ })).toHaveTextContent('+3');
    expect(t.getByRole('treeitem', { name: /^two\.ts(,|$)/ })).toHaveTextContent('-5');
  });

  it('does not treat an arrow in a filename as a rename', async () => {
    const arrowFile = [{ ...files[0], path: 'src/a → b.ts', label: 'src/a → b.ts' }];
    render(<DiffFullscreenModal title="Working tree" files={arrowFile} onClose={vi.fn()} />);
    expect((await tree()).getByRole('treeitem', { name: /^a → b\.ts(,|$)/ })).toBeInTheDocument();
  });

  it('follows a refreshed file list', async () => {
    const { rerender } = render(<DiffFullscreenModal title="Working tree" files={files} onClose={vi.fn()} />);
    const t = await tree();
    expect(await t.findByRole('treeitem', { name: /^one\.ts(,|$)/ })).toBeInTheDocument();
    rerender(<DiffFullscreenModal title="Working tree" files={[files[1]]} onClose={vi.fn()} />);
    await waitFor(() => expect(t.queryByRole('treeitem', { name: /^one\.ts(,|$)/ })).not.toBeInTheDocument());
    expect(t.getByRole('treeitem', { name: /^two\.ts(,|$)/ })).toBeInTheDocument();
    expect(screen.getByText('diff-two')).toBeInTheDocument();
  });

  it('renders an empty state with no files', () => {
    render(<DiffFullscreenModal title="Session changes" files={[]} onClose={vi.fn()} />);
    expect(screen.getByText('No changes to show.')).toBeInTheDocument();
    expect(screen.getByText('0 files')).toBeInTheDocument();
  });

});


