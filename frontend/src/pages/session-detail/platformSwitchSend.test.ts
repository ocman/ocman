import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { BackendUnavailableError } from '../../lib/api';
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
