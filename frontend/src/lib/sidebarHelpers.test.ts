import { describe, it, expect } from 'vitest';
import type { Session } from './api';
import { compareSidebarCompletion, computeSidebarHash, filterInactiveChildren, pickNextSessionAfterArchive, mergeSidebarSessions, resolveOpenSession } from './sidebarHelpers';
import { vi } from 'vitest';

it('changes the sidebar hash when only the Factory association changes', () => {
  const plain = makeSession();
  const tagged = { ...plain, factoryAttemptId: 'attempt' };
  expect(computeSidebarHash([tagged])).not.toBe(computeSidebarHash([plain]));
});

it('ranks an older resumed conversation above a newer inactive one on fresh compact reads', () => {
  const newer = makeSession({ id: 'newer', timeCreated: 200, timeUpdated: 200 });
  for (const attention of ['lastUserPromptAt', 'lastTurnCompletedAt'] as const) {
    const resumed = makeSession({ id: 'resumed', timeCreated: 1, timeUpdated: 400, [attention]: 300 });
    const sessions = JSON.parse(JSON.stringify([newer, resumed])) as Session[];
    expect(sessions.sort(compareSidebarCompletion).map(s => s.id)).toEqual(['resumed', 'newer']);
  }
});

it('defers completion ordering until finite background tasks finish', () => {
  const prompted = makeSession({ id: 'prompted', lastUserPromptAt: 300 });
  const background = makeSession({ id: 'background', lastUserPromptAt: 200, lastTurnCompletedAt: 500, backgroundTaskCount: 1 });
  expect([background, prompted].sort(compareSidebarCompletion).map(s => s.id)).toEqual(['prompted', 'background']);
  expect([{ ...background, status: 'busy' as const, backgroundTaskCount: 0 }, prompted].sort(compareSidebarCompletion).map(s => s.id)).toEqual(['prompted', 'background']);
  expect([{ ...background, backgroundTaskCount: 0, lastTurnCompletedAt: 600 }, prompted].sort(compareSidebarCompletion).map(s => s.id)).toEqual(['background', 'prompted']);
  expect([{ ...background, backgroundServiceCount: 1 }, prompted].sort(compareSidebarCompletion).map(s => s.id)).toEqual(['background', 'prompted']);
});

function makeSession(overrides: Partial<Session> = {}): Session {
  return {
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
    ...overrides,
  };
}

describe('filterInactiveChildren', () => {
  it('retains independent subsessions after completion, even without a visible parent', () => {
    const subsessions = ['parent', 'missing'].map((parentId, index) => makeSession({
      id: `subsession-${index}`, parentId, sourceChild: false, status: 'done',
    }));
    expect(filterInactiveChildren(subsessions)).toEqual(subsessions);
  });

  it('scopes pending interruption reads to their owner and activity watermark', () => {
    const read = makeSession({ id: 'a', status: 'interrupted', seen: true, timeUpdated: 100, seenTimeUpdated: 100 });
    const unread = { ...read, seen: false };
    const pending = { 'opencode:a': { timeUpdated: 100 } };
    expect(mergeSidebarSessions([unread], [read], undefined, [read], pending)[0].seen).toBe(true);
    const remote = { ...read, platform: 'r-box:opencode' };
    expect(mergeSidebarSessions([{ ...remote, seen: false }], [remote], undefined, [remote], pending)[0].seen).toBe(false);
    expect(mergeSidebarSessions([{ ...unread, timeUpdated: 101 }], [read], undefined, [read], pending)[0].seen).toBe(false);
    const busy = { ...read, status: 'busy' as const };
    expect(mergeSidebarSessions([unread], [busy], undefined, [busy], pending)[0].seen).toBe(false);
  });

  it('drops a child whose parent is not in the list', () => {
    const sessions = [
      makeSession({ id: 'top' }),
      makeSession({ id: 'orphan', parentId: 'missing-parent', sourceChild: true }),
    ];
    expect(filterInactiveChildren(sessions).map((s) => s.id)).toEqual(['top']);
  });

  it('drops a completed child even when its parent is present', () => {
    const sessions = [
      makeSession({ id: 'parent' }),
      makeSession({ id: 'child', parentId: 'parent', sourceChild: true }),
    ];
    expect(filterInactiveChildren(sessions).map((s) => s.id)).toEqual(['parent']);
  });

  it('keeps the currently-open session even if it is an orphan child', () => {
    const sessions = [
      makeSession({ id: 'top' }),
      makeSession({ id: 'open', parentId: 'missing-parent', sourceChild: true }),
    ];
    expect(filterInactiveChildren(sessions, 'open').map((s) => s.id)).toEqual(['top', 'open']);
  });

  it('keeps an orphan child while it is active, drops it once done', () => {
    const active = [
      makeSession({ id: 'top' }),
      makeSession({ id: 'busy', parentId: 'missing', sourceChild: true, status: 'busy' }),
      makeSession({ id: 'prompt', parentId: 'missing', sourceChild: true, status: 'done', pendingPermission: true }),
      makeSession({ id: 'gone', parentId: 'missing', sourceChild: true, status: 'done' }),
    ];
    expect(filterInactiveChildren(active).map((s) => s.id)).toEqual(['top', 'busy', 'prompt']);
  });
});

