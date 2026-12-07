// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import type { Message, Part } from '../../lib/api';
import { computeTurnStats } from '../../lib/turnStats';

afterEach(() => vi.useRealTimers());

it('excludes tool time from the conversation turn summary', () => {
  const messages: Message[] = [
    { id: 'u', sessionId: 's', timeCreated: 500, data: { role: 'user' } },
    { id: 'm', sessionId: 's', timeCreated: 1000, data: {
      role: 'assistant', time: { created: 1000, completed: 11000 }, tokens: { input: 0, output: 200 },
    } },
  ];
  const parts: Part[] = [{ id: 'p', sessionId: 's', messageId: 'm', data: {
    type: 'tool', state: { status: 'completed', time: { start: 3000, end: 11000 } },
  } }];
  expect(computeTurnStats(messages, parts).get('m')?.tps).toBe(100);
});

