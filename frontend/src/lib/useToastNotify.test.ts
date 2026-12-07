import { describe, it, expect, beforeEach } from 'vitest';
import {
  __evaluateForTests,
  __resetForTests,
  notifyPromptDismissed,
  type ToastNotifyShape,
} from './useToastNotify';

// Pure controller tests, mirroring useNotificationNotify.test.ts. We
// drive the decision matrix directly rather than mounting the hook.

function s(
  id: string,
  extras: Partial<ToastNotifyShape> = {},
): ToastNotifyShape {
  return { id, status: 'busy', seen: false, ...extras };
}

describe('useToastNotify controller', () => {
  beforeEach(() => {
    __resetForTests();
  });

  it('still toasts for *other* sessions while viewing one session', () => {
    const out = __evaluateForTests({
      sessions: [
        s('a', { pendingQuestion: true }),
        s('b', { pendingPermission: true }),
      ],
      currentPath: '/session/a',
      baseline: null,
    });
    expect(out).toHaveLength(1);
    expect(out[0].sessionId).toBe('b');
  });

  it('skips sessions whose state matches the baseline', () => {
    // Baseline says session a was already prompting at mount time.
    // We don't want to fire a toast for a prompt that was *already*
    // there before the user opened the dashboard.
    const baseline = new Map<string, string>([
      ['a', 'busy|0|1'], // status|perm|question
    ]);
    const out = __evaluateForTests({
      sessions: [s('a', { pendingQuestion: true })],
      currentPath: '/',
      baseline,
    });
    expect(out).toEqual([]);
  });

  it('re-fires after a prompt clears and returns', () => {
    const promptingSessions = [s('a', { pendingQuestion: true })];
    const idleSessions = [s('a')];
    __evaluateForTests({ sessions: promptingSessions, currentPath: '/', baseline: null });
    __evaluateForTests({ sessions: idleSessions, currentPath: '/', baseline: null });
    const third = __evaluateForTests({ sessions: promptingSessions, currentPath: '/', baseline: null });
    // Once dedupe is committed it's pinned to the *current* state key.
    // When the state goes back to "no prompt" then forward to "prompt"
    // again, we treat that as a brand-new prompt and toast again.
    expect(third).toHaveLength(1);
  });

  it('notifyPromptDismissed only clears dedupe for the named session', () => {
    const sessions = [
      s('a', { pendingQuestion: true }),
      s('b', { pendingPermission: true }),
    ];
    __evaluateForTests({ sessions, currentPath: '/', baseline: null });

    // Dismissing 'a' must not let 'b' re-fire on the next tick.
    notifyPromptDismissed('a');
    const next = __evaluateForTests({ sessions, currentPath: '/', baseline: null });
    expect(next).toHaveLength(1);
    expect(next[0].sessionId).toBe('a');
  });

});
