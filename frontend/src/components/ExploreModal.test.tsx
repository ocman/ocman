// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { api } from '../lib/api';
import { SessionActionBar } from '../pages/session-detail/SessionActionBar';
import { LinkedFileExplorer } from './LinkedFileExplorer';
import checkboxStyles from './CheckboxField.module.css';
// Test modal behavior without timing the first lazy module transform.
import './ExploreModal';

// Shiki highlighting is not the subject here.
vi.mock('@pierre/diffs/react', () => ({
  File: ({ file }: { file: { name: string; contents: string } }) => <pre>{file.contents}</pre>,
}));

function tree() {
  return within(screen.getByTestId('explore-tree').shadowRoot as unknown as HTMLElement);
}

function actionBar(remoteId?: string, dir = '/repo/wt') {
  return (
    <MemoryRouter initialEntries={['/session/s1']}>
      <SessionActionBar sessionId="s1" directory={dir} remoteId={remoteId} tmuxAvailable={false}
        portAvailable liveConnectionHint={undefined} platformName="Agent" launching={false}
        onNewSession={vi.fn()} onLaunch={vi.fn()} />
    </MemoryRouter>
  );
}

beforeEach(() => {
  vi.restoreAllMocks();
  vi.spyOn(api, 'repoFiles').mockResolvedValue({ root: '/repo/wt', files: ['src/a.ts', 'img.png', 'big.txt'] });
  vi.spyOn(api, 'repoFile').mockImplementation(async (_dir, path) => ({
    'src/a.ts': { path, content: 'const a = 1;', size: 12 },
    'img.png': { path, content: '', size: 9, binary: true },
    'big.txt': { path, content: 'head', size: 2e6, truncated: true },
  })[path]!);
});

it('opens from the conversation action bar and shows the selected file', async () => {
  const user = userEvent.setup();
  render(actionBar('rem1'));
  const explore = screen.getByRole('button', { name: 'Explore' });
  await user.click(explore);

  await waitFor(() => expect(tree().getByRole('treeitem', { name: 'src' })).toBeInTheDocument());
  expect(api.repoFiles).toHaveBeenCalledWith('/repo/wt', 'rem1', expect.anything(), false);
  expect(screen.getByText(/3 files/)).toBeInTheDocument();
  expect(screen.getByText('Select a file to view it.')).toBeInTheDocument();

  await user.click(tree().getByRole('treeitem', { name: 'img.png' }));
  expect(await screen.findByText('Binary file, not shown.')).toBeInTheDocument();
  await user.click(tree().getByRole('treeitem', { name: 'big.txt' }));
  expect(await screen.findByText('Showing the first 1 MiB of this file.')).toBeInTheDocument();
  expect(api.repoFile).toHaveBeenLastCalledWith('/repo/wt', 'big.txt', 'rem1', expect.anything(), false);
  const download = screen.getByRole('link', { name: 'Download' });
  expect(download).toHaveAttribute('href', '/api/git/file/download?dir=%2Frepo%2Fwt&path=big.txt&remoteId=rem1');


  await user.click(screen.getByRole('button', { name: 'Close' }));
  expect(screen.queryByTestId('explore-modal')).not.toBeInTheDocument();
  expect(explore).toHaveFocus();
});

function renderLinkedFile(path: string) {
  function LocationSearch() {
    return <output>{useLocation().search}</output>;
  }
  render(<MemoryRouter initialEntries={[`/session/s1?platform=example&exploreFile=${encodeURIComponent(path)}`]}>
    <LinkedFileExplorer dir="/repo/wt/src" remoteId="rem1" />
    <LocationSearch />
  </MemoryRouter>);
}

it.each(['src/a.ts', './a.ts'])('preselects the checkout file for %s and clears the link on close', async path => {
  renderLinkedFile(path);
  expect(await screen.findByText('const a = 1;')).toBeInTheDocument();
  expect(api.repoFile).toHaveBeenCalledWith('/repo/wt/src', 'src/a.ts', 'rem1', expect.anything(), false);
  await userEvent.setup().click(screen.getByRole('button', { name: 'Close' }));
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  expect(screen.getByText('?platform=example')).toBeInTheDocument();
});

it.each(['src/missing.ts', './missing.ts', '.env'])('does not read an unlisted linked path %s', async path => {
  renderLinkedFile(path);
  expect(await screen.findByText('The linked file is not listed in this checkout.')).toBeInTheDocument();
  expect(api.repoFile).not.toHaveBeenCalled();
});

