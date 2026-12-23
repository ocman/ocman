// @vitest-environment jsdom

import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { api, type FileChange } from '../lib/api';
import { ChangedFileRow } from './ChangedFileRow';
import { SessionChangesSidebar } from './SessionChangesSidebar';
import { WorkingTreeChangesSidebar } from './WorkingTreeChangesSidebar';

vi.mock('../lib/api', () => ({ api: { repoFile: vi.fn() } }));
vi.mock('./RawDiffView', () => ({
  RawDiffView: ({ diff, filePath }: { diff: string; filePath: string }) => <pre aria-label={filePath}>{diff}</pre>,
}));
vi.mock('./DiffView', () => ({
  DiffView: ({ before, after }: { before: string; after: string }) => <pre>{before} → {after}</pre>,
}));
vi.mock('../lib/useCapabilities', () => ({ usePlatformCapabilities: () => ({ fileChanges: true }) }));
vi.mock('../lib/useSessionChanges', () => ({
  useSessionChanges: () => ({
    data: { supported: true, files: [change], filesChanged: 1, totalAdditions: 3, totalDeletions: 2 },
    loading: false, error: null, refresh: vi.fn(),
  }),
}));
vi.mock('../lib/useWorkingTreeDiff', () => ({
  useWorkingTreeDiff: () => ({
    data: { files: [
      { path: 'src/new.ts', oldPath: 'src/old.ts', status: 'renamed', additions: 3, deletions: 2, diff: 'working patch' },
      { path: 'image.png', status: 'untracked', additions: 0, deletions: 0, isBinary: true },
      { path: 'icon.SVG', status: 'modified', additions: 1, deletions: 1, diff: 'svg patch' },
      { path: 'archive.bin', status: 'modified', additions: 0, deletions: 0, isBinary: true },
      { path: 'deleted.png', status: 'deleted', additions: 0, deletions: 0, isBinary: true },
      { path: 'no-patch.png', status: 'untracked', additions: 0, deletions: 0, diff: '' },
    ] },
    loading: false, error: null, notRepo: false, refresh: vi.fn(),
  }),
}));

const change: FileChange = {
  path: '/repo/src/file.ts', displayPath: 'src/file.ts', additions: 3, deletions: 2,
  editCount: 2, firstEditAt: 0, lastEditAt: 1, patch: 'session patch',
  edits: [
    { partId: '1', messageId: 'm1', timeCreated: 0, tool: 'edit', additions: 1, deletions: 1, patch: 'first edit' },
    { partId: '2', messageId: 'm2', timeCreated: 1, tool: 'edit', additions: 2, deletions: 1, before: 'old', after: 'new' },
  ],
};

function dialog() {
  return within(screen.getByRole('dialog'));
}

it('calls onOpen on click and keyboard activation', async () => {
  const user = userEvent.setup();
  const onOpen = vi.fn();
  render(<ChangedFileRow path="file.ts" additions={0} deletions={0} onOpen={onOpen} />);
  expect(screen.getByTitle('file.ts')).toHaveTextContent('file.ts');
  await user.tab();
  await user.keyboard('{Enter}');
  await user.click(screen.getByRole('button', { name: 'file.ts' }));
  expect(onOpen).toHaveBeenCalledTimes(2);
});

it('opens the session changes modal on the clicked file with its individual edits', async () => {
  const user = userEvent.setup();
  render(<SessionChangesSidebar sessionId="s1" platformId="test" />);
  const row = screen.getByRole('button', { name: 'src/file.ts+3-2' });
  expect(within(row).getByTitle(change.path)).toHaveTextContent(change.displayPath);
  expect(screen.queryByText('session patch')).not.toBeInTheDocument();
  await user.click(row);
  expect(await dialog().findByLabelText(change.path)).toHaveTextContent('session patch');
  await user.click(dialog().getByRole('button', { name: 'Show 2 individual edits' }));
  expect(await dialog().findByText('first edit')).toBeInTheDocument();
  expect(await dialog().findByText('old → new')).toBeInTheDocument();
  await user.click(dialog().getByRole('button', { name: 'Hide 2 individual edits' }));
  expect(dialog().queryByText('first edit')).not.toBeInTheDocument();
});

