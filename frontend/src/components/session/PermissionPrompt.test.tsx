// @vitest-environment jsdom

import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { PermissionPrompt, type PendingPermission } from './PermissionPrompt';

const permission: PendingPermission = {
  permissionId: 'perm-1',
  permission: 'Write to /tmp/output.txt',
  patterns: [],
};

// The component suppresses affirmative actions for SETTLE_MS (350ms) after
// mount. Tests that exercise affirmative keys must wait out that window; the
// `key` helper below sleeps past it before dispatching.
const SETTLE_MS = 350;
const sleepPastSettle = () => new Promise((r) => setTimeout(r, SETTLE_MS + 20));

describe('PermissionPrompt', () => {
  it('shows the ACP tool title, target, and inputs in the permission prompt', () => {
    render(<PermissionPrompt permission={{
      ...permission,
      permission: 'acp_tool',
      patterns: ['opaque-call-id'],
      metadata: {
        acpOptions: [{ kind: 'allow_once', optionId: 'allow_once' }],
        acpToolCall: {
          title: 'Search project files',
          kind: 'search',
          locations: [{ path: '/repo/src', line: 12 }],
          rawInput: { query: 'sessionID' },
        },
      },
    }} onReply={vi.fn()} />);

    expect(screen.getByText('Search project files')).toBeVisible();
    expect(screen.getByTestId('permission-action')).toHaveTextContent('/repo/src:12');
    expect(screen.getByTestId('permission-action')).toHaveTextContent('sessionID');
    expect(screen.queryByText(/acpOptions|opaque-call-id/)).not.toBeInTheDocument();
  });

  it('explains when an ACP request contains no action details', () => {
    render(<PermissionPrompt permission={{
      ...permission,
      permission: 'acp_tool',
      metadata: { acpToolCall: { toolCallId: 'call-1' }, acpOptions: [] },
    }} onReply={vi.fn()} />);

    expect(screen.getByText('The agent did not provide action details.')).toBeVisible();
  });

  it('handles allow-once hotkey even when the dialog is not focused', async () => {
    const onReply = vi.fn();
    render(<PermissionPrompt permission={permission} onReply={onReply} />);

    screen.getByRole('dialog', { name: 'Permission required' });
    document.body.focus();
    await sleepPastSettle();
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'a', bubbles: true }));

    await waitFor(() => expect(onReply).toHaveBeenCalledWith('once'));
  });

  it('handles reject hotkey even when the dialog is not focused', async () => {
    const onReply = vi.fn();
    render(<PermissionPrompt permission={permission} onReply={onReply} />);

    screen.getByRole('dialog', { name: 'Permission required' });
    document.body.focus();
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'r', bubbles: true }));

    await waitFor(() => expect(onReply).toHaveBeenCalledWith('reject'));
  });

  it('does not submit the focused choice with Space', async () => {
    const onReply = vi.fn();
    const user = userEvent.setup();
    render(<PermissionPrompt permission={permission} onReply={onReply} />);

    screen.getByRole('button', { name: 'Allow once' }).focus();
    await user.keyboard('[Space]');

    expect(onReply).not.toHaveBeenCalled();
  });

  it('focuses Confirm after the always-allow hotkey and submits with Enter', async () => {
    const onReply = vi.fn();
    const user = userEvent.setup();
    render(<PermissionPrompt permission={permission} onReply={onReply} />);
    await sleepPastSettle();

    await user.keyboard('{Shift>}a{/Shift}');

    expect(screen.getByRole('button', { name: 'Confirm' })).toHaveFocus();
    expect(onReply).not.toHaveBeenCalled();
    await user.keyboard('{Enter}');
    expect(onReply).toHaveBeenCalledExactlyOnceWith('always');
  });

  describe('mount-time settle window', () => {
    beforeEach(() => { vi.useFakeTimers(); });
    afterEach(() => { vi.useRealTimers(); });

    it('explains the ACP request identifier in the always-allow confirmation', () => {
      render(<PermissionPrompt permission={{
        ...permission,
        permission: 'acp_tool',
        patterns: ['opaque-call-id'],
        metadata: { acpToolCall: { toolCallId: 'opaque-call-id' } },
      }} onReply={vi.fn()} />);

      act(() => { vi.advanceTimersByTime(SETTLE_MS + 1); });
      act(() => { screen.getByRole('button', { name: 'Allow always' }).click(); });

      expect(screen.getByText('For the remainder of this session, this approval matches the request identifier below.')).toBeVisible();
      expect(screen.getByText('- opaque-call-id')).toBeVisible();
    });

    function pressEnter() {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    }
    function pressKey(key: string) {
      window.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }));
    }

    it('ignores Enter fired immediately after mount (in-flight keystroke)', () => {
      const onReply = vi.fn();
      render(<PermissionPrompt permission={permission} onReply={onReply} />);
      document.body.focus();

      // Enter before the settle window elapses must not accept anything.
      pressEnter();
      expect(onReply).not.toHaveBeenCalled();
    });

    it('accepts Enter once the settle window has elapsed', () => {
      const onReply = vi.fn();
      render(<PermissionPrompt permission={permission} onReply={onReply} />);
      document.body.focus();

      act(() => { vi.advanceTimersByTime(SETTLE_MS + 1); });
      pressEnter();
      expect(onReply).toHaveBeenCalledWith('once');
    });

    it('ignores the affirmative allow-once hotkey during the settle window', () => {
      const onReply = vi.fn();
      render(<PermissionPrompt permission={permission} onReply={onReply} />);
      document.body.focus();

      pressKey('a');
      expect(onReply).not.toHaveBeenCalled();

      act(() => { vi.advanceTimersByTime(SETTLE_MS + 1); });
      pressKey('a');
      expect(onReply).toHaveBeenCalledWith('once');
    });

    it('always allows Reject during the settle window', () => {
      const onReply = vi.fn();
      render(<PermissionPrompt permission={permission} onReply={onReply} />);
      document.body.focus();

      // Reject (deny) is never gated — suppressing a deny is never harmful.
      pressKey('r');
      expect(onReply).toHaveBeenCalledWith('reject');
    });

    it('re-arms the settle window when a new permission is pushed in', () => {
      const onReply = vi.fn();
      const { rerender } = render(
        <PermissionPrompt permission={permission} onReply={onReply} />,
      );
      document.body.focus();
      act(() => { vi.advanceTimersByTime(SETTLE_MS + 1); });

      // New permission replaces the old one — settle window must re-arm.
      rerender(
        <PermissionPrompt
          permission={{ ...permission, permissionId: 'perm-2' }}
          onReply={onReply}
        />,
      );

      pressEnter();
      expect(onReply).not.toHaveBeenCalled();

      act(() => { vi.advanceTimersByTime(SETTLE_MS + 1); });
      pressEnter();
      expect(onReply).toHaveBeenCalledWith('once');
    });
  });

  it('shows the permission description alongside the action', () => {
    render(
      <PermissionPrompt
        permission={{ ...permission, metadata: { command: 'git status --short', description: 'Show working tree status' } }}
        onReply={vi.fn()}
      />,
    );

    expect(screen.getByTestId('permission-description')).toHaveTextContent('Show working tree status');
    expect(screen.getByTestId('permission-action')).toHaveTextContent('git status --short');
  });

  it('shows OpenCode always-allow patterns on confirmation', () => {
    vi.useFakeTimers();
    render(
      <PermissionPrompt
        permission={{
          ...permission,
          patterns: ['git commit --amend && git push --force-with-lease'],
          always: ['git commit *', 'git push *'],
        }}
        onReply={vi.fn()}
      />,
    );

    act(() => { vi.advanceTimersByTime(SETTLE_MS + 1); });
    act(() => { screen.getByRole('button', { name: 'Allow always' }).click(); });

    expect(screen.getByText('- git commit *')).toBeInTheDocument();
    expect(screen.getByText('- git push *')).toBeInTheDocument();
    expect(screen.queryByText('- git commit --amend && git push --force-with-lease')).not.toBeInTheDocument();
    vi.useRealTimers();
  });

  describe('auto-approve footer (server-driven)', () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    it('checking wins over countdown when both are set', () => {
      render(
        <PermissionPrompt
          permission={permission}
          onReply={vi.fn()}
          autoApproveCapable
          autoApproveEnabled
          autoApproveChecking
          judgeStartsAt={Date.now() + 5000}
        />,
      );

      expect(screen.queryByTestId('auto-approve-countdown')).not.toBeInTheDocument();
      expect(screen.getByText(/running/)).toBeInTheDocument();
    });

    it('action buttons are never disabled during countdown or checking', () => {
      const judgeStartsAt = Date.now() + 5000;
      render(
        <PermissionPrompt
          permission={permission}
          onReply={vi.fn()}
          autoApproveCapable
          autoApproveEnabled
          judgeStartsAt={judgeStartsAt}
        />,
      );

      const buttons = screen.getAllByRole('button', { name: /Allow|Reject/i });
      buttons.forEach((btn) => expect(btn).not.toBeDisabled());

      act(() => { vi.advanceTimersByTime(5100); });
      buttons.forEach((btn) => expect(btn).not.toBeDisabled());
    });

  });

  describe('judge verdict reasoning (flagged state)', () => {
    // When the AI judge returns "unsafe" the prompt stays for the user
    // and shows the one-line conclusion inline. The transient judge
    // session is deleted as soon as the verdict is parsed, so there is
    // no longer a magnifying-glass link to a full reasoning view —
    // judgeReasoning is the only artifact surfaced to the user.
    it('renders the one-line reasoning when judge flagged the permission', () => {
      render(
        <PermissionPrompt
          permission={permission}
          onReply={vi.fn()}
          autoApproveCapable
          autoApproveEnabled
          judgeReasoning="Touches files outside the working tree."
        />,
      );

      const reasoning = screen.getByTestId('judge-reasoning');
      expect(reasoning).toHaveTextContent('Touches files outside the working tree.');
      // The prompt shows the "unsafe" status alongside the reasoning.
      expect(screen.getByText(/Auto-approve on . unsafe/)).toBeInTheDocument();
    });

    it('does not render any "view judge session" button', () => {
      // Regression: the magnifying-glass link used to open the judge
      // session in a new tab. That session no longer exists by the
      // time the user sees the prompt, so the button has been removed.
      render(
        <PermissionPrompt
          permission={permission}
          onReply={vi.fn()}
          autoApproveCapable
          autoApproveEnabled
          judgeReasoning="Reasoning."
        />,
      );

      expect(screen.queryByRole('button', { name: /view.*reasoning/i })).not.toBeInTheDocument();
      expect(screen.queryByRole('button', { name: /view.*judge.*session/i })).not.toBeInTheDocument();
      expect(screen.queryByTestId('view-judge-session')).not.toBeInTheDocument();
    });

  });
});
