// @vitest-environment jsdom
import { describe, it, expect, beforeEach } from 'vitest';
import { useUiStore } from './uiStore';

describe('uiStore worktree-form slice', () => {
  beforeEach(() => {
    // Clear modal state between tests so they don't leak.
    useUiStore.setState({
      worktreeFormOpen: false,
      worktreeFormProject: undefined,
      worktreeFormBranch: undefined,
      paletteOpen: false,
    });
  });

  it('openWorktreeForm passes the parent session id through (#101)', () => {
    useUiStore.getState().openWorktreeForm({ projectDir: '/abs/path', parentSessionId: 'ses_1' });
    expect(useUiStore.getState().worktreeFormParentSessionId).toBe('ses_1');
  });

  it('closeWorktreeForm clears the parent session id (#101)', () => {
    useUiStore.getState().openWorktreeForm({ projectDir: '/abs', parentSessionId: 'ses_1' });
    useUiStore.getState().closeWorktreeForm();
    expect(useUiStore.getState().worktreeFormParentSessionId).toBeUndefined();
  });

});
