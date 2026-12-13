import { expect, it } from 'vitest';
import { withCompactionTimeline } from './compactionTimeline';
import type { ThreadMessageLike } from '@assistant-ui/react';

it('keeps a compaction between messages without moving it on status updates', () => {
  const messages: ThreadMessageLike[] = [
    { role: 'user', id: 'one', content: 'first', createdAt: new Date(90) },
    { role: 'assistant', id: 'two', content: 'second', createdAt: new Date(110) },
  ];
  const entries = [{ id: 'checkpoint', at: 100, status: 'in_progress' }];
  expect(withCompactionTimeline(messages, entries).map((m) => m.id)).toEqual(['one', 'ocman:compaction:checkpoint', 'two']);
  expect(withCompactionTimeline(messages, [{ ...entries[0]!, status: 'completed' }]).map((m) => m.id)).toEqual(['one', 'ocman:compaction:checkpoint', 'two']);
  expect(withCompactionTimeline(messages.slice(1), entries, true).map((m) => m.id)).toEqual(['two']);
});
