import { describe, it, expect } from 'vitest';
import type { Message, Session } from './api';
import {
  agentModelRef,
  isSessionRunning,
  computeLiveTokens,
  mergeTokenStats,
  deriveActiveModelAndAgent,
  type SessionWithDefaults,
} from './sessionStatus';

function makeMessage(id: string, data: Partial<Message['data']>): Message {
  return {
    id,
    sessionId: 's',
    timeCreated: 0,
    data: { role: 'assistant', ...data },
  };
}

function makeSession(overrides: Partial<SessionWithDefaults> = {}): SessionWithDefaults {
  const base: Session = {
    id: 's',
    platform: 'opencode',
    projectId: 'p',
    title: 't',
    directory: '/tmp',
    timeCreated: 0,
    timeUpdated: 0,
    summaryAdditions: null,
    summaryDeletions: null,
    summaryFiles: null,
    shareUrl: null,
    messageCount: 0,
    durationMs: 0,
    activeDurationMs: 0,
    totalInputTokens: 0,
    totalOutputTokens: 0,
    totalCost: 0,
    status: 'done',
    liveConnection: false,
    pendingPermission: false,
    pendingQuestion: false,
    archived: false,
    seen: true,
    pinned: false,
    pinnedAt: 0,
    seenTimeUpdated: 0,
    unreadCount: 0,
  };
  return { ...base, ...overrides };
}

describe('agentModelRef', () => {

  it('formats an object model into a provider/model string', () => {
    expect(
      agentModelRef({ name: 'plan', model: { providerID: 'openai', modelID: 'gpt-5' } }),
    ).toBe('openai/gpt-5');
  });
});

describe('isSessionRunning', () => {
  it('returns false for an interrupted session even mid-stream', () => {
    // The last message looks like a live stream, but the agent that owned
    // the turn is gone.
    expect(isSessionRunning(makeMessage('m', { role: 'assistant' }), 'interrupted')).toBe(false);
  });

  it('does not infer running from a completed tool-only assistant message without live status', () => {
    expect(isSessionRunning(makeMessage('m', {
      role: 'assistant', time: { created: 1, completed: 2 },
    }))).toBe(false);
  });

  it('returns true for a streaming assistant message (no finish, no error)', () => {
    expect(isSessionRunning(makeMessage('m', { role: 'assistant' }))).toBe(true);
  });

});

describe('computeLiveTokens', () => {

  it('skips user messages', () => {
    const out = computeLiveTokens([
      makeMessage('m1', { role: 'user' }),
      makeMessage('m2', {
        role: 'assistant',
        tokens: { input: 10, output: 20 },
      }),
    ]);
    expect(out.tokensIn).toBe(10);
    expect(out.tokensOut).toBe(20);
  });

  it('sums cache and reasoning tokens across assistant messages', () => {
    const out = computeLiveTokens([
      makeMessage('m1', {
        role: 'assistant',
        tokens: { input: 5, output: 7, reasoning: 3, cache: { read: 100, write: 50 } },
      }),
      makeMessage('m2', {
        role: 'assistant',
        tokens: { input: 1, output: 2, reasoning: 0, cache: { read: 10, write: 0 } },
      }),
    ]);
    expect(out).toEqual({
      tokensIn: 6,
      tokensOut: 9,
      tokensReasoning: 3,
      cacheRead: 110,
      cacheWrite: 50,
      totalCost: 0,
    });
  });

  it('accumulates cost only from messages that report it', () => {
    const out = computeLiveTokens([
      makeMessage('m1', { role: 'assistant', cost: 0.1 }),
      makeMessage('m2', { role: 'assistant' }),
      makeMessage('m3', { role: 'assistant', cost: 0.05 }),
    ]);
    expect(out.totalCost).toBeCloseTo(0.15, 6);
  });

});

describe('mergeTokenStats', () => {
  const live = {
    tokensIn: 5,
    tokensOut: 10,
    tokensReasoning: 1,
    cacheRead: 100,
    cacheWrite: 50,
    totalCost: 0.25,
  };

  it('uses the larger of server total and live tokens', () => {
    const session = makeSession({ totalInputTokens: 50, totalOutputTokens: 1 });
    const stats = mergeTokenStats(session, live);
    expect(stats.input).toBe(50); // server wins
    expect(stats.output).toBe(10); // live wins
  });

  it('reflects contextTokenCount on the result', () => {
    const session = makeSession();
    session.contextTokenCount = 12345;
    expect(mergeTokenStats(session, live).contextWindow).toBe(12345);
  });

});

describe('deriveActiveModelAndAgent', () => {

  it('picks the most recent agent independently of the model match', () => {
    const messages = [
      makeMessage('a', { role: 'assistant', agent: 'plan', providerID: 'p', modelID: 'm' }),
      makeMessage('b', { role: 'assistant', agent: 'build' }),
      makeMessage('c', { role: 'user' }),
    ];
    const out = deriveActiveModelAndAgent(messages, null);
    expect(out.activeAgent).toBe('build');
    // model from the same scan
    expect(out.activeModel).toBe('p/m');
  });

});
