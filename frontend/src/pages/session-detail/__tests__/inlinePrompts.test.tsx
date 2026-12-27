// @vitest-environment jsdom
import { act, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { renderSessionPage } from './harness';
import userEvent from '@testing-library/user-event';
import type { OceEvent } from '../../../lib/conversation/events';

beforeEach(() => {
  HTMLElement.prototype.scrollTo = vi.fn();
  HTMLElement.prototype.scrollIntoView = vi.fn();
});

describe('conversation prompts', () => {
  const prompt = (kind: 'permission' | 'question', id: string): OceEvent => ({ type: 'prompt.asked', prompt: {
    id, kind, sessionId: 'sess_1', askedAt: 1,
    ...(kind === 'permission'
      ? { permission: { permission: 'bash', patterns: ['pwd'] } }
      : { question: { questions: [{ header: 'Choice', question: 'Which approach?', options: [{ label: 'Small', description: 'Keep it small' }] }] } }),
  } });

  it.each([
    ['permission', 'Allow once'],
    ['question', 'Small'],
  ] as const)('places a %s prompt at the bottom of the conversation viewport', async (kind, label) => {
    const page = renderSessionPage({ sessionId: 'sess_1', realAssistantThread: true });
    await screen.findByRole('textbox');
    await waitFor(() => expect(page.sse()).toBeDefined());
    act(() => page.sse()!.emitOce(prompt(kind, `${kind}-1`)));
    const shown = await screen.findByRole(kind === 'question' ? 'radio' : 'button', { name: new RegExp(label, 'i') });
    const viewport = screen.getByTestId('conversation-viewport');
    expect(viewport).toContainElement(shown);
    expect(viewport.lastElementChild).toContainElement(shown);
    expect(screen.getByTestId('conversation-composer')).not.toContainElement(shown);
    expect(within(screen.getByTestId('conversation-composer')).getByRole('textbox')).toBeDisabled();
  });

  it('keeps entered answers on the current step when sending a question reply fails', async () => {
    const user = userEvent.setup();
    let fail!: (error: Error) => void;
    const respondQuestion = vi.fn(() => new Promise<void>((_, reject) => { fail = reject; }));
    const page = renderSessionPage({ sessionId: 'sess_1', realAssistantThread: true, storeOverrides: { respondQuestion } });
    await waitFor(() => expect(page.sse()).toBeDefined());
    const event = prompt('question', 'question-1');
    if (event.type !== 'prompt.asked' || !event.prompt.question) throw new Error('missing question fixture');
    event.prompt.question.questions.push({
      header: 'Details', question: 'What else?', options: [{ label: 'Nothing', description: 'No details' }], custom: true,
    });
    act(() => page.sse()!.emitOce(event));
    await user.click(await screen.findByRole('radio', { name: /Small/ }));
    const footer = within(screen.getByTestId('conversation-viewport'));
    await user.type(footer.getByPlaceholderText('Type your own answer'), 'Keep my answer');
    await user.click(footer.getByRole('button', { name: 'Submit' }));
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Submit' })).not.toBeInTheDocument());
    await act(async () => { fail(new Error('Reply failed')); });
    expect(await screen.findByDisplayValue('Keep my answer')).toBeVisible();
    respondQuestion.mockResolvedValueOnce(undefined);
    await user.click(screen.getByRole('button', { name: 'Submit' }));
    expect(respondQuestion).toHaveBeenCalledTimes(2);
    expect(respondQuestion).toHaveBeenLastCalledWith('sess_1', 'question-1', [['Small'], ['Keep my answer']]);
  });

  it('starts a replacement question at its first step while the previous reply is in flight', async () => {
    const user = userEvent.setup();
    let finishReply!: () => void;    const reply = new Promise<void>((resolve) => { finishReply = resolve; });
    const respondQuestion = vi.fn().mockReturnValueOnce(reply).mockResolvedValue(undefined);
    const page = renderSessionPage({ sessionId: 'sess_1', realAssistantThread: true, storeOverrides: { respondQuestion } });
    await waitFor(() => expect(page.sse()).toBeDefined());
    const first = prompt('question', 'question-1');
    if (first.type !== 'prompt.asked' || !first.prompt.question) throw new Error('missing question fixture');
    first.prompt.question.questions.push({
      header: 'Details', question: 'What else?', options: [{ label: 'Nothing', description: 'No details' }],
    });
    act(() => page.sse()!.emitOce(first));
    await user.click(await screen.findByRole('radio', { name: /Small/ }));
    await user.click(await screen.findByRole('radio', { name: /Nothing/ }));
    expect(respondQuestion).toHaveBeenCalledOnce();

    act(() => page.sse()!.emitOce(prompt('question', 'question-2')));
    expect(await screen.findByRole('radio', { name: /Small/ })).toBeVisible();
    await act(async () => { finishReply(); });
    await user.click(screen.getByRole('radio', { name: /Small/ }));
    expect(respondQuestion).toHaveBeenCalledTimes(2);
    expect(respondQuestion).toHaveBeenLastCalledWith('sess_1', 'question-2', [['Small']]);
  });
});
