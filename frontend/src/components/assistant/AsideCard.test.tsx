// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { AsidesContext, type Aside, type AsideExchange, type AsidesContextValue } from '../../lib/asides';
import { AsideCard } from './AsideCard';

const exchange = (id: number, patch: Partial<AsideExchange> = {}): AsideExchange =>
  ({ id, question: `question ${id}`, answer: `answer ${id}`, status: 'answered', askedAt: 1, finishedAt: 2, ...patch });
const operate = vi.fn<AsidesContextValue['operate']>();

HTMLElement.prototype.scrollIntoView = vi.fn();

function show(exchanges: AsideExchange[], patch: Partial<Aside> = {}, value: Partial<AsidesContextValue> = {}) {
  operate.mockReset().mockResolvedValue(1);
  const aside: Aside = { number: 1, askedAt: 1, exchanges, ...patch };
  const ui = (next: Aside) => <AsidesContext.Provider value={{ byNumber: new Map([[1, next]]), canAsk: true, scope: crypto.randomUUID(), operate, ...value }}><AsideCard number={1} /></AsidesContext.Provider>;
  const view = render(ui(aside));
  return { ...view, update: (next: Partial<Aside>) => view.rerender(ui({ ...aside, ...next })) };
}

it('says in words that the main agent cannot see it', () => {
  show([exchange(1)]);
  expect(screen.getByRole('region', { name: 'btw-1, side question' })).toHaveTextContent('Not seen by the main agent');
  expect(screen.getByRole('status')).toHaveTextContent(/^Answered/);
  expect(screen.getByText('answer 1')).toBeVisible();
});

it('offers only Stop while answering', () => {
  show([exchange(1, { status: 'answering', answer: undefined })]);
  expect(screen.getByRole('status')).toHaveTextContent('Answering…');
  expect(screen.queryByRole('button', { name: /Reply|Dismiss|Retry/ })).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Stop btw-1' }));
  expect(operate).toHaveBeenCalledWith(1, 'stop', undefined);
});

