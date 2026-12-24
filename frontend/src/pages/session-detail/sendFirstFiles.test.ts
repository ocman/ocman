import { expect, it } from 'vitest';
import { MAX_MESSAGE_BYTES, MessageTooLargeError } from '../../lib/sendRefused';
import { sendFirstFiles } from './sendFirstFiles';

it('refuses an oversized first message before a session exists to upload to', () => {
  expect(() => sendFirstFiles({ message: 'a'.repeat(MAX_MESSAGE_BYTES) }, [])).toThrow(MessageTooLargeError);
});
