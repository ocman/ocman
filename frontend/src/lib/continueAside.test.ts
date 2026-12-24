// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { api } from './api';
import { asidesAPI } from './asides';
import { continueAside } from './continueAside';
import { listFailedSends } from './failedSends';

const started = { sessionId: 'new', platform: 'r-box:claude', remoteId: 'box', directory: '/repo', firstMessageSent: true, firstMessageError: '' };
const startSession = vi.spyOn(api, 'startSession');
vi.spyOn(asidesAPI, 'start').mockResolvedValue({ title: 'why?', message: 'context', directory: '/repo', model: 'p/m' });
beforeEach(() => { localStorage.clear(); startSession.mockReset().mockResolvedValue(started); });

it('starts on the same machine, platform, directory and model', async () => {
  expect(await continueAside({ id: 'root', platform: 'r-box:claude', remoteId: 'box' }, 2)).toBe(started);
  expect(asidesAPI.start).toHaveBeenCalledWith('root', 'r-box:claude', 2);
  expect(startSession).toHaveBeenCalledWith({ directory: '/repo', platform: 'r-box:claude', remoteId: 'box', title: 'why?', prompt: 'why?', send: { message: 'context', model: 'p/m' } });
  expect(listFailedSends('new')).toEqual([]);
});

it('keeps an undelivered first message for a retry in the new session', async () => {
  startSession.mockResolvedValue({ ...started, firstMessageSent: false, firstMessageError: 'offline' });
  await continueAside({ id: 'root', platform: 'claude' }, 2);
  expect(startSession.mock.calls[0][0].remoteId).toBe('local');
  const [failed] = listFailedSends('new');
  expect(failed).toMatchObject({ text: 'context', error: 'offline' });
  // Its quotes can hold @btw-N as text, which a retry must not expand.
  expect(failed.shareAsides).toBeUndefined();
});

it('reports a start that made no session', async () => {
  startSession.mockResolvedValue({ ...started, sessionId: '' });
  await expect(continueAside({ id: 'root', platform: 'claude' }, 2)).rejects.toThrow('no session');
});
