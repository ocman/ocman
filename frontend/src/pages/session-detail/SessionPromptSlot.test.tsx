// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { SessionPromptSlot } from './SessionComposerSlot';
import type { PendingQuestion } from '../../components/session/QuestionPrompt';

describe('SessionPromptSlot', () => {
  it('preserves multi-step question draft state when hidden during an in-flight reply that fails', async () => {
    const user = userEvent.setup();
    const question: PendingQuestion = {
      requestId: 'q-multi',
      questions: [
        { question: 'Step 1?', header: 'One', options: [{ label: 'Alpha', description: 'first' }] },
        { question: 'Step 2?', header: 'Two', options: [{ label: 'Beta', description: 'second' }] },
      ],
    } as unknown as PendingQuestion;

    const baseProps = {
      permission: null,
      question: {
        question,
        onReply: vi.fn(),
        onReject: vi.fn(),
        disabled: false,
        error: null as string | null,
      },
    };

    const { rerender } = render(<SessionPromptSlot {...baseProps} questionHidden={false} />);
    await user.click(screen.getByText('Alpha'));
    expect(screen.getByText('Step 2?')).toBeVisible();

    // Hide optimistically while POST is in flight, then reveal again on failure.
    rerender(<SessionPromptSlot {...baseProps} questionHidden={true} />);
    expect(screen.getByText('Step 2?')).not.toBeVisible();

    rerender(
      <SessionPromptSlot
        {...baseProps}
        question={{ ...baseProps.question, error: 'Submit failed' }}
        questionHidden={false}
      />,
    );
    expect(screen.getByText('Step 2?')).toBeVisible();
    expect(screen.getByText('Submit failed')).toBeVisible();
  });

  it('does not let a hidden question consume Escape when a permission prompt is visible', async () => {
    const user = userEvent.setup();
    const onRejectQuestion = vi.fn();
    const onReplyPermission = vi.fn();
    const question: PendingQuestion = {
      requestId: 'q-covered',
      questions: [{ question: 'Pick?', header: 'One', options: [{ label: 'Alpha', description: 'first' }] }],
    } as unknown as PendingQuestion;

    const questionProps = {
      question,
      onReply: vi.fn(),
      onReject: onRejectQuestion,
      disabled: false,
      error: null,
    };

    // Mount the question first so its window keydown listener would precede
    // the permission listener if it remained registered while hidden.
    const { rerender } = render(
      <SessionPromptSlot permission={null} question={questionProps} questionHidden={false} />,
    );

    rerender(
      <SessionPromptSlot
        permission={{
          permission: { permissionId: 'p1', permission: 'bash', patterns: ['ls'], askedAt: 0 },
          onReply: onReplyPermission,
          disabled: false,
          error: null,
          autoApproveCapable: false,
          autoApproveEnabled: false,
          autoApproveChecking: false,
          judgeStartsAt: null,
          judgeReasoning: '',
          onEnableAutoApprove: vi.fn(),
        }}
        question={questionProps}
        questionHidden={false}
      />,
    );

    await user.keyboard('{Escape}');
    expect(onRejectQuestion).not.toHaveBeenCalled();
    expect(onReplyPermission).toHaveBeenCalledWith('reject');
  });
});
