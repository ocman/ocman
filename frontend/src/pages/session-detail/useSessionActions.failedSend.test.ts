// @vitest-environment jsdom
//
// SessionDetail stays mounted across navigation, so a send can fail after its
// session was left. The failure belongs to the session it was sent from.

import { act, renderHook } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { listFailedSends } from '../../lib/failedSends';
import { api } from '../../lib/api';
import { useApiStore } from '../../lib/apiStore';
import { useFailedSendRehydrate } from './useFailedSendRehydrate';
import { usePendingSend } from './usePendingSend';
import { useSessionActions, type UseSessionActionsOptions } from './useSessionActions';

const originalSend = useApiStore.getState().sendMessage;
let fail: Record<string, (error: Error) => void>;
const sendMessage = vi.fn((_id: string, text: string) => new Promise<void>((_, reject) => { fail[text] = reject; }));

beforeEach(() => {
  localStorage.clear();
  fail = {};
  sendMessage.mockClear();
  useApiStore.setState({ sendMessage: sendMessage as never });
});
afterEach(() => useApiStore.setState({ sendMessage: originalSend }));

const messages: never[] = [];
const noop = () => {};
const setShowDisconnectedToast = vi.fn();
const setup = (initial: string) => renderHook(({ id }: { id: string }) => {
  const pending = usePendingSend(id);
  const failed = useFailedSendRehydrate({ id, sessionLoaded: true, messages, parts: messages, pending });
  const actions = useSessionActions({
    session: { id, platform: 'opencode', directory: '/p', timeUpdated: 0 }, routeSessionId: id, portAvailable: true,
    caps: {}, pendingPermission: null, pendingQuestion: null, selectedModel: '', selectedAgent: '', selectedReasoning: '', activeAgent: '',
    recentSessionsRef: { current: [] }, messagesRef: { current: [] }, partsRef: { current: [] }, isRunningRef: { current: false },
    ...failed, pending, navigate: noop, navigateToSession: noop, handleCompact: noop, handleNewSession: noop, handleTmuxShortcut: noop,
    openModal: noop, setShowRenameToast: noop, setShowDisconnectedToast, setRestartToastMessage: noop, setCopyToastMessage: noop,
  } as unknown as UseSessionActionsOptions);
  return { pending, failed, actions };
}, { initialProps: { id: initial } });

it.each([
  ['a failure', new Error('boom')],
  ['a busy refusal', new Error('session is currently processing a prompt')],
  ['a stopped platform', new Error('no running OpenCode instance')],
])('keeps %s out of the session opened since', async (_name, error) => {
  const view = setup('sess-a');
  act(() => { view.result.current.actions.handleSend('for a').catch(noop); });
  view.rerender({ id: 'sess-b' });
  act(() => { view.result.current.actions.handleSend('for b').catch(noop); });
  await act(async () => { fail['for a'](error); });

  expect(view.result.current.failed.failedSends).toEqual([]);
  expect(view.result.current.pending.pending).toMatchObject({ text: 'for b' });
  expect(view.result.current.pending.pending?.error).toBeUndefined();
  expect(listFailedSends('sess-b')).toEqual([]);
  expect(setShowDisconnectedToast).not.toHaveBeenCalled();
});

it('offers the failed message again in the session it was sent from', async () => {
  const view = setup('sess-c');
  act(() => { view.result.current.actions.handleSend('for c').catch(noop); });
  view.rerender({ id: 'sess-d' });
  await act(async () => { fail['for c'](new Error('boom')); });
  view.rerender({ id: 'sess-c' });

  expect(view.result.current.pending.pending).toMatchObject({ text: 'for c', error: 'boom' });
  const [entry] = view.result.current.failed.failedSends;
  await act(async () => { view.result.current.actions.handleRetrySend(entry.id); });
  expect(sendMessage.mock.calls.map(([id, text]) => [id, text])).toEqual([['sess-c', 'for c'], ['sess-c', 'for c']]);
});

it('keeps a failed slash command off the message sent in another session', async () => {
  let failCommand!: (error: Error) => void;
  vi.spyOn(api, 'executeCommand').mockReturnValue(new Promise((_, reject) => { failCommand = reject; }));
  const view = setup('sess-e');
  act(() => { void view.result.current.actions.handleCommand('review', ''); });
  await act(async () => {});
  view.rerender({ id: 'sess-f' });
  act(() => { view.result.current.actions.handleSend('for f').catch(noop); });
  await act(async () => { failCommand(new Error('boom')); });

  expect(view.result.current.pending.pending).toMatchObject({ text: 'for f' });
  expect(view.result.current.pending.pending?.error).toBeUndefined();
});

it('passes the submit ID on, for a direct and a queued send', () => {
  const view = setup('sess-g');
  act(() => { view.result.current.actions.handleSend('now', undefined, false, undefined, 'id-1').catch(noop); });
  act(() => { view.result.current.actions.handleSend('later', undefined, true, undefined, 'id-2').catch(noop); });
  expect(sendMessage.mock.calls.map((call) => (call as unknown[])[9])).toEqual(['id-1', 'id-2']);
});
