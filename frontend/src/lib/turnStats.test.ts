import { describe, it, expect } from 'vitest';
import type { Message } from './api';
import { computeTurnStats, humanizeModelRef, latestTurnModel } from './turnStats';

function makeMessage(
  id: string,
  data: Partial<Message['data']> & { role: 'user' | 'assistant' },
  timeCreated = 0,
): Message {
  return { id, sessionId: 's', timeCreated, data: { ...data } };
}

describe('humanizeModelRef', () => {

  it('humanizes multi-part numeric versions', () => {
    expect(humanizeModelRef('anthropic/claude-3-5-sonnet')).toBe('Claude 3.5 Sonnet');
  });

  it('keeps common model acronyms uppercase', () => {
    expect(humanizeModelRef('openai/gpt-5')).toBe('GPT 5');
  });
});

describe('computeTurnStats — model', () => {

  it('uses the most recent model when it changes within a turn', () => {
    const messages = [
      makeMessage('u', { role: 'user' }, 1),
      makeMessage('a1', { role: 'assistant', providerID: 'anthropic', modelID: 'opus-4', finish: 'tool-calls' }, 2),
      makeMessage('a2', { role: 'assistant', providerID: 'openai', modelID: 'gpt-5', finish: 'stop' }, 3),
    ];
    const map = computeTurnStats(messages, []);
    expect(map.get('a2')?.model).toBe('openai/gpt-5');
  });

});

describe('computeTurnStats — completion', () => {
  it('ignores malformed serialized parts without losing the reply summary', () => {
    const messages = [
      makeMessage('u', { role: 'user' }, 1000),
      makeMessage('a', { role: 'assistant', finish: 'stop' }, 2000),
    ];
    const stats = computeTurnStats(messages, [
      { id: 'p', sessionId: 's', messageId: 'a', data: '{invalid' },
    ]);
    expect(stats.has('u')).toBe(false);
    expect(stats.get('a')).toMatchObject({ isSummaryAnchor: true, toolCalls: 0 });
  });

  it('waits for an assistant reply before assigning a summary anchor', () => {
    const messages = [makeMessage('u', { role: 'user' }, 1000)];
    expect(computeTurnStats(messages, [], true).size).toBe(0);

    messages.push(makeMessage('a', { role: 'assistant' }, 2000));
    const stats = computeTurnStats(messages, [], true);
    expect(stats.has('u')).toBe(false);
    expect(stats.get('a')).toMatchObject({ isLive: true, isSummaryAnchor: true, startedAt: 1000 });
  });

  it.each([true, false])('follows running=%s after an intermediate message completes', (isRunning) => {
    const messages = [
      makeMessage('u', { role: 'user' }, 1),
      makeMessage('a', { role: 'assistant', finish: 'tool-calls', time: { created: 2, completed: 3 } }, 2),
    ];
    const stats = computeTurnStats(messages, [], isRunning).get('a')!;
    expect(stats.isLive).toBe(isRunning);
    expect(stats.wallClockMs).toBe(isRunning ? null : 2);
  });

  it('does not keep a completed tool-only assistant message live', () => {
    const messages = [
      makeMessage('u', { role: 'user' }, 1),
      makeMessage('a', { role: 'assistant', time: { created: 2, completed: 3 } }, 2),
    ];

    expect(computeTurnStats(messages, []).get('a')?.isLive).toBe(false);
  });

});

describe('computeTurnStats — prompt cache', () => {
  function cacheTurnMessages(previousCache?: { read?: number; write?: number }, currentCache?: { read?: number; write?: number }) {
    return [
      makeMessage('u1', { role: 'user' }, 1),
      makeMessage('a1', { role: 'assistant', finish: 'stop', tokens: { input: 10, output: 1, cache: previousCache } }, 2),
      makeMessage('u2', { role: 'user' }, 3),
      makeMessage('a2', { role: 'assistant', finish: 'stop', tokens: { input: 10, output: 1, cache: currentCache } }, 4),
    ];
  }

  it('marks a completed turn that rebuilds a previously used prompt cache', () => {
    const stats = computeTurnStats(cacheTurnMessages({ read: 100 }, { read: 0, write: 80 }), []);

    expect(stats.get('a2')?.promptCacheRebuilt).toBe(true);
  });

  it.each([
    ['first cache creation', cacheTurnMessages(undefined, { read: 0, write: 80 })],
    ['missing current cache metrics', cacheTurnMessages({ read: 100 }, undefined)],
    ['normal cache hit', cacheTurnMessages({ read: 100 }, { read: 80, write: 0 })],
    ['partial cache reuse', cacheTurnMessages({ read: 100 }, { read: 20, write: 60 })],
  ])('does not mark %s', (_name, messages) => {
    expect(computeTurnStats(messages, []).get('a2')?.promptCacheRebuilt).toBe(false);
  });

  it('does not mark a turn while it is live', () => {
    const messages = cacheTurnMessages({ read: 100 }, { read: 0, write: 80 });
    messages[3] = makeMessage('a2', {
      role: 'assistant',
      tokens: { input: 10, output: 1, cache: { read: 0, write: 80 } },
    }, 4);

    expect(computeTurnStats(messages, [], true).get('a2')?.promptCacheRebuilt).toBe(false);
  });
});

describe('latestTurnModel', () => {
  it('uses the completed latest turn, not the previous turn', () => {
    const messages = [
      makeMessage('u1', { role: 'user' }, 1),
      makeMessage('a1', { role: 'assistant', providerID: 'anthropic', modelID: 'opus-4', finish: 'stop' }, 2),
      makeMessage('u2', { role: 'user' }, 3),
      makeMessage('a2', { role: 'assistant', providerID: 'openai', modelID: 'gpt-5', finish: 'stop' }, 4),
    ];
    const map = computeTurnStats(messages, []);

    expect(latestTurnModel(messages, map)).toBe('openai/gpt-5');
  });

  it('falls back to the previous completed turn while a new user turn is pending', () => {
    const messages = [
      makeMessage('u1', { role: 'user' }, 1),
      makeMessage('a1', { role: 'assistant', providerID: 'anthropic', modelID: 'opus-4', finish: 'stop' }, 2),
      makeMessage('u2', { role: 'user' }, 3),
    ];
    const map = computeTurnStats(messages, []);

    expect(latestTurnModel(messages, map)).toBe('anthropic/opus-4');
  });
});
