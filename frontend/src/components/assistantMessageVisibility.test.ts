import { describe, it, expect } from 'vitest';
import type { Message } from '../lib/api';
import { computeTurnStats } from '../lib/turnStats';

function makeMessage(
  id: string,
  data: Partial<Message['data']> & { role: 'user' | 'assistant' },
  timeCreated = 0,
): Message {
  return { id, sessionId: 's', timeCreated, data: { ...data } };
}


describe('computeTurnStats — live across tool steps (read/bash flicker)', () => {

  it('does not keep earlier turns live even while the session is running', () => {
    const messages = [
      makeMessage('u1', { role: 'user' }, 1),
      makeMessage('a1', { role: 'assistant', finish: 'tool-calls' }, 2),
      makeMessage('u2', { role: 'user' }, 3),
      makeMessage('a2', { role: 'assistant' }, 4), // last turn, streaming
    ];
    const map = computeTurnStats(messages, [], true);

    // Earlier completed turn is not live...
    expect(map.get('a1')?.isLive).toBe(false);
    // ...only the last turn is.
    expect(map.get('a2')?.isLive).toBe(true);
  });

});