it('opens the working tree on the clicked image and keeps the rename diff and badges', async () => {
  const user = userEvent.setup();
  vi.mocked(api.repoFile).mockClear().mockResolvedValue({ path: 'image.png', content: 'aW1hZ2U=', size: 5, binary: true, mimeType: 'image/png' });
  render(<WorkingTreeChangesSidebar directory="/repo/subdir" remoteId="remote-box" />);
  const renamed = screen.getByRole('button', { name: 'Rsrc/old.ts → src/new.ts+3-2' });
  const binary = screen.getByRole('button', { name: '?image.png' });
  expect(within(renamed).getByTitle('Renamed file')).toHaveTextContent('R');
  expect(within(renamed).getByTitle('src/new.ts')).toHaveTextContent('src/old.ts → src/new.ts');
  expect(within(binary).getByTitle('Untracked file')).toHaveTextContent('?');
  expect(screen.queryByText('working patch')).not.toBeInTheDocument();
  expect(api.repoFile).not.toHaveBeenCalled();

  // The binary file is second in the list, so this proves the modal
  // opens on the clicked row rather than the first file.
  await user.click(binary);
  expect(await dialog().findByRole('img', { name: 'image.png' })).toHaveAttribute('src', 'data:image/png;base64,aW1hZ2U=');
  expect(api.repoFile).toHaveBeenCalledWith('/repo/subdir', 'image.png', 'remote-box', expect.any(AbortSignal));
  expect(dialog().queryByText('working patch')).not.toBeInTheDocument();
  await user.click(dialog().getByRole('button', { name: 'Close' }));

  await user.click(renamed);
  expect(await dialog().findByLabelText('src/new.ts')).toHaveTextContent('working patch');
  expect(api.repoFile).toHaveBeenCalledTimes(1);
});

it('previews text SVGs, retains the non-image binary fallback, and does not fetch deleted files', async () => {
  const user = userEvent.setup();
  vi.mocked(api.repoFile).mockClear().mockImplementation(async (_dir, path) => path === 'icon.SVG'
    ? { path, content: '', size: 11 * 1024 * 1024, truncated: true, mimeType: 'image/svg+xml' }
    : { path, content: '', size: 3, binary: true });
  render(<WorkingTreeChangesSidebar directory="/repo" />);

  await user.click(screen.getByTitle('icon.SVG'));
  expect(await dialog().findByText('Image exceeds the 10 MiB preview limit.')).toBeInTheDocument();
  expect(dialog().queryByText('svg patch')).not.toBeInTheDocument();
  await user.click(dialog().getByRole('button', { name: 'Close' }));

  await user.click(screen.getByTitle('archive.bin'));
  expect(await dialog().findByText('Binary file — diff not shown.')).toBeInTheDocument();
  await user.click(dialog().getByRole('button', { name: 'Close' }));

  await user.click(screen.getByTitle('deleted.png'));
  expect(dialog().getByText('Binary file — diff not shown.')).toBeInTheDocument();
  expect(vi.mocked(api.repoFile).mock.calls.map(([, path, owner]) => [path, owner])).toEqual([['icon.SVG', 'local'], ['archive.bin', 'local']]);
});

it('keeps the text patch when the file reader refuses an image-named symlink', async () => {
  vi.mocked(api.repoFile).mockClear().mockRejectedValue(new Error('File not found'));
  render(<WorkingTreeChangesSidebar directory="/repo" />);

  await userEvent.setup().click(screen.getByTitle('icon.SVG'));
  expect(await dialog().findByLabelText('icon.SVG')).toHaveTextContent('svg patch');
  expect(api.repoFile).toHaveBeenCalledWith('/repo', 'icon.SVG', 'local', expect.any(AbortSignal));
});

it('offers a retry when a preview read fails and no patch is available', async () => {
  const user = userEvent.setup();
  vi.mocked(api.repoFile).mockClear()
    .mockRejectedValueOnce(new Error('File not found'))
    .mockResolvedValueOnce({ path: 'no-patch.png', content: 'aW1hZ2U=', size: 5, mimeType: 'image/png' });
  render(<WorkingTreeChangesSidebar directory="/repo" />);

  await user.click(screen.getByTitle('no-patch.png'));
  expect(await dialog().findByText('File not found')).toBeInTheDocument();
  await user.click(dialog().getByRole('button', { name: 'Retry' }));
  expect(await dialog().findByRole('img', { name: 'no-patch.png' })).toBeInTheDocument();
});
