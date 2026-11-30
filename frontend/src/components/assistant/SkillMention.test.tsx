// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { sessionSkillFiles } from '../../lib/api.skillFiles';
import { SkillMentions, SkillMentionText } from './SkillMention';

vi.mock('../../lib/api.skillFiles', () => ({ sessionSkillFiles: vi.fn() }));
vi.mock('@pierre/diffs/react', () => ({
  File: ({ file }: { file: { contents: string } }) => <pre>{file.contents}</pre>,
}));

it('opens the skill on its session owner and browses its supporting files', async () => {
  const fetchSkill = vi.mocked(sessionSkillFiles);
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
  expect(fetchSkill).toHaveBeenNthCalledWith(1, 'sess-1', 'r-machine:opencode', 'review-pr', undefined, expect.any(AbortSignal));
  expect(fetchSkill).toHaveBeenNthCalledWith(2, 'sess-1', 'r-machine:opencode', 'review-pr', 'SKILL.md', expect.any(AbortSignal));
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