describe('computeSidebarHash', () => {
  it('tracks creator identity and machine scope', () => {
    const row = makeSession();
    const creator = { platform: 'opencode', sessionId: 'ocm_parent', createdAt: 1 };
    const hash = computeSidebarHash([{ ...row, creator }]);
    expect(hash).not.toBe(computeSidebarHash([row]));
    expect(hash).not.toBe(computeSidebarHash([{ ...row, creator: { ...creator, platform: 'remote:opencode' } }]));
    expect(hash).not.toBe(computeSidebarHash([{ ...row, creator: { ...creator, sessionId: 'ocm_other' } }]));
  });
  it('tracks parent links and native agent classification', () => {
    const row = makeSession();
    const child = { ...row, parentId: 'parent' };
    expect(computeSidebarHash([row])).not.toBe(computeSidebarHash([child]));
    expect(computeSidebarHash([child])).not.toBe(computeSidebarHash([{ ...child, sourceChild: true }]));
  });
  it('tracks snooze deadlines separately from archives', () => {
    const row = makeSession({ archived: true });
    expect(computeSidebarHash([row])).not.toBe(computeSidebarHash([{ ...row, snoozedUntil: 123 }]));
    expect(computeSidebarHash([{ ...row, snoozedUntil: 123 }])).not.toBe(computeSidebarHash([{ ...row, snoozedUntil: 456 }]));
  });

  it('changes when timeUpdated changes (so the page invalidates correctly)', () => {
    const a = computeSidebarHash([makeSession({ id: 'a', timeUpdated: 1 })]);
    const b = computeSidebarHash([makeSession({ id: 'a', timeUpdated: 2 })]);
    expect(a).not.toBe(b);
  });

});

describe('pickNextSessionAfterArchive', () => {
  describe('recent (flat) view', () => {
    it('picks the row directly below the archived session', () => {
      const sessions = [
        makeSession({ id: 'a' }),
        makeSession({ id: 'b' }),
        makeSession({ id: 'c' }),
      ];
      expect(pickNextSessionAfterArchive(sessions, 'b')?.id).toBe('c');
    });

    it('falls back to the row above when the archived session is last', () => {
      const sessions = [
        makeSession({ id: 'a' }),
        makeSession({ id: 'b' }),
        makeSession({ id: 'c' }),
      ];
      expect(pickNextSessionAfterArchive(sessions, 'c')?.id).toBe('b');
    });

    it('opens the first row when a filter hides the archived session', () => {
      const sessions = [makeSession({ id: 'a' }), makeSession({ id: 'b' })];
      expect(pickNextSessionAfterArchive(sessions, 'hidden')?.id).toBe('a');
    });
  });

});

describe('resolveOpenSession', () => {
  it('returns the session from the fetched list without fetching', async () => {
    const open = makeSession({ id: 'open' });
    const fetchById = vi.fn();
    const res = await resolveOpenSession({
      id: 'open',
      fetched: [makeSession({ id: 'other' }), open],
      cached: null,
      fetchById,
    });
    expect(res.session).toBe(open);
    expect(res.cache).toBeNull();
    expect(fetchById).not.toHaveBeenCalled();
  });

  it('fetches by id when the open session is missing from the list (the bug)', async () => {
    // Regression: an open session older than the recent window / past the
    // backend limit is absent from `fetched`, so it must be fetched by id.
    const recovered = makeSession({ id: 'old' });
    const fetchById = vi.fn().mockResolvedValue(recovered);
    const res = await resolveOpenSession({
      id: 'old',
      fetched: [makeSession({ id: 'recent' })],
      cached: null,
      fetchById,
    });
    expect(fetchById).toHaveBeenCalledOnce();
    expect(fetchById).toHaveBeenCalledWith('old');
    expect(res.session).toBe(recovered);
    expect(res.cache).toBe(recovered); // cached for next poll
  });

  it('reuses the cache instead of re-fetching on subsequent polls', async () => {
    const cached = makeSession({ id: 'old' });
    const fetchById = vi.fn();
    const res = await resolveOpenSession({
      id: 'old',
      fetched: [makeSession({ id: 'recent' })],
      cached,
      fetchById,
    });
    expect(fetchById).not.toHaveBeenCalled();
    expect(res.session).toBe(cached);
    expect(res.cache).toBe(cached);
  });

  it('does not fetch the new-session sentinel', async () => {
    const fetchById = vi.fn();
    const res = await resolveOpenSession({
      id: 'new',
      fetched: [],
      cached: null,
      fetchById,
    });
    expect(res.session).toBeUndefined();
    expect(fetchById).not.toHaveBeenCalled();
  });

});

describe('mergeSidebarSessions', () => {

  it('lets the poll status win over a store busy, and keeps seen sticky', () => {
    const current = [makeSession({ id: 'a', status: 'busy', seen: true })];
    const next = [makeSession({ id: 'a', status: 'done', seen: false })];
    const merged = mergeSidebarSessions(next, current, undefined);
    expect(merged[0].status).toBe('done');
    expect(merged[0].seen).toBe(true);
  });

});