it.each([
  [404, 'The file is no longer available'],
  [503, 'The session owner is unavailable'],
  [502, 'The server returned HTTP 502'],
])('keeps a failed download in Explorer with a retry for HTTP %s', async (status, message) => {
  const request = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(null, { status }));
  renderLinkedFile('src/a.ts');
  expect(await screen.findByText('const a = 1;')).toBeInTheDocument();
  await userEvent.setup().click(screen.getByText('Download', { exact: true }));
  expect(await screen.findByRole('alert')).toHaveTextContent(`Download unavailable. ${message}`);
  expect(screen.getByRole('button', { name: 'Retry download' })).toBeVisible();
  expect(screen.getByText('const a = 1;')).toBeInTheDocument();
  expect(request).toHaveBeenCalledWith(
    '/api/git/file/download?dir=%2Frepo%2Fwt%2Fsrc&path=src%2Fa.ts&remoteId=rem1',
    expect.objectContaining({ method: 'HEAD' }),
  );
});

it('hands a successful download to the browser as an attachment', async () => {
  vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(null, { status: 200 }));
  renderLinkedFile('src/a.ts');
  await userEvent.setup().click(await screen.findByRole('link', { name: 'Download' }));
  await waitFor(() => expect(screen.getByTitle('File download')).toHaveAttribute(
    'src', '/api/git/file/download?dir=%2Frepo%2Fwt%2Fsrc&path=src%2Fa.ts&remoteId=rem1',
  ));
  expect(screen.getByText('const a = 1;')).toBeInTheDocument();
});

it('opens an ignored linked file after the user enables ignored files', async () => {
  renderLinkedFile('./report.txt');
  expect(await screen.findByText('The linked file is not listed in this checkout.')).toBeInTheDocument();

  vi.mocked(api.repoFiles).mockResolvedValue({ root: '/repo/wt', files: ['src/report.txt'] });
  vi.mocked(api.repoFile).mockResolvedValue({ path: 'src/report.txt', content: 'Generated report', size: 16 });
  await userEvent.setup().click(screen.getByRole('checkbox', { name: 'Show ignored files' }));

  expect(await screen.findByText('Generated report')).toBeInTheDocument();
  expect(screen.getByRole('link', { name: 'Download' })).toHaveAttribute(
    'href', '/api/git/file/download?dir=%2Frepo%2Fwt%2Fsrc&path=src%2Freport.txt&remoteId=rem1&ignored=1',
  );
});

it('resolves an absolute file outside the session subdirectory against the owner checkout root', async () => {
  vi.mocked(api.repoFiles).mockResolvedValue({ root: '/repo/wt', files: ['big.txt'] });
  renderLinkedFile('/repo/wt/big.txt');
  expect(await screen.findByText('Showing the first 1 MiB of this file.')).toBeInTheDocument();
  expect(api.repoFile).toHaveBeenCalledWith('/repo/wt/src', 'big.txt', 'rem1', expect.anything(), false);
});

it('refuses absolute paths outside the checkout even when the relative name is listed', async () => {
  renderLinkedFile('/repo/other/src/a.ts');
  expect(await screen.findByText('The linked file is not listed in this checkout.')).toBeInTheDocument();
  expect(api.repoFile).not.toHaveBeenCalled();
});

it.each([
  ['directory', 'rem1', '/repo/other'],
  ['owner', 'rem2', '/repo/wt'],
])('drops the open file when the %s changes', async (_what, remoteId, dir) => {
  const user = userEvent.setup();
  const { rerender } = render(actionBar('rem1'));
  await user.click(screen.getByRole('button', { name: 'Explore' }));
  await waitFor(() => expect(tree().getByRole('treeitem', { name: 'img.png' })).toBeInTheDocument());
  await user.click(tree().getByRole('treeitem', { name: 'img.png' }));
  expect(await screen.findByText('Binary file, not shown.')).toBeInTheDocument();

  rerender(actionBar(remoteId, dir));
  await waitFor(() => expect(screen.queryByText('Binary file, not shown.')).not.toBeInTheDocument());
  expect(api.repoFiles).toHaveBeenLastCalledWith(dir, remoteId, expect.anything(), false);
});

