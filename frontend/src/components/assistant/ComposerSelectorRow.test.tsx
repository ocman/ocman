// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { TargetSelector } from './ComposerSelectorRow';

describe('TargetSelector', () => {
  it('hides without a directory', () => {
    render(<TargetSelector worktreesSupported />);
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument();
  });

  it('offers existing worktrees while keeping a new worktree as the default', async () => {
    const onTargetChange = vi.fn();
    render(<TargetSelector directory="/a" worktreesSupported onTargetChange={onTargetChange}
      worktrees={[{ path: '/wt/feat', branch: 'feat' }, { path: '/wt/detached', branch: '' }]} />);
    expect(screen.getByRole('combobox')).toHaveTextContent('New worktree');
    await userEvent.click(screen.getByRole('combobox'));
    expect(screen.getByRole('option', { name: 'Worktree detached' })).toBeInTheDocument();
    await userEvent.type(screen.getByRole('textbox', { name: 'Search worktrees' }), 'feat');
    expect(screen.queryByRole('option', { name: 'Worktree detached' })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole('option', { name: 'Worktree feat' }));
    expect(onTargetChange).toHaveBeenCalledWith('dir:/wt/feat');
  });

});
