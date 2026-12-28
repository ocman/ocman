// @vitest-environment jsdom
import { createRef } from 'react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { AsidesContext, type Aside, type AsidesContextValue } from '../../lib/asides';
import { SendRefusedError } from '../../lib/sendRefused';
import { Composer, type ComposerHandle } from './Composer';

const caps = { agentCatalog: true, asides: true };
vi.mock('../../lib/useCapabilities', async (importOriginal) => ({
  ...await importOriginal<typeof import('../../lib/useCapabilities')>(),
  usePlatformCapabilities: () => caps,
}));

const handlers = { onSend: vi.fn(), onCommand: vi.fn(), onAside: vi.fn() };
beforeEach(() => { caps.asides = true; Object.values(handlers).forEach((handler) => handler.mockReset()); handlers.onAside.mockResolvedValue(1); });
const type = (value: string) => { const input = screen.getByRole('textbox'); fireEvent.input(input, { target: { value } }); return input; };

it('says the main agent will not see a side question and asks it while running', async () => {
  render(<Composer sessionId="aside" isRunning {...handlers} />);
  const input = type('/btw which tests?');
  expect(screen.getByText("Side question. The main agent won't see this")).toBeVisible();
  expect(input).toHaveAccessibleDescription(/main agent won't see this/);
  expect(screen.queryByRole('button', { name: /Queue|Attach|Send/ })).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  await waitFor(() => expect(input).toHaveValue(''));
  expect(handlers.onAside).toHaveBeenCalledWith({ question: 'which tests?' });
  expect(handlers.onSend).not.toHaveBeenCalled();
  expect(handlers.onCommand).not.toHaveBeenCalled();
  expect(screen.queryByText(/main agent won't see/)).toBeNull();
});

it('names the aside a reply goes to, also with the queue shortcut', async () => {
  render(<Composer sessionId="aside" isRunning {...handlers} />);
  const input = type('/btw @btw-2 and mobile?');
  expect(screen.getByText("Replying to btw-2. The main agent won't see this")).toBeVisible();
  expect(screen.getByRole('button', { name: 'Reply' })).toBeVisible();
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true });
  await waitFor(() => expect(handlers.onAside).toHaveBeenCalledWith({ number: 2, question: 'and mobile?' }));
  expect(handlers.onSend).not.toHaveBeenCalled();
});

it('keeps the text and shows why when asking fails', async () => {
  handlers.onAside.mockRejectedValue(new Error('There is no btw-9 in this conversation.'));
  render(<Composer sessionId="aside" isRunning={false} {...handlers} />);
  const input = type('/btw @btw-9 hm');
  fireEvent.keyDown(input, { key: 'Enter' });
  expect(await screen.findByRole('alert')).toHaveTextContent('There is no btw-9 in this conversation.');
  expect(input).toHaveValue('/btw @btw-9 hm');
});

it('refuses an empty question and attachments', async () => {
  render(<Composer sessionId="aside" isRunning={false} {...handlers} initialAttachments={{ images: [{ url: 'data:image/png;base64,abc', mime: 'image/png' }], files: [] }} />);
  type('/btw ');
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('Enter a side question after /btw.');
  type('/btw why?');
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  expect(await screen.findByRole('alert')).toHaveTextContent(/can't include attachments/);
  expect(handlers.onAside).not.toHaveBeenCalled();
});

it.each(['/btw why?', '/btw\nwhy?', '/btw\twhy?', '/btw'])('refuses %j where the platform cannot guarantee it, and keeps it from the main agent', async (text) => {
  caps.asides = false;
  render(<Composer sessionId="aside" isRunning={false} {...handlers} commands={[{ name: 'btw', description: 'native' }]} />);
  type('/btw');
  expect(screen.queryByRole('option', { name: /btw/ })).toBeNull();
  const input = type(text);
  expect(screen.queryByText(/main agent won't see/)).toBeNull();
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true });
  expect(await screen.findByRole('alert')).toHaveTextContent('Side questions are not available on this platform.');
  expect(input).toHaveValue(text);
  Object.values(handlers).forEach((handler) => expect(handler).not.toHaveBeenCalled());
});

it('needs a conversation to ask about', async () => {
  render(<Composer sessionId="aside" isRunning={false} onSend={handlers.onSend} onCommand={handlers.onCommand} />);
  fireEvent.keyDown(type('/btw why?'), { key: 'Enter' });
  expect(await screen.findByRole('alert')).toHaveTextContent('Start the conversation before asking a side question.');
  expect(handlers.onSend).not.toHaveBeenCalled();
  expect(handlers.onCommand).not.toHaveBeenCalled();
});

const aside = (number: number, status: 'answered' | 'answering' | 'failed'): [number, Aside] => [number, { number, askedAt: 1, exchanges: [{ id: 1, question: 'q', status, askedAt: 1 }] }];
const known = new Map([aside(1, 'answered'), aside(2, 'answering'), aside(3, 'failed')]);
const withAsides = (ui: React.ReactElement, refresh?: AsidesContextValue['refresh']) => {
  return <AsidesContext.Provider value={{ byNumber: known, canAsk: true, scope: 's', operate: vi.fn(), refresh }}>{ui}</AsidesContext.Provider>;
};

it('says what a normal message shares, and nothing for the plain word', async () => {
  render(withAsides(<Composer sessionId="aside" isRunning={false} {...handlers} />));
  const input = type('btw, look at btw-1');
  expect(screen.queryByText(/^Shares/)).toBeNull();
  type('do what @btw-1 says');
  expect(screen.getByText('Shares btw-1 with the main agent')).toBeVisible();
  expect(input).toHaveAccessibleDescription('Shares btw-1 with the main agent');
  fireEvent.keyDown(input, { key: 'Enter' });
  await waitFor(() => expect(handlers.onSend).toHaveBeenCalledWith('do what @btw-1 says', undefined, false, undefined, expect.any(String)));
});

it.each([['@btw-3 please', false, /btw-3 has no answer/], ['@btw-3 please', true, /btw-3 has no answer/], ['@btw-2 please', false, /btw-2 is still being answered/]])(
  'keeps %j and explains why it cannot be sent', async (text, ctrlKey, reason) => {
    const refresh = vi.fn(async () => known);
    render(withAsides(<Composer sessionId="aside" isRunning {...handlers} />, refresh));
    const input = type(text);
    fireEvent.keyDown(input, { key: 'Enter', ctrlKey });
    expect(await screen.findByRole('alert')).toHaveTextContent(reason);
    expect(screen.getAllByText(reason)).toHaveLength(1);
    expect(input).toHaveValue(text);
    expect(handlers.onSend).not.toHaveBeenCalled();
    expect(handlers.onCommand).not.toHaveBeenCalled();
  });

it('queues a message whose side question is still being answered', async () => {
  render(withAsides(<Composer sessionId="aside" isRunning {...handlers} />));
  fireEvent.keyDown(type('then @btw-2'), { key: 'Enter', ctrlKey: true });
  await waitFor(() => expect(handlers.onSend).toHaveBeenCalledWith('then @btw-2', undefined, true, undefined, expect.any(String)));
});

it('leaves a side question that is not in the list to the owner', async () => {
  handlers.onSend.mockRejectedValueOnce(new SendRefusedError("btw-9 doesn't exist in this conversation."));
  render(withAsides(<Composer sessionId="aside" isRunning={false} {...handlers} />, async () => known));
  const input = type('@btw-9 please');
  fireEvent.keyDown(input, { key: 'Enter' });
  expect(await screen.findByRole('alert')).toHaveTextContent("btw-9 doesn't exist");
  expect(handlers.onSend).toHaveBeenCalledOnce();
  expect(input).toHaveValue('@btw-9 please');
});

it('adds a reference to the end of the draft', () => {
  const composer = createRef<ComposerHandle>();
  render(withAsides(<Composer sessionId="aside" isRunning={false} {...handlers} composerRef={composer} />));
  const input = type('do what');
  act(() => composer.current?.appendText?.('@btw-1 '));
  expect(input).toHaveValue('do what @btw-1 ');
  expect(input).toHaveFocus();
  expect(screen.getByText('Shares btw-1 with the main agent')).toBeVisible();
});

it.each<[string, () => Promise<ReadonlyMap<number, Aside> | undefined>]>([
  ['the answer has arrived', async () => new Map([aside(2, 'answered')])],
  ['the list cannot be read', async () => undefined],
])('does not refuse on an old list when %s', async (_name, refresh) => {
  render(withAsides(<Composer sessionId="aside" isRunning={false} {...handlers} />, refresh));
  fireEvent.keyDown(type('use @btw-2'), { key: 'Enter' });
  await waitFor(() => expect(handlers.onSend).toHaveBeenCalledWith('use @btw-2', undefined, false, undefined, expect.any(String)));
  expect(screen.queryByRole('alert')).toBeNull();
});

it.each([true, false])('shows the owner\'s reason when it refuses the message (queue %s)', async (ctrlKey) => {
  handlers.onSend.mockRejectedValue(new SendRefusedError('btw-1 has no answer to share.'));
  render(withAsides(<Composer sessionId="aside" isRunning {...handlers} />));
  const input = type('use @btw-1');
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey });
  expect(await screen.findByRole('alert')).toHaveTextContent('btw-1 has no answer to share.');
  expect(screen.queryByText(/Could not confirm delivery/)).toBeNull();
  expect(input).toHaveValue('use @btw-1');
});