it('toggles gitignored files', async () => {
  const user = userEvent.setup();
  render(actionBar('rem1'));
  await user.click(screen.getByRole('button', { name: 'Explore' }));
  await waitFor(() => expect(tree().getByRole('treeitem', { name: 'img.png' })).toBeInTheDocument());
  expect(api.repoFiles).toHaveBeenLastCalledWith('/repo/wt', 'rem1', expect.anything(), false);
  expect(screen.getByRole('checkbox', { name: 'Show ignored files' })).toHaveClass(checkboxStyles.input);

  vi.mocked(api.repoFiles).mockResolvedValue({ root: '/repo/wt', files: ['src/a.ts', '.env'] });
  await user.click(screen.getByRole('checkbox', { name: 'Show ignored files' }));
  await waitFor(() => expect(tree().getByRole('treeitem', { name: '.env' })).toBeInTheDocument());
  expect(api.repoFiles).toHaveBeenLastCalledWith('/repo/wt', 'rem1', expect.anything(), true);
  await user.click(tree().getByRole('treeitem', { name: '.env' }));
  await waitFor(() => expect(api.repoFile).toHaveBeenLastCalledWith('/repo/wt', '.env', 'rem1', expect.anything(), true));

  await user.click(screen.getByRole('checkbox', { name: 'Show ignored files' }));
  expect(screen.getByRole('checkbox', { name: 'Show ignored files' })).not.toBeChecked();
  expect(screen.getByText('Select a file to view it.')).toBeInTheDocument();
  expect(api.repoFiles).toHaveBeenLastCalledWith('/repo/wt', 'rem1', expect.anything(), false);
});

it('previews images from the owner and resets decode errors on selection', async () => {
  vi.mocked(api.repoFiles).mockResolvedValue({ root: '/repo/wt', files: ['a.png', 'b.svg'] });
  vi.mocked(api.repoFile).mockImplementation(async (_dir, path) => ({
    path, content: 'aW1hZ2U=', size: 5, binary: true,
    mimeType: path.endsWith('.svg') ? 'image/svg+xml' : 'image/png',
  }));
  const user = userEvent.setup();
  render(actionBar('rem1'));
  await user.click(screen.getByRole('button', { name: 'Explore' }));
  await waitFor(() => expect(tree().getByRole('treeitem', { name: 'a.png' })).toBeInTheDocument());
  await user.click(tree().getByRole('treeitem', { name: 'a.png' }));
  const img = await screen.findByRole('img', { name: 'a.png' });
  expect(img).toHaveAttribute('src', 'data:image/png;base64,aW1hZ2U=');
  expect(api.repoFile).toHaveBeenLastCalledWith('/repo/wt', 'a.png', 'rem1', expect.anything(), false);
  fireEvent.error(img);
  expect(screen.getByText('Unable to display this image.')).toBeInTheDocument();
  await user.click(tree().getByRole('treeitem', { name: 'b.svg' }));
  expect(await screen.findByRole('img', { name: 'b.svg' })).toHaveAttribute('src', 'data:image/svg+xml;base64,aW1hZ2U=');
  expect(screen.queryByText('Unable to display this image.')).not.toBeInTheDocument();
});

it('does not render a truncated image', async () => {
  vi.mocked(api.repoFile).mockResolvedValue({ path: 'img.png', content: '', size: 11e6, truncated: true, mimeType: 'image/png' });
  const user = userEvent.setup();
  render(actionBar());
  await user.click(screen.getByRole('button', { name: 'Explore' }));
  await waitFor(() => expect(tree().getByRole('treeitem', { name: 'img.png' })).toBeInTheDocument());
  await user.click(tree().getByRole('treeitem', { name: 'img.png' }));
  expect(await screen.findByText('Image exceeds the 10 MiB preview limit.')).toBeInTheDocument();
  expect(screen.queryByRole('img')).not.toBeInTheDocument();
});

it('opens the conversation share dialog without creating a link even when there is no workspace', async () => {
  vi.spyOn(api, 'listShareLinks').mockResolvedValue([]);
  const create = vi.spyOn(api, 'createShareLink');
  render(actionBar(undefined, ''));
  const user = userEvent.setup();
  const menu = screen.getByRole('button', { name: 'Session actions' });
  expect(screen.queryByRole('button', { name: 'Explore' })).not.toBeInTheDocument();
  await user.click(menu);
  await user.click(screen.getByRole('menuitem', { name: 'Share…' }));
  expect(await screen.findByRole('dialog', { name: 'Public share link' })).toBeVisible();
  expect(api.listShareLinks).toHaveBeenCalledWith('s1');
  expect(create).not.toHaveBeenCalled();
  await user.keyboard('{Escape}');
  expect(menu).toHaveFocus();
});
