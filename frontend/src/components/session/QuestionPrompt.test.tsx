// @vitest-environment jsdom

import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { QuestionPrompt, type PendingQuestion } from './QuestionPrompt';

const question: PendingQuestion = {
  requestId: 'q-1',
  sessionID: 'sess-1',
  questions: [
    {
      question: 'Which approach?',
      header: 'Step 1',
      options: [
        { label: 'Option A', description: 'First choice' },
        { label: 'Option B', description: 'Second choice' },
      ],
      multiple: false,
      custom: true,
    },
  ],
};

describe('QuestionPrompt', () => {
  beforeEach(() => sessionStorage.clear());

  it('handles number-key selection even when the dialog is not focused', async () => {
    const onReply = vi.fn();
    const onReject = vi.fn();
    render(<QuestionPrompt question={question} onReply={onReply} onReject={onReject} />);

    screen.getByRole('dialog', { name: 'Pending question' });
    document.body.focus();
    window.dispatchEvent(new KeyboardEvent('keydown', { key: '1', bubbles: true }));

    await waitFor(() => expect(onReply).toHaveBeenCalledWith([['Option A']]));
    expect(onReject).not.toHaveBeenCalled();
  });

  it('handles Escape dismissal even when the dialog is not focused', async () => {
    const onReply = vi.fn();
    const onReject = vi.fn();
    render(<QuestionPrompt question={question} onReply={onReply} onReject={onReject} />);

    screen.getByRole('dialog', { name: 'Pending question' });
    document.body.focus();
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));

    await waitFor(() => expect(onReject).toHaveBeenCalledTimes(1));
    expect(onReply).not.toHaveBeenCalled();
  });

  it('does not submit the focused choice with Space', async () => {
    const user = userEvent.setup();
    const onReply = vi.fn();
    render(<QuestionPrompt question={question} onReply={onReply} onReject={vi.fn()} />);

    screen.getByRole('radio', { name: /Option A/ }).focus();
    await user.keyboard('[Space]');

    expect(onReply).not.toHaveBeenCalled();
  });

  describe('free-text answers', () => {
    const withCustom = (custom: boolean | undefined): PendingQuestion => ({
      ...question,
      questions: [{ ...question.questions[0], custom }],
    });

    it('hides the free-text input when custom answers are disallowed', () => {
      render(<QuestionPrompt question={withCustom(false)} onReply={vi.fn()} onReject={vi.fn()} />);

      expect(screen.queryByPlaceholderText('Type your own answer')).toBeNull();
    });

    it('shows the free-text input when custom is omitted', () => {
      render(<QuestionPrompt question={withCustom(undefined)} onReply={vi.fn()} onReject={vi.fn()} />);

      screen.getByPlaceholderText('Type your own answer');
    });

    it('keeps arrow navigation within the options when custom answers are disallowed', async () => {
      const user = userEvent.setup();
      render(<QuestionPrompt question={withCustom(false)} onReply={vi.fn()} onReject={vi.fn()} />);

      await user.keyboard('{ArrowDown}{ArrowDown}');

      expect(screen.getByRole('radio', { name: /Option A/ }).className).toContain('oc-question-opt-focused');
    });
  });

  describe('multiple-choice questions', () => {
    const multiQuestion: PendingQuestion = {
      requestId: 'q-multi',
      sessionID: 'sess-1',
      questions: [
        {
          question: 'Pick languages',
          header: 'Step 1',
          options: [
            { label: 'Go', description: '' },
            { label: 'TypeScript', description: '' },
            { label: 'Rust', description: '' },
          ],
          multiple: true,
        },
      ],
    };

    it('lets the user select multiple options without auto-submitting', async () => {
      const user = userEvent.setup();
      const onReply = vi.fn();
      render(<QuestionPrompt question={multiQuestion} onReply={onReply} onReject={vi.fn()} />);

      await user.click(screen.getByRole('checkbox', { name: /Go/ }));
      await user.click(screen.getByRole('checkbox', { name: /Rust/ }));

      // Clicking options must NOT submit on its own.
      expect(onReply).not.toHaveBeenCalled();

      const go = screen.getByRole('checkbox', { name: /Go/ });
      const rust = screen.getByRole('checkbox', { name: /Rust/ });
      expect(go.getAttribute('aria-checked')).toBe('true');
      expect(rust.getAttribute('aria-checked')).toBe('true');

      await user.click(screen.getByRole('button', { name: 'Submit' }));
      expect(onReply).toHaveBeenCalledWith([['Go', 'Rust']]);
    });

    it('toggles an option off when clicked twice', async () => {
      const user = userEvent.setup();
      render(<QuestionPrompt question={multiQuestion} onReply={vi.fn()} onReject={vi.fn()} />);

      const ts = screen.getByRole('checkbox', { name: /TypeScript/ });
      await user.click(ts);
      expect(screen.getByRole('checkbox', { name: /TypeScript/ }).getAttribute('aria-checked')).toBe('true');
      await user.click(screen.getByRole('checkbox', { name: /TypeScript/ }));
      expect(screen.getByRole('checkbox', { name: /TypeScript/ }).getAttribute('aria-checked')).toBe('false');
    });

  });

  describe('optional questions', () => {
    const twoStep = (optional: boolean | undefined): PendingQuestion => ({
      ...question,
      questions: [
        { ...question.questions[0], optional },
        { ...question.questions[0], question: 'Second?' },
      ],
    });

    it('records an empty answer when an optional question is skipped', async () => {
      const user = userEvent.setup();
      const onReply = vi.fn();
      render(<QuestionPrompt question={twoStep(true)} onReply={onReply} onReject={vi.fn()} />);

      await user.click(screen.getByRole('button', { name: 'Skip' }));
      screen.getByText('Second?');
      expect(screen.queryByRole('button', { name: 'Skip' })).toBeNull();
      await user.click(screen.getByRole('radio', { name: /Option B/ }));

      expect(onReply).toHaveBeenCalledWith([[], ['Option B']]);
    });

    it('submits a skipped optional last question', async () => {
      const user = userEvent.setup();
      const onReply = vi.fn();
      const single: PendingQuestion = { ...question, questions: [{ ...question.questions[0], optional: true }] };
      render(<QuestionPrompt question={single} onReply={onReply} onReject={vi.fn()} />);

      await user.click(screen.getByRole('button', { name: 'Skip' }));

      expect(onReply).toHaveBeenCalledWith([[]]);
    });

    it('clears an earlier pick when skipping', async () => {
      const user = userEvent.setup();
      const onReply = vi.fn();
      render(<QuestionPrompt question={twoStep(true)} onReply={onReply} onReject={vi.fn()} />);

      await user.click(screen.getByRole('radio', { name: /Option A/ }));
      await user.click(screen.getByRole('button', { name: 'Back' }));
      await user.click(screen.getByRole('button', { name: 'Skip' }));
      await user.click(screen.getByRole('radio', { name: /Option B/ }));

      expect(onReply).toHaveBeenCalledWith([[], ['Option B']]);
    });

    it('keeps required questions blocking without a Skip action', async () => {
      const user = userEvent.setup();
      const onReply = vi.fn();
      render(<QuestionPrompt question={twoStep(undefined)} onReply={onReply} onReject={vi.fn()} />);

      expect(screen.queryByRole('button', { name: 'Skip' })).toBeNull();
      expect(screen.getByRole('button', { name: 'Next' })).toHaveProperty('disabled', true);
      await user.keyboard('n');
      screen.getByText('Which approach?');
      expect(onReply).not.toHaveBeenCalled();
    });

    it('skips with the s key', async () => {
      const user = userEvent.setup();
      const onReply = vi.fn();
      render(<QuestionPrompt question={twoStep(true)} onReply={onReply} onReject={vi.fn()} />);

      await user.keyboard('s');
      screen.getByText('Second?');
      await user.keyboard('s');
      expect(onReply).not.toHaveBeenCalled();
      await user.keyboard('2');

      expect(onReply).toHaveBeenCalledWith([[], ['Option B']]);
    });

    it.each(['{Control>}s{/Control}', '{Meta>}s{/Meta}', '{Alt>}s{/Alt}'])('ignores modified S (%s)', async (keys) => {
      const user = userEvent.setup();
      const onReply = vi.fn();
      render(<QuestionPrompt question={{ ...twoStep(true), questions: [twoStep(true).questions[0]] }} onReply={onReply} onReject={vi.fn()} />);

      await user.keyboard(keys);
      expect(onReply).not.toHaveBeenCalled();
      expect(screen.getByRole('button', { name: 'Submit' })).toHaveProperty('disabled', true);
    });
  });

  describe('leaving and returning to the session', () => {
    const options = [{ label: 'Option A', description: '' }, { label: 'Option B', description: '' }];
    const steps: PendingQuestion = {
      requestId: 'q-draft',
      sessionID: 'sess-1',
      questions: [
        { question: 'First?', header: '1', options },
        { question: 'Second?', header: '2', options, multiple: true },
        { question: 'Third?', header: '3', options, optional: true },
        { question: 'Fourth?', header: '4', options },
      ],
    };

    it('restores the current step and every kind of answer', async () => {
      const user = userEvent.setup();
      const onReply = vi.fn();
      const first = render(<QuestionPrompt question={steps} onReply={onReply} onReject={vi.fn()} />);
      await user.click(screen.getByRole('radio', { name: /Option B/ }));
      await user.click(screen.getByRole('checkbox', { name: /Option A/ }));
      await user.click(screen.getByRole('checkbox', { name: /Option B/ }));
      await user.click(screen.getByRole('button', { name: 'Next' }));
      await user.click(screen.getByRole('button', { name: 'Skip' }));
      await user.type(screen.getByPlaceholderText('Type your own answer'), 'my own');
      first.unmount();

      render(<QuestionPrompt question={structuredClone(steps)} onReply={onReply} onReject={vi.fn()} />);
      screen.getByText('Fourth?');
      expect(screen.getByPlaceholderText('Type your own answer')).toHaveProperty('value', 'my own');
      await user.click(screen.getByRole('button', { name: 'Submit' }));

      expect(onReply).toHaveBeenCalledWith([['Option B'], ['Option A', 'Option B'], [], ['my own']]);
    });

    it.each([
      ['another request', { ...steps, requestId: 'q-other' }],
      ['a reused request id with other questions', { ...steps, questions: [{ ...steps.questions[0], question: 'Changed?' }, ...steps.questions.slice(1)] }],
    ])('starts empty for %s', async (_, next) => {
      const user = userEvent.setup();
      const first = render(<QuestionPrompt question={steps} onReply={vi.fn()} onReject={vi.fn()} />);
      await user.click(screen.getByRole('radio', { name: /Option B/ }));
      first.unmount();

      render(<QuestionPrompt question={next} onReply={vi.fn()} onReject={vi.fn()} />);
      screen.getByText('1 / 4');
      expect(screen.getByRole('radio', { name: /Option B/ }).getAttribute('aria-checked')).toBe('false');
    });
  });
});