it('leaves references in commands to whoever runs them', async () => {
  handlers.onCommand.mockRejectedValueOnce(new SendRefusedError('Side questions can\'t be shared in a slash command.'));
  render(withAsides(<Composer sessionId="aside" isRunning={false} {...handlers} />));
  const input = type('/review @btw-1');
  fireEvent.keyDown(input, { key: 'Enter' });
  expect(await screen.findByRole('alert')).toHaveTextContent(/slash command/);
  expect(input).toHaveValue('/review @btw-1');
  fireEvent.keyDown(type('/rename about @btw-1'), { key: 'Enter' });
  await waitFor(() => expect(handlers.onCommand).toHaveBeenLastCalledWith('rename', 'about @btw-1'));
});

it.each(['/btw why', '/review this', '!ls'])('does not add a reference to %j', (text) => {
  const composer = createRef<ComposerHandle>();
  render(withAsides(<Composer sessionId="aside" isRunning={false} shellExec {...handlers} composerRef={composer} />));
  const input = type(text);
  act(() => { expect(composer.current?.appendText?.('@btw-1 ')).toMatch(/Send or clear the command/); });
  expect(input).toHaveValue(text);
});

it('does not add a reference while the message box is locked', () => {
  const composer = createRef<ComposerHandle>();
  render(withAsides(<Composer sessionId="locked" isRunning={false} disabled {...handlers} composerRef={composer} />));
  expect(composer.current?.appendText?.('@btw-1 ')).toMatch(/not available/);
  expect(screen.getByRole('textbox')).toHaveValue('');
});
