import { expect, it } from 'vitest';
import { MAX_MESSAGE_BYTES, messageBody, MessageTooLargeError } from './sendRefused';

const overhead = JSON.stringify({ message: '' }).length;

it.each([
  ['ASCII', 'a', 1],
  ['multi-byte', '\u20ac', 3],
  ['escaped', '"', 2],
])('measures the serialized UTF-8 bytes of %s text exactly', (_name, char, size) => {
  const room = MAX_MESSAGE_BYTES - overhead;
  const fits = { message: char.repeat(Math.floor(room / size)) + 'a'.repeat(room % size) };
  expect(messageBody(fits)).toBe(JSON.stringify(fits));
  expect(() => messageBody({ message: fits.message + 'a' })).toThrow(MessageTooLargeError);
});

it('counts a prompt that the request repeats', () => {
  const message = 'a'.repeat(MAX_MESSAGE_BYTES / 2);
  expect(() => messageBody({ message })).not.toThrow();
  expect(() => messageBody({ prompt: message, send: { message } })).toThrow(/21 MB, the limit is 20 MB/);
});
