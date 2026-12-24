import { expect, it } from 'vitest';
import type { ThreadMessageLike } from '@assistant-ui/react';
import { parseAsideDraft, withAsideTimeline, type Aside } from './asides';

it.each([
  ['/btw', { question: '' }],
  ['/btw why?', { question: 'why?' }],
  ['  /btw\nwhy?\nand how? ', { question: 'why?\nand how?' }],
  ['/btw @btw-12 and on mobile?', { number: 12, question: 'and on mobile?' }],
  ['/btw @btw-1', { number: 1, question: '' }],
  ['/btw what does @btw-1 mean', { question: 'what does @btw-1 mean' }],
  ['/btw @btw-0 hm', { question: '@btw-0 hm' }],
  ['/btwx why', null],
  ['btw why', null],
  ['tell me /btw why', null],
])('reads %j as a side question draft', (text, draft) => {
  expect(parseAsideDraft(text)).toEqual(draft);
});

it('places cards where they were asked and only within loaded history', () => {
  const messages: ThreadMessageLike[] = [
    { role: 'user', id: 'one', content: 'first', createdAt: new Date(90) },
    { role: 'assistant', id: 'two', content: 'second', createdAt: new Date(110) },
  ];
  const asides: Aside[] = [100, 120].map((askedAt, index) => ({ number: index + 1, askedAt, exchanges: [] }));
  expect(withAsideTimeline(messages, asides).map((m) => m.id)).toEqual(['one', 'ocman:aside:1', 'two', 'ocman:aside:2']);
  expect(withAsideTimeline(messages, asides, 110).map((m) => m.id)).toEqual(['one', 'two', 'ocman:aside:2']);
  expect(withAsideTimeline(messages, undefined)).toBe(messages);
});
