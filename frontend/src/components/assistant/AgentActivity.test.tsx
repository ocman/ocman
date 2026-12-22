// @vitest-environment jsdom

import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useEffect } from 'react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Message, Part, SessionStatus } from '../../lib/api';
import type { SessionCompaction } from '../../lib/api.types';
import { useUiStore } from '../../lib/uiStore';
import { usePendingSend } from '../../pages/session-detail/usePendingSend';
import { AssistantThread } from '../AssistantThread';
import { OcmanRuntimeProvider } from '../OcmanRuntimeProvider';

beforeEach(() => {
  vi.stubGlobal('speechSynthesis', { cancel: vi.fn() });
  vi.stubGlobal('SpeechSynthesisUtterance', class {});
});

afterEach(() => {
  useUiStore.setState({ collapseAgentActivity: false });
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const user: Message = { id: 'u', sessionId: 's', timeCreated: 1000, data: { role: 'user' } };
const step: Message = { id: 'step', sessionId: 's', timeCreated: 2000, data: { role: 'assistant', finish: 'tool-calls' } };
const reply: Message = { id: 'reply', sessionId: 's', timeCreated: 3000, data: { role: 'assistant', finish: 'stop', time: { created: 3000, completed: 5000 } } };
const part = (messageId: string, id: string, data: Part['data']): Part => ({ sessionId: 's', messageId, id, data });
const prompt = part('u', 'p', { type: 'text', text: 'Check the result' });

function conversation(messages: Message[], parts: Part[], status: SessionStatus, compactions?: SessionCompaction[]) {
  return <OcmanRuntimeProvider messages={messages} parts={parts} sessionId="s" sessionStatus={status} canSend={false} compactions={compactions}>
    <AssistantThread />
  </OcmanRuntimeProvider>;
}

it.each([false, true])('shows Plan mode switches as timeline dividers with activity collapse %s', (collapse) => {
  useUiStore.setState({ collapseAgentActivity: collapse });
  const enter = { ...user, id: 'enter', timeCreated: 500, data: { role: 'user', synthetic: true } };
  const leave = { ...user, id: 'leave', timeCreated: 3000 };
  const enterText = '<system-reminder>\nYou are in Plan mode. Discuss the plan with the user directly in the conversation.\n</system-reminder>';
  const leaveText = '<system-reminder>\nYou are NO LONGER in Plan mode. The previous Plan restrictions no longer apply.\n</system-reminder>';
  render(conversation([enter, user, step, leave], [
    part('enter', 'enter-text', { type: 'text', text: enterText }), prompt,
    part('leave', 'leave-text', { type: 'text', text: leaveText, synthetic: true }),
  ], 'done'));
  const entered = screen.getByRole('separator', { name: 'Entered Plan mode' });
  const left = screen.getByRole('separator', { name: 'Left Plan mode' });
  const userPrompt = screen.getByText('Check the result');
  expect(entered.compareDocumentPosition(userPrompt)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  expect(userPrompt.compareDocumentPosition(left)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  expect(screen.queryByText(/Discuss the plan|previous Plan restrictions/)).not.toBeInTheDocument();
});

it('preserves ordinary reminders and user-quoted Plan mode text', () => {
  const synthetic = { ...user, id: 'other', data: { role: 'user', synthetic: true } };
  const mixed = { ...user, id: 'mixed' };
  render(conversation([user, synthetic, mixed], [
    part('u', 'quoted', { type: 'text', text: '<system-reminder>You are in Plan mode.</system-reminder>' }),
    part('other', 'other-text', { type: 'text', text: '<system-reminder>Unrelated reminder.</system-reminder>' }),
    part('mixed', 'mixed-reminder', { type: 'text', text: '<system-reminder>You are in Plan mode.</system-reminder>', synthetic: true }),
    part('mixed', 'mixed-prompt', { type: 'text', text: 'Keep my prompt' }),
  ], 'done'));
  expect(screen.getAllByText(/You are in Plan mode/)).toHaveLength(2);
  expect(screen.getByText(/Unrelated reminder/)).toBeVisible();
  expect(screen.getByText(/Keep my prompt/)).toBeVisible();
});

it.each([false, true])('shows an aborted step as one interruption with activity collapse %s', (collapse) => {
  useUiStore.setState({ collapseAgentActivity: collapse });
  const aborted = { ...step, data: { role: 'assistant', finish: 'error', error: { name: 'aborted', data: { message: 'Step interrupted' } } } };
  render(conversation([user, aborted], [prompt], 'error'));
  expect(screen.getByText('Interrupted')).toBeVisible();
  expect(screen.queryByText(/Step interrupted|Session ended with an error/)).not.toBeInTheDocument();
});

function PendingConversation({ messages, parts, status }: { messages: Message[]; parts: Part[]; status: SessionStatus }) {
  const pending = usePendingSend('s');
  const { observeMessages } = pending;
  useEffect(() => observeMessages(messages, parts), [messages, parts, observeMessages]);
  return <>
    <button onClick={() => pending.begin('Check the result', undefined, { id: 'pending-local' })}>Send</button>
    <OcmanRuntimeProvider messages={messages} parts={parts} sessionId="s" sessionStatus={status} canSend={false} pendingSend={pending.pending}>
      <AssistantThread activityPromptAliases={pending.acknowledgedIds} />
    </OcmanRuntimeProvider>
  </>;
}

it('opens before work arrives and stays open as output arrives and completes', () => {
  vi.useFakeTimers();
  vi.setSystemTime(1000);
  useUiStore.setState({ collapseAgentActivity: true });
  const { rerender } = render(<PendingConversation messages={[]} parts={[]} status="done" />);
  screen.getByTestId('conversation-viewport').scrollTo = vi.fn();
  fireEvent.click(screen.getByRole('button', { name: 'Send' }));
  const timer = screen.getByText('Working… < 1s');
  expect(timer.closest('details')).not.toBeNull();
  expect(timer.closest('summary')?.querySelector('.bi-chevron-right')).toBeVisible();
  expect(screen.queryByText('Waiting for output…')).not.toBeVisible();
  fireEvent.click(timer);
  expect(screen.getByText('Waiting for output…')).toBeVisible();
  act(() => vi.advanceTimersByTime(2000));
  expect(timer).toHaveTextContent('Working… 2s');
  rerender(<PendingConversation messages={[user]} parts={[prompt]} status="busy" />);
  expect(screen.getByText('Working… 2s')).toBe(timer);
  rerender(<PendingConversation messages={[user, step]} parts={[prompt, part('step', 'progress', { type: 'text', synthetic: true, text: 'Checking files' })]} status="busy" />);
  expect(screen.getByText('Checking files')).toBeVisible();
  expect(screen.queryByText('Waiting for output…')).not.toBeInTheDocument();
  expect(screen.getAllByText(/Working…/)).toHaveLength(1);
  rerender(<PendingConversation messages={[user, step, reply]} parts={[prompt, part('step', 'progress', { type: 'text', synthetic: true, text: 'Checking files' })]} status="done" />);
  act(() => vi.advanceTimersByTime(10000));
  expect(timer).toHaveTextContent('Worked for 4s');
  expect(screen.getByText('Checking files')).toBeVisible();
});

it.each([false, true])('collapses only the compaction summary with agent activity collapse %s', async (collapse) => {
  useUiStore.setState({ collapseAgentActivity: collapse });
  const compaction: Message = { ...step, data: { role: 'assistant', agent: 'compaction' } };
  const { rerender } = render(conversation([user, compaction], [prompt], 'busy'));
  screen.getByTestId('conversation-viewport').scrollTo = vi.fn();
  const marker = screen.getByRole('region', { name: 'Context compaction' });
  expect(marker).toBeVisible();
  expect(screen.queryByText('Compaction summary')).not.toBeInTheDocument();

  rerender(conversation([user, compaction, reply], [prompt,
    part('step', 'summary', { type: 'text', text: 'Earlier work summarized' }),
    part('reply', 'answer', { type: 'text', text: 'Here is the next reply.' }),
  ], 'done'));
  expect(screen.getByRole('region', { name: 'Context compaction' })).toBe(marker);
  const disclosure = screen.getByText('Compaction summary');
  expect(marker).toContainElement(disclosure);
  const answer = screen.getByText('Here is the next reply.');
  expect(screen.queryByText('Earlier work summarized')).not.toBeInTheDocument();
  expect(answer).toBeVisible();
  expect(disclosure.compareDocumentPosition(answer)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  fireEvent.click(disclosure);
  expect(await screen.findByText('Earlier work summarized')).toBeVisible();
  fireEvent.click(disclosure);
  await waitFor(() => expect(screen.queryByText('Earlier work summarized')).not.toBeInTheDocument());
  expect(answer).toBeVisible();
});

it.each([false, true])('shows compaction failure diagnostics with agent activity collapse %s', (collapse) => {
  useUiStore.setState({ collapseAgentActivity: collapse });
  const failed: Message = { ...step, data: { role: 'assistant', agent: 'compaction', finish: 'error',
    error: { name: 'CompactionError', data: { message: 'Could not compact context' } } } };
  render(conversation([user, failed], [prompt], 'error'));
  expect(screen.getByText('Session ended with an error')).toBeVisible();
  expect(screen.getByText(/Could not compact context/)).toBeVisible();
});

it('prints a collapsed compaction summary and closes it again afterward', () => {
  const compaction: Message = { ...step, data: { role: 'assistant', summary: true } };
  render(conversation([user, compaction, reply], [prompt,
    part('step', 'summary', { type: 'text', text: 'Retained context' }),
  ], 'done'));
  expect(screen.queryByText('Retained context')).not.toBeInTheDocument();
  act(() => window.dispatchEvent(new Event('beforeprint')));
  expect(screen.getByText('Retained context')).toBeVisible();
  act(() => window.dispatchEvent(new Event('afterprint')));
  expect(screen.queryByText('Retained context')).not.toBeInTheDocument();
});

it('prints Mermaid source from a closed compaction before the diagram can render', () => {
  vi.useFakeTimers();
  const compaction: Message = { ...step, data: { role: 'assistant', summary: true } };
  const diagram = 'flowchart LR\n  Before --> After';
  render(conversation([user, compaction, reply], [prompt,
    part('step', 'summary', { type: 'text', text: `\`\`\`mermaid\n${diagram}\n\`\`\`` }),
  ], 'done'));
  expect(screen.queryByText(/Before --> After/)).not.toBeInTheDocument();
  act(() => window.dispatchEvent(new Event('beforeprint')));
  expect(screen.getByText(/Before --> After/)).toBeVisible();
  act(() => window.dispatchEvent(new Event('afterprint')));
  expect(screen.queryByText(/Before --> After/)).not.toBeInTheDocument();
});

it('keeps a timeline compaction failure visible and its retained summary collapsed', async () => {
  const entry: SessionCompaction = { id: 'compact', at: 2000, status: 'in_progress' };
  const { rerender } = render(conversation([user], [prompt], 'busy', [entry]));
  screen.getByTestId('conversation-viewport').scrollTo = vi.fn();
  expect(screen.getByText('In progress')).toBeVisible();
  expect(screen.queryByText('Compaction summary')).not.toBeInTheDocument();
  rerender(conversation([user], [prompt], 'error', [{ ...entry, status: 'failed', error: 'Compaction timed out',
    summary: [{ type: 'text', text: 'Partial context' }, { type: 'resource' }],
  }]));
  expect(screen.getByText('Failed')).toBeVisible();
  expect(screen.getByText('Compaction timed out')).toBeVisible();
  expect(screen.getByRole('region', { name: 'Context compaction' })).toContainElement(screen.getByText('Compaction timed out'));
  expect(screen.queryByText('Partial context')).not.toBeInTheDocument();
  fireEvent.click(screen.getByText('Compaction summary'));
  expect(await screen.findByText('Partial context')).toBeVisible();
});

it('keeps both completed replies inline and groups the background shell with its follow-up', () => {
  useUiStore.setState({ collapseAgentActivity: true });
  const wake: Message = { id: 'wake', sessionId: 's', timeCreated: 7000, data: { role: 'user', synthetic: true } };
  const followup: Message = { ...reply, id: 'followup', timeCreated: 9000, data: { ...reply.data, time: { created: 9000, completed: 11000 } } };
  render(conversation([user, step, reply, wake, followup], [prompt,
    part('step', 'progress', { type: 'text', synthetic: true, text: 'Preparing pull request' }),
    part('reply', 'initial', { type: 'text', text: 'Opened the pull request.' }),
    part('wake', 'shell', { type: 'text', synthetic: true, text: '<shell id="checks" state="completed" command="run test suite">\nTests passed\n</shell>' }),
    part('followup', 'final', { type: 'text', text: 'Tests passed.' }),
  ], 'done'));
  const first = screen.getByText('Opened the pull request.');
  const shell = screen.getByText(/run test suite/);
  const followupWork = shell.closest('details');
  expect(first).toBeVisible();
  expect(screen.getByText('Tests passed.')).toBeVisible();
  expect(screen.getAllByRole('button', { name: 'Read aloud' })).toHaveLength(2);
  expect(followupWork).toHaveTextContent('Worked for 4s');
  expect(shell).not.toBeVisible();
  expect(first.compareDocumentPosition(followupWork!)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  fireEvent.click(followupWork!.querySelector('summary')!);
  expect(shell).toBeVisible();
});

it('shows a finish-only error without opening the work details', () => {
  useUiStore.setState({ collapseAgentActivity: true });
  const failed: Message = { ...reply, data: { ...reply.data, finish: 'error' } };
  render(conversation([user, failed], [prompt, part('reply', 'progress', { type: 'text', synthetic: true, text: 'Checking files' })], 'error'));
  expect(screen.getByText('Session ended with an error')).toBeVisible();
  expect(screen.getByText('Checking files')).not.toBeVisible();
});

it('keeps only formatted final prose outside the work, and leaves it available to read aloud', () => {
  useUiStore.setState({ collapseAgentActivity: true });
  const { rerender } = render(conversation([user, step, reply], [
    prompt,
    part('step', 'progress', { type: 'text', synthetic: true, text: 'Checking files' }),
    part('step', 'tool', { type: 'tool', tool: 'read', state: { status: 'completed', input: { filePath: 'README.md' } } }),
    part('reply', 'thought', { type: 'reasoning', text: 'Consider the timing' }),
    part('reply', 'answer', { type: 'text', text: '**All done.**' }),
  ], 'done'));
  const summary = screen.getByText('Worked for 4s');
  const details = summary.closest('details');
  expect(details).not.toHaveAttribute('open');
  expect(details).toContainElement(screen.getByText('Checking files'));
  expect(screen.getByText('Checking files')).not.toBeVisible();
  expect(details).toHaveTextContent('README.md');
  expect(details).toHaveTextContent('Consider the timing');
  expect(details).not.toContainElement(screen.getByText('All done.'));
  expect(screen.getByText('All done.').tagName).toBe('STRONG');
  expect(screen.getByRole('button', { name: 'Read aloud' })).toBeVisible();
  fireEvent.click(summary);
  expect(details).toHaveAttribute('open');

  const failed: Message = { ...reply, data: { ...reply.data, finish: 'error', error: { name: 'ProviderError', data: { message: 'Request failed' } } } };
  rerender(conversation([user, failed], [prompt], 'error'));
  expect(screen.getByText(/Request failed/)).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Read aloud' })).not.toBeInTheDocument();
});

it('keeps questions inline while hiding other activity from the same message', () => {
  useUiStore.setState({ collapseAgentActivity: true });
  render(conversation([user, step], [prompt,
    part('step', 'progress', { type: 'text', synthetic: true, text: 'Checking files' }),
    part('step', 'question', { type: 'tool', tool: 'question', state: { status: 'running', input: {
      questions: [{ header: 'Tests', question: 'Which tests?', options: [{ label: 'Unit', description: 'Run unit tests' }] }],
    } } }),
  ], 'waiting'));
  expect(screen.getByText('Asked 1 question')).toBeVisible();
  expect(screen.getByText('Checking files')).not.toBeVisible();
});

it('stops the work timer at a question and starts a separate disclosure after the answer', () => {
  vi.useFakeTimers();
  vi.setSystemTime(6000);
  useUiStore.setState({ collapseAgentActivity: true });
  const question = { ...step, id: 'question', timeCreated: 3000 };
  const later = { ...step, id: 'later', timeCreated: 11000 };
  const earlier = part('step', 'before', { type: 'text', synthetic: true, text: 'Before the question' });
  const after = part('later', 'after', { type: 'text', synthetic: true, text: 'After the question' });
  const asks = (answered: boolean) => part('question', 'ask', { type: 'tool', tool: 'question', time: { start: 4000 }, state: {
    status: answered ? 'completed' : 'running', time: { start: 4000, ...(answered ? { end: 10000 } : {}) },
    input: { questions: [{ header: 'Tests', question: 'Which tests?', options: [{ label: 'Unit', description: 'Run unit tests' }] }] },
  } });
  const { rerender } = render(conversation([user, step, question], [prompt, earlier, asks(false)], 'busy'));
  screen.getByTestId('conversation-viewport').scrollTo = vi.fn();
  const frozen = screen.getByText('Worked for 3s');
  expect(screen.queryByText(/Working…/)).not.toBeInTheDocument();
  act(() => vi.advanceTimersByTime(6000));
  expect(frozen).toHaveTextContent('Worked for 3s');
  rerender(conversation([user, step, question, later], [prompt, earlier, asks(true), after], 'busy'));
  const resumed = screen.getByText('Working… 2s');
  const firstDetails = frozen.closest('details');
  const secondDetails = resumed.closest('details');
  const asked = screen.getByText('Asked 1 question');
  expect(frozen.compareDocumentPosition(asked)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  expect(asked.compareDocumentPosition(resumed)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  fireEvent.click(resumed);
  expect(secondDetails).toContainElement(screen.getByText('After the question'));
  expect(firstDetails).not.toContainElement(screen.getByText('After the question'));
  expect(screen.getByText('Before the question')).not.toBeVisible();
});

it('reveals collapsed work when jumping to a tool call', () => {
  useUiStore.setState({ collapseAgentActivity: true });
  const messages = [user, step, reply];
  const parts = [prompt, part('reply', 'tool', { type: 'tool', tool: 'read', state: { status: 'completed', input: { filePath: 'README.md' } } }),
    part('reply', 'answer', { type: 'text', text: 'All done.' })];
  const view = (jump: boolean) => <OcmanRuntimeProvider messages={messages} parts={parts} sessionId="s" sessionStatus="done" canSend={false}>
    <AssistantThread scrollToToolCall={jump ? { messageId: 'reply', toolCallId: 'tool', tick: 1 } : null} />
  </OcmanRuntimeProvider>;
  const { rerender } = render(view(false));
  const work = screen.getByText('Read README.md');
  expect(work).not.toBeVisible();
  const viewport = screen.getByTestId('conversation-viewport');
  viewport.scrollTo = vi.fn();
  rerender(view(true));
  expect(work).toBeVisible();
});
