import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { BackendUnavailableError } from '../../lib/api';
import { MAX_MESSAGE_BYTES, MessageTooLargeError, SendRefusedError } from '../../lib/sendRefused';
import { sendWithSwitch, SwitchSendError } from './platformSwitchSend';

const fetchMock = vi.fn<typeof fetch>();
beforeEach(() => { fetchMock.mockReset(); vi.stubGlobal('fetch', fetchMock); });
afterEach(() => { vi.unstubAllGlobals(); });

const request = { sessionId: 'ocm_a', platform: 'first', switchTo: 'second', message: 'hi' };

it('treats a 409 without a switch confirmation as a failed send', async () => {
  fetchMock.mockResolvedValueOnce(new Response('still responding', { status: 409 }));
  const failure = await sendWithSwitch(request).catch((reason: unknown) => reason);
  expect(failure).toBeInstanceOf(SwitchSendError);
  expect(failure).toMatchObject({ message: 'still responding', switched: undefined });
});

it('keeps only stop and move items from a confirmation', async () => {
  fetchMock.mockResolvedValueOnce(Response.json({ code: 'switch-confirm', token: 't', items: [
    { kind: 'turn', action: 'stop', description: 'Turn' }, { kind: 'x', action: 'other', description: 'Ignored' }, null,
  ] }, { status: 409 }));
  await expect(sendWithSwitch(request)).resolves.toEqual({ kind: 'confirm', confirmation: { token: 't', items: [{ kind: 'turn', action: 'stop', description: 'Turn' }] } });
});

it('reports an unreachable server without the composer\'s automatic retry', async () => {
  fetchMock.mockRejectedValueOnce(new TypeError('Failed to fetch'));
  const failure = await sendWithSwitch(request).catch((reason: unknown) => reason);
  expect(failure).toBeInstanceOf(SwitchSendError);
  expect(failure).not.toBeInstanceOf(BackendUnavailableError);
});

it('tells a refusal, which changed nothing, from a failed delivery after the switch', async () => {
  const refused = (headers: Record<string, string>) => new Response('btw-1 has no answer', { status: 409, headers: { 'X-Ocman-Refused': '1', ...headers } });
  fetchMock.mockResolvedValueOnce(refused({})).mockResolvedValueOnce(refused({ 'X-Ocman-Switched': 'second' }));
  await expect(sendWithSwitch({ ...request, shareAsides: true })).rejects.toBeInstanceOf(SendRefusedError);
  expect(JSON.parse(String(fetchMock.mock.lastCall?.[1]?.body))).toMatchObject({ shareAsides: true });
  await expect(sendWithSwitch(request)).rejects.toMatchObject({ name: 'SwitchSendError', switched: 'second' });
});

it('says a message is too large, but reports a switch that already happened', async () => {
  const tooLarge = (headers?: Record<string, string>) => new Response('too large', { status: 413, headers });
  fetchMock.mockResolvedValueOnce(tooLarge()).mockResolvedValueOnce(tooLarge({ 'X-Ocman-Switched': 'second' }));
  await expect(sendWithSwitch(request)).rejects.toBeInstanceOf(MessageTooLargeError);
  await expect(sendWithSwitch(request)).rejects.toMatchObject({ name: 'SwitchSendError', switched: 'second' });
});

it('refuses an oversized message before asking for a switch', async () => {
  await expect(sendWithSwitch({ ...request, message: 'a'.repeat(MAX_MESSAGE_BYTES) })).rejects.toBeInstanceOf(MessageTooLargeError);
  expect(fetchMock).not.toHaveBeenCalled();
});
