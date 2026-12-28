// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { api } from '../../lib/api';
import { getDraft, resetDraftTextsForTests, saveDraft } from '../../lib/composerDraft';
import { listFailedSends } from '../../lib/failedSends';
import { MAX_MESSAGE_BYTES, MessageTooLargeError, UnconfirmedSendError } from '../../lib/sendRefused';
import { clearFailedSends } from '../../test/failedSends';
import { sendFirstFiles } from './sendFirstFiles';

vi.mock('../../lib/api', async (original) => {
  const actual = await original<typeof import('../../lib/api')>();
  return { ...actual, api: { ...actual.api, uploadComposerAttachment: vi.fn(), sendMessage: vi.fn() } };
});
const file = new File(['note'], 'note.txt', { type: 'text/plain' });
const images = [{ url: 'data:image/png;base64,AA', mime: 'image/png' }];
const delivered = 'look\n\nAttached files saved on disk:\n- /cache/note.txt (text/plain)';
beforeEach(() => {
  vi.clearAllMocks();
  resetDraftTextsForTests();
  clearFailedSends('child');
  vi.mocked(api.uploadComposerAttachment).mockResolvedValue({ path: '/cache/note.txt', name: 'note.txt', mime: 'text/plain' } as never);
});

it('refuses before a session exists when only the file references would cross the limit', () => {
  const message = 'a'.repeat(MAX_MESSAGE_BYTES - 1024);
  expect(() => sendFirstFiles({ message }, [])).not.toThrow();
  expect(() => sendFirstFiles({ message }, [file])).toThrow(MessageTooLargeError);
});

it('keeps a message the server refuses for its size editable, without a retry', async () => {
  vi.mocked(api.sendMessage).mockRejectedValue(new MessageTooLargeError());
  // Resolving releases the first-delivery lock, whose only recovery is a retry.
  await sendFirstFiles({ message: 'look', images }, [file])('child', 'p');
  expect(listFailedSends('child')).toMatchObject([{ text: delivered, images, final: true, error: expect.stringContaining('too large') }]);
  expect(getDraft('child')).toBe(delivered);
});

it('does not replace text already typed in the new session', async () => {
  vi.mocked(api.sendMessage).mockRejectedValue(new MessageTooLargeError());
  saveDraft('child', 'newer');
  await sendFirstFiles({ message: 'look' }, [file])('child', 'p');
  expect(getDraft('child')).toBe('newer');
});

it('leaves other failures to the first-delivery retry', async () => {
  vi.mocked(api.sendMessage).mockRejectedValue(new Error('offline'));
  await expect(sendFirstFiles({ message: 'look' }, [file])('child', 'p')).rejects.toThrow('offline');
  expect(listFailedSends('child')).toEqual([]);
});

it('retries a delivery whose answer was lost under the same send ID', async () => {
  vi.mocked(api.sendMessage).mockRejectedValueOnce(new Error('offline')).mockResolvedValue(undefined);
  const deliver = sendFirstFiles({ message: 'look' }, [file]);
  await expect(deliver('child', 'p')).rejects.toThrow('offline');
  await deliver('child', 'p');
  await sendFirstFiles({ message: 'look' }, [file])('child', 'p');
  const [first, retry, other] = vi.mocked(api.sendMessage).mock.calls.map((call) => call[9]);
  expect(first).toEqual(expect.any(String));
  expect(retry).toBe(first);
  expect(other).not.toBe(first);
});

it('hands an unconfirmed delivery to the user instead of retrying it', async () => {
  vi.mocked(api.sendMessage).mockRejectedValue(new UnconfirmedSendError('may have been delivered'));
  // Resolving releases the first-delivery lock; resending is then a deliberate act.
  await sendFirstFiles({ message: 'look', images }, [file])('child', 'p');
  expect(listFailedSends('child')).toMatchObject([{ text: delivered, images, error: 'may have been delivered' }]);
  expect(listFailedSends('child')[0].final).toBeUndefined();
  expect(getDraft('child')).toBe('');
});
