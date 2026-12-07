import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest';
import {
  __evaluateForTests as evaluate,
  __notificationDetailsForTests,
  __resetForTests,
  type NotifyShape,
} from './useNotificationNotify';

function __evaluateForTests(input: Omit<Parameters<typeof evaluate>[0], 'focused'> & { focused?: boolean }) {
  return evaluate({ focused: false, ...input });
}

// We exercise the pure controller (`__evaluateForTests`) rather than the
// React hook or any DOM listeners, matching the pattern in
// usePwaInstall.test.ts / useFaviconNotify (no jsdom, no testing-library).
//
// The controller takes a snapshot of session notify state plus context
// (visibility, permission, baseline) and returns the list of
// notifications it decided to fire. Side effects (actually constructing
// the Notification, calling Notification.requestPermission, etc.) are
// the responsibility of the consumer; tests can drive the decision
// matrix directly.

function s(
  id: string,
  status: string,
  extras: Partial<NotifyShape> = {},
): NotifyShape {
  return { id, status, seen: false, ...extras };
}

describe('useNotificationNotify controller', () => {
  beforeEach(() => {
    __resetForTests();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('emits no notifications when permission is not granted', () => {
    const out = __evaluateForTests({
      sessions: [s('a', 'waiting')],
      hidden: true,
      permission: 'default',
      enabled: true,
      baseline: null,
    });
    expect(out).toEqual([]);
  });

  it('emits no notifications when the user has disabled them', () => {
    const out = __evaluateForTests({
      sessions: [s('a', 'waiting')],
      hidden: true,
      permission: 'granted',
      enabled: false,
      baseline: null,
    });
    expect(out).toEqual([]);
  });

  it('does NOT fire a "completed" notification while the tab is visible and focused', () => {
    const out = __evaluateForTests({
      sessions: [s('a', 'waiting')],
      hidden: false,
      focused: true,
      permission: 'granted',
      enabled: true,
      baseline: new Map(),
    });
    expect(out).toEqual([]);
  });

  it('does NOT re-fire for sessions whose state matches the baseline', () => {
    // Baseline says "a" was already in waiting state when the tab went
    // hidden — so it's not a *new* event, no notification.
    const out = __evaluateForTests({
      sessions: [s('a', 'waiting')],
      hidden: true,
      permission: 'granted',
      enabled: true,
      baseline: new Map([['a', 'waiting|0|0']]),
    });
    expect(out).toEqual([]);
  });

  it('fires for multiple distinct sessions in the same tick', () => {
    const out = __evaluateForTests({
      sessions: [s('a', 'waiting'), s('b', 'error')],
      hidden: true,
      permission: 'granted',
      enabled: true,
      baseline: new Map(),
    });
    expect(out).toHaveLength(2);
    expect(out.map((n) => n.sessionId).sort()).toEqual(['a', 'b']);
  });

  it('skips already-seen completed sessions', () => {
    const out = __evaluateForTests({
      sessions: [s('a', 'waiting', { seen: true })],
      hidden: true,
      permission: 'granted',
      enabled: true,
      baseline: new Map(),
    });
    expect(out).toEqual([]);
  });

  it('still fires a prompt notification even if the session is marked seen', () => {
    // "Seen" tracks the user having opened the session in the UI, but a
    // pending permission/question is a fresh user-blocking event. The
    // favicon hook makes the same distinction.
    const out = __evaluateForTests({
      sessions: [
        s('a', 'idle', { seen: true, pendingPermission: true }),
      ],
      hidden: true,
      permission: 'granted',
      enabled: true,
      baseline: new Map(),
    });
    expect(out).toHaveLength(1);
    expect(out[0].kind).toBe('prompt');
  });
});

describe('notification details', () => {
  it.each([
    [{ kind: 'completed' as const, sessionId: 's', title: 'Fix checkout', directory: '/repo/shop' }, 'Finished · shop'],
    [{ kind: 'completed' as const, sessionId: 's', title: 'Fix checkout', directory: '/repo/shop', failed: true }, 'Failed · shop'],
    [{ kind: 'prompt' as const, sessionId: 's', title: 'Fix checkout', directory: '/repo/shop', permission: true }, 'Permission needed · shop'],
    [{ kind: 'prompt' as const, sessionId: 's', title: 'Fix checkout', directory: '/repo/shop', question: true }, 'Answer needed · shop'],
  ])('names the session and explains the event', (decision, body) => {
    expect(__notificationDetailsForTests(decision)).toMatchObject({ title: 'Fix checkout', body });
  });
  it('carries the owner and conversation target in a notification deep link', () => {
    expect(__notificationDetailsForTests({ kind: 'prompt', sessionId: 'same-id', platform: 'r-laptop:opencode' })).toMatchObject({
      url: '/session/same-id?notification=1&platform=r-laptop%3Aopencode',
      tag: 'ocman:r-laptop:opencode:same-id:prompt',
    });
  });

});