it('explains a failure and can retry it', async () => {
  show([exchange(1, { status: 'failed', answer: undefined, error: 'Ocman restarted before this was answered.' })]);
  expect(screen.getByRole('status')).toHaveTextContent('Failed');
  expect(screen.getByText('Ocman restarted before this was answered.')).toBeVisible();
  operate.mockRejectedValueOnce(new Error('Too many side questions are running.'));
  fireEvent.click(screen.getByRole('button', { name: 'Retry btw-1' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('Too many side questions are running.');
});

it('keeps Escape during text composition from interrupting the main agent', () => {
  show([exchange(1)], {}, { scope: 'compose-test' });
  const abort = vi.fn();
  window.addEventListener('keydown', abort);
  fireEvent.click(screen.getByRole('button', { name: 'Reply to btw-1' }));
  fireEvent.keyDown(screen.getByRole('textbox'), { key: 'Escape', isComposing: true });
  window.removeEventListener('keydown', abort);
  expect(abort).not.toHaveBeenCalled();
  expect(screen.getByRole('textbox', { name: 'Reply to btw-1' })).toBeVisible();
});

it('says when the oldest replies were left out', () => {
  show([exchange(4)]);
  expect(screen.getByText('3 earlier exchanges are not shown.')).toBeVisible();
});

it('replies inline, keeps an unsent draft after Escape and leaves Escape to nobody else', async () => {
  show([exchange(1)], {}, { scope: 'draft-test' });
  const abort = vi.fn((event: KeyboardEvent) => event.defaultPrevented);
  window.addEventListener('keydown', abort);
  fireEvent.click(screen.getByRole('button', { name: 'Reply to btw-1' }));
  let input = screen.getByRole('textbox', { name: 'Reply to btw-1' });
  expect(input).toHaveFocus();
  fireEvent.change(input, { target: { value: 'and mobile?' } });
  fireEvent.keyDown(input, { key: 'Escape' });
  window.removeEventListener('keydown', abort);
  expect(abort.mock.results.every((result) => result.value === true)).toBe(true);
  expect(screen.queryByRole('textbox')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Reply to btw-1' }));
  input = screen.getByRole('textbox', { name: 'Reply to btw-1' });
  expect(input).toHaveValue('and mobile?');
  fireEvent.keyDown(input, { key: 'Enter', shiftKey: true });
  expect(operate).not.toHaveBeenCalled();
  operate.mockRejectedValueOnce(new Error('offline'));
  fireEvent.keyDown(input, { key: 'Enter' });
  expect(await screen.findByRole('alert')).toHaveTextContent('offline');
  expect(input).toHaveValue('and mobile?');
  fireEvent.click(screen.getByRole('button', { name: 'Send to btw-1' }));
  await waitFor(() => expect(screen.queryByRole('textbox')).toBeNull());
  expect(operate).toHaveBeenLastCalledWith(1, 'reply', 'and mobile?');
  fireEvent.click(screen.getByRole('button', { name: 'Reply to btw-1' }));
  expect(screen.getByRole('textbox')).toHaveValue('');
});

it('folds older exchanges and collapses to its first question', () => {
  show([1, 2, 3, 4].map((id) => exchange(id)));
  expect(screen.queryByText('question 2')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Show 4 earlier messages' }));
  expect(screen.getByText('question 1')).toBeVisible();
  const toggle = screen.getByRole('button', { name: 'Collapse btw-1' });
  expect(toggle).toHaveAttribute('aria-expanded', 'true');
  fireEvent.click(toggle);
  expect(screen.getByRole('button', { name: 'Expand btw-1' })).toHaveAttribute('aria-expanded', 'false');
  expect(screen.getByText('3 replies')).toBeVisible();
  expect(screen.getByText('question 1')).toBeVisible();
  expect(screen.queryByText('answer 4')).toBeNull();
});

it('dismisses to one line and shows again without losing focus', async () => {
  const { update } = show([exchange(1)]);
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss btw-1' }));
  await waitFor(() => expect(screen.getByRole('region')).toHaveFocus());
  update({ dismissed: true });
  expect(screen.getByRole('region')).toHaveTextContent('btw-1 dismissed · Show');
  expect(screen.queryByText('answer 1')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Show btw-1' }));
  expect(operate).toHaveBeenLastCalledWith(1, 'restore', undefined);
});

it('stays readable where the platform cannot answer', () => {
  show([exchange(1)], {}, { canAsk: false });
  expect(screen.getByText('answer 1')).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Reply to btw-1' })).toBeNull();
});

it('shows what the main agent was given, and where that stops', () => {
  const { update } = show([exchange(1), exchange(2)], { sharedThrough: 2 });
  const card = screen.getByRole('region');
  expect(card).toHaveTextContent('Shared with the main agent');
  expect(card).not.toHaveTextContent(/Not seen|Shared up to here/);
  update({ sharedThrough: 1 });
  expect(card).toHaveTextContent('Partly shared with the main agent');
  expect(screen.getByText('Shared up to here')).toBeVisible();
});

it('offers an answered aside to the main thread', () => {
  const onUse = vi.fn(() => '');
  const { unmount } = show([exchange(1)], {}, { onUse, canAsk: false });
  fireEvent.click(screen.getByRole('button', { name: 'Use btw-1 in main thread' }));
  expect(onUse).toHaveBeenCalledWith(1);
  expect(screen.queryByRole('alert')).toBeNull();
  onUse.mockReturnValue('Send or clear the command in the message box first.');
  fireEvent.click(screen.getByRole('button', { name: 'Use btw-1 in main thread' }));
  expect(screen.getByRole('alert')).toHaveTextContent('Send or clear the command');
  unmount();
  show([exchange(1, { status: 'failed', answer: undefined })], {}, { onUse });
  expect(screen.queryByRole('button', { name: /Use btw-1/ })).toBeNull();
});

it('keeps secondary actions under More on a phone', async () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() }));
  const onContinue = vi.fn(async () => {});
  show([exchange(1)], {}, { onUse: () => '', onContinue });
  expect(screen.getByRole('button', { name: 'Use btw-1 in main thread' })).toHaveTextContent('Use in main');
  expect(screen.queryByRole('button', { name: 'Dismiss btw-1' })).toBeNull();
  fireEvent.keyDown(screen.getByRole('button', { name: 'More actions for btw-1' }), { key: 'Enter' });
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Dismiss' }));
  await waitFor(() => expect(operate).toHaveBeenCalledWith(1, 'dismiss', undefined));
  fireEvent.keyDown(screen.getByRole('button', { name: 'More actions for btw-1' }), { key: 'Enter' });
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Continue as session' }));
  expect(onContinue).toHaveBeenCalledWith(1);
  vi.unstubAllGlobals();
});

it('continues as a session, and suggests it once a thread gets long', async () => {
  const onContinue = vi.fn().mockRejectedValue(new Error('The session\'s machine is not connected.'));
  const thread = [1, 2, 3, 4, 5].map((id) => exchange(id));
  const { update } = show(thread, {}, { onContinue });
  expect(screen.queryByText(/getting long/)).toBeNull();
  update({ exchanges: [...thread, exchange(6)] });
  expect(screen.getByText(/getting long/)).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Continue btw-1 as session' }));
  expect(onContinue).toHaveBeenCalledWith(1);
  expect(await screen.findByRole('alert')).toHaveTextContent('is not connected');
  expect(operate).not.toHaveBeenCalled();
});
