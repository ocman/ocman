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
});
