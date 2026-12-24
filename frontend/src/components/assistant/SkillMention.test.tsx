// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { sessionSkillFiles } from '../../lib/api.skillFiles';
import { SkillMentions, SkillMentionText } from './SkillMention';

it('preserves balanced parentheses inside a URL and leaves surrounding punctuation outside', () => {
  const href = 'https://example.com/wiki/Build_(software_(CI))';
  const { container } = render(<SkillMentionText text={`Read (${href}), then continue.`} />);
  expect(screen.getByRole('link', { name: href })).toHaveAttribute('href', href);
  expect(container).toHaveTextContent(`Read (${href}), then continue.`);
});

it('links the label and the target of a Markdown link separately', () => {
  render(<SkillMentionText text="See [https://x.dev/a](https://y.dev/b), then continue." />);
  expect(screen.getAllByRole('link').map((link) => link.getAttribute('href'))).toEqual(['https://x.dev/a', 'https://y.dev/b']);
});

it.each(['See ', 'See \\[a ', 'See `[` '])('keeps a plain URL whole after %j when its path contains the same characters', (before) => {
  const href = 'https://x.dev/a](b)';
  render(<SkillMentionText text={`${before}${href}, then continue.`} />);
  expect(screen.getByRole('link')).toHaveAttribute('href', href);
});

vi.mock('../../lib/api.skillFiles', () => ({ sessionSkillFiles: vi.fn() }));
vi.mock('@pierre/diffs/react', () => ({
  File: ({ file }: { file: { contents: string } }) => <pre>{file.contents}</pre>,
}));

it('opens the skill on its session owner and browses its supporting files', async () => {
  const fetchSkill = vi.mocked(sessionSkillFiles);
  fetchSkill.mockClear();
  fetchSkill.mockImplementation(async (_id, _owner, _name, path) => path
    ? { file: { path, size: 10, content: path === 'SKILL.md' ? '# Review instructions' : 'Supporting notes' } }
    : { list: { root: '', files: ['SKILL.md', 'references/notes.md'] } });
  const user = userEvent.setup();
  render(<MemoryRouter>
    <SkillMentions sessionId="sess-1" platform="r-machine:opencode" commands={[
      { name: 'review-pr', source: 'skill', hasSkillFiles: true },
      { name: 'ordinary', source: 'command' },
      { name: 'virtual', source: 'skill' },
    ]}>
      <SkillMentionText text="@review-pr 17" />
      <SkillMentionText text="@ordinary" />
      <SkillMentionText text="@virtual" />
      <SkillMentionText text="@review-pr.md" />
    </SkillMentions>
  </MemoryRouter>);
  expect(screen.getByText('@ordinary')).not.toHaveAttribute('aria-haspopup');
  expect(screen.getByText('@virtual')).not.toHaveAttribute('aria-haspopup');
  expect(screen.getByText('@review-pr.md')).not.toHaveAttribute('aria-haspopup');
  expect(fetchSkill).not.toHaveBeenCalled();

  const mention = screen.getByRole('button', { name: '@review-pr' });
  mention.focus();
  await user.keyboard('{Enter}');
  const dialog = await screen.findByRole('dialog', { name: '@review-pr' });
  expect(await within(dialog).findByRole('heading', { name: 'Review instructions' })).toBeInTheDocument();
  expect(fetchSkill).toHaveBeenCalledWith('sess-1', 'r-machine:opencode', 'review-pr', undefined, expect.any(AbortSignal));
  expect(fetchSkill).toHaveBeenCalledWith('sess-1', 'r-machine:opencode', 'review-pr', 'SKILL.md', expect.any(AbortSignal));
  expect(within(dialog).queryByRole('checkbox')).not.toBeInTheDocument();

  const tree = within(screen.getByTestId('explore-tree').shadowRoot as unknown as HTMLElement);
  await waitFor(() => expect(tree.getByRole('treeitem', { name: 'references' })).toBeInTheDocument());
  await user.click(tree.getByRole('treeitem', { name: 'references' }));
  await user.click(tree.getByRole('treeitem', { name: 'notes.md' }));
  expect(await within(dialog).findByText('Supporting notes')).toBeInTheDocument();
  expect(fetchSkill).toHaveBeenLastCalledWith('sess-1', 'r-machine:opencode', 'review-pr', 'references/notes.md', expect.any(AbortSignal));
  await user.keyboard('{Escape}');
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});

it('shows the definition while the tree is unavailable and retries each failure separately', async () => {
  const fetchSkill = vi.mocked(sessionSkillFiles).mockClear();
  let listAttempts = 0;
  let noteAttempts = 0;
  fetchSkill.mockImplementation(async (_id, _owner, _name, path) => {
    if (!path) {
      if (listAttempts++ === 0) throw new Error('Could not list files');
      return { list: { root: '', files: ['SKILL.md', 'notes.md'] } };
    }
    if (path === 'notes.md' && noteAttempts++ === 0) throw new Error('Could not read notes');
    return { file: { path, size: 10, content: path === 'SKILL.md' ? '# Review instructions' : 'Supporting notes' } };
  });
  const user = userEvent.setup();
  render(<MemoryRouter>
    <SkillMentions sessionId="sess-1" platform="opencode" commands={[{ name: 'review-pr', source: 'skill', hasSkillFiles: true }]}>
      <SkillMentionText text="@review-pr" />
    </SkillMentions>
  </MemoryRouter>);
  await user.click(screen.getByRole('button', { name: '@review-pr' }));
  const dialog = await screen.findByRole('dialog', { name: '@review-pr' });
  expect(await within(dialog).findByText('Could not list files')).toBeInTheDocument();
  expect(await within(dialog).findByRole('heading', { name: 'Review instructions' })).toBeInTheDocument();
  await user.click(within(dialog).getByRole('button', { name: 'Retry' }));
  const tree = within((await screen.findByTestId('explore-tree')).shadowRoot as unknown as HTMLElement);
  await user.click(await tree.findByRole('treeitem', { name: 'notes.md' }));
  expect(await within(dialog).findByText('Could not read notes')).toBeInTheDocument();
  await user.click(within(dialog).getByRole('button', { name: 'Retry' }));
  expect(await within(dialog).findByText('Supporting notes')).toBeInTheDocument();
});
