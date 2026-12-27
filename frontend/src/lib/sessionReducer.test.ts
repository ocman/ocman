// Pure reducer for the SessionDetail page's REST loads and client actions.
// Stream folding is covered by lib/conversation/conversationReducer.test.ts.

import { describe, it, expect } from 'vitest';
import type { Message, Part, SessionDetail } from './api';
import type { QuestionItem } from './questions';

type SessionRow = SessionDetail['session'];
import {
  initialSessionView,
  reduceSessionView,
  seedDeltaOwnedFields,
  type SessionView,
} from './sessionReducer';

const SID = 'sess-1';

function makeSession(overrides: Partial<SessionRow> = {}): SessionRow {
  return {
    id: SID,
    platform: 'opencode',
    projectId: 'proj-1',
    title: 'Test session',
    directory: '/tmp/proj',
    timeCreated: 1_000,
    timeUpdated: 2_000,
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
    liveConnection: true,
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

function makeMessage(id: string, timeCreated: number, overrides: Partial<Message['data']> = {}): Message {
  return {
    id,
    sessionId: SID,
    timeCreated,
    data: { role: 'assistant', ...overrides },
  };
}

function makeTextPart(id: string, messageId: string, text: string, extra: Record<string, unknown> = {}): Part {
  return {
    id,
    messageId,
    sessionId: SID,
    data: { type: 'text', text, ...extra } as unknown as string,
  };
}


function decode(p: Part): Record<string, unknown> {
  const d = p.data as unknown;
  return typeof d === 'string' ? JSON.parse(d) as Record<string, unknown> : d as Record<string, unknown>;
}

function makeView(overrides: Partial<SessionView> = {}): SessionView {
  return {
    ...initialSessionView(SID),
    session: makeSession(),
    ...overrides,
  };
}

// Inline factory so tests don't repeat the QuestionOption shape.
function yesNoQuestion(label = 'Continue?'): QuestionItem {
  return {
    question: label,
    header: label,
    options: [
      { label: 'yes', description: '' },
      { label: 'no', description: '' },
    ],
  };
}

describe('reduceSessionView — load action', () => {

  it('drops a reconcile load whose sessionId does not match the current state', () => {
    // A stale doFetch from a previous navigation can resolve after the user
    // has already switched to a new session. Applying it wholesale would paint
    // the old session's messages into the current view and, via the cache-mirror
    // effect, corrupt the cache for the current session. The correct behaviour
    // is to return the current state unchanged and discard the stale incoming data.
    const before = makeView({
      session: makeSession({ id: 'sess-new' }),
      sessionId: 'sess-new',
      messages: [{ ...makeMessage('m-new', 2), sessionId: 'sess-new' }],
      parts: [{ ...makeTextPart('p-new', 'm-new', 'current content'), sessionId: 'sess-new' }],
    });
    const stale = makeView({
      session: makeSession({ id: 'sess-old' }),
      sessionId: 'sess-old',
      messages: [{ ...makeMessage('m-old', 1), sessionId: 'sess-old' }],
      parts: [{ ...makeTextPart('p-old', 'm-old', 'stale stream'), sessionId: 'sess-old' }],
    });

    const after = reduceSessionView(before, { type: 'load', view: stale, mode: 'reconcile' });

    // State must be unchanged — the stale load is dropped entirely.
    expect(after).toBe(before);
    expect(after.sessionId).toBe('sess-new');
    expect(after.messages.map((m) => m.id)).toEqual(['m-new']);
  });
});

describe('reduceSessionView — addNotice action', () => {
  it('includes reasoning when addNotice carries it', () => {
    const before = makeView();
    const after = reduceSessionView(before, {
      type: 'addNotice',
      notice: {
        permissionId: 'perm-3',
        permission: 'write file',
        patterns: ['*.md'],
        reasoning: 'Modifies documentation only.',
        approvedAt: 5000,
      },
    });
    const noticePart = after.parts.find((p) => p.id === 'ocman-notice-perm-3-part');
    expect(noticePart).toBeDefined();
    expect(decode(noticePart!).reasoning).toBe('Modifies documentation only.');
  });

  it('injects a notice once per permission', () => {
    const notice = { permissionId: 'perm-ai', permission: 'bash', patterns: ['make'], reasoning: 'Builds.', approvedBy: 'ai' as const, reply: 'once' as const, approvedAt: 7000 };
    const once = reduceSessionView(makeView(), { type: 'addNotice', notice });
    expect(reduceSessionView(once, { type: 'addNotice', notice })).toBe(once);
    const parts = once.parts.filter((p) => p.id === 'ocman-notice-perm-ai-part');
    expect(parts).toHaveLength(1);
    expect(decode(parts[0])).toMatchObject({ approvedBy: 'ai', reply: 'once', reasoning: 'Builds.', approvedAt: 7000 });
  });
});

// ---------------------------------------------------------------------------
// seedDeltaOwnedFields — helper used by the host hook on cache revisit
// ---------------------------------------------------------------------------
//
// Regression: "missing sections after switching sessions" (see the
// e2e in session-detail.spec.ts). When the user returns to a session
// that was streaming, the reducer is seeded from the cache. The cache
// stores parts but not the `_deltaOwnedFields` map — without
// re-seeding it, the reconcile load wipes streamed chunks the server
// DB hasn't recorded yet.

describe('seedDeltaOwnedFields', () => {

  it('handles parts whose data is a JSON-encoded string', () => {
    // The cache normalises some parts to JSON-encoded `data` fields.
    // The seeder must decode them before reading streaming fields.
    const part: Part = {
      id: 'p1',
      messageId: 'm1',
      sessionId: SID,
      data: JSON.stringify({ type: 'text', text: 'streamed' }),
    };
    const map = seedDeltaOwnedFields([part]);
    expect(map.get('p1')?.has('text')).toBe(true);
  });
});

// ---------------------------------------------------------------------------
// upsertSnapshotPart longest-wins rule (via reconcile load)
// ---------------------------------------------------------------------------

describe('reconcile load — live status fence', () => {
  // Idle triggers a refetch; a prompt sent before it returns starts a new
  // turn, and the older snapshot must not flip the live status back.
  it('keeps a status observed live after the refetch started', () => {
    const started = makeView({ session: makeSession({ status: 'done', title: 'old' }) });
    const fence = started._statusRevision ?? 0;
    const live = { ...started, session: makeSession({ status: 'busy', title: 'old' }), _statusRevision: fence + 1 };
    const incoming = makeView({ session: makeSession({ status: 'done', title: 'new' }) });
    const after = reduceSessionView(live, { type: 'load', view: incoming, mode: 'reconcile', statusRevision: fence });
    expect(after.session?.status).toBe('busy');
    expect(after.session?.title).toBe('new');
  });

});

describe('reconcile load — longest-wins for delta-owned streaming fields', () => {
  it('keeps the local value when the reconcile snapshot has shorter text', () => {
    // Simulates: cache had "1 2 3 4 5 " (delta-owned by seed). Server
    // is DB-lagging and returns "1 2 3 ". Local (longer) must win.
    const before = makeView({
      messages: [makeMessage('m1', 1)],
      parts: [makeTextPart('p1', 'm1', '1 2 3 4 5 ')],
      _deltaOwnedFields: new Map([['p1', new Set(['text'])]]),
    });
    const incoming = makeView({
      messages: [makeMessage('m1', 1)],
      parts: [makeTextPart('p1', 'm1', '1 2 3 ')],
    });
    const after = reduceSessionView(before, { type: 'load', view: incoming, mode: 'reconcile' });
    expect(decode(after.parts[0]).text).toBe('1 2 3 4 5 ');
  });

  it('keeps the local value when the snapshot omits the streaming field entirely', () => {
    // Defensive: a snapshot that doesn't return `text` at all (e.g.
    // because the part shape changed) must not blank the local value.
    const before = makeView({
      messages: [makeMessage('m1', 1)],
      parts: [makeTextPart('p1', 'm1', '1 2 3 4 5 ')],
      _deltaOwnedFields: new Map([['p1', new Set(['text'])]]),
    });
    const incoming = makeView({
      messages: [makeMessage('m1', 1)],
      // Part with no `text` field at all.
      parts: [{ id: 'p1', messageId: 'm1', sessionId: SID, data: { type: 'text' } as unknown as string }],
    });
    const after = reduceSessionView(before, { type: 'load', view: incoming, mode: 'reconcile' });
    expect(decode(after.parts[0]).text).toBe('1 2 3 4 5 ');
  });

});

// regression: navigating A -> B while a reverse-sync listPermissions
// call is in flight used to inject A's prompt into B, disabling B's
// composer behind a dialog that could never be answered. The reducer
// now drops a permission that belongs to another session, while still
// accepting prompts bubbled up from the page session's subagents.
describe('setPendingPermission session guard', () => {
  const perm = (sessionId: string) => ({
    permissionId: 'perm-1',
    permission: 'Bash command',
    patterns: [],
    sessionId,
    askedAt: 1_000,
  });

  it('accepts a legacy permission with no sessionId', () => {
    const next = reduceSessionView(initialSessionView(SID), {
      type: 'setPendingPermission',
      permission: perm(''),
    });
    expect(next.pendingPermission?.permissionId).toBe('perm-1');
  });

  it('drops a permission belonging to another session', () => {
    const state = initialSessionView(SID);
    const next = reduceSessionView(state, {
      type: 'setPendingPermission',
      permission: perm('sess-other'),
    });
    expect(next).toBe(state);
    expect(next.pendingPermission).toBeNull();
  });

});

describe('setPendingQuestion', () => {
  const question = (sessionID: string, requestId = 'q-1') => ({ requestId, sessionID, questions: [yesNoQuestion()] });

  it('ignores another session, the same request and empty questions', () => {
    const state = initialSessionView(SID);
    expect(reduceSessionView(state, { type: 'setPendingQuestion', question: question('sess-other') })).toBe(state);
    expect(reduceSessionView(state, { type: 'setPendingQuestion', question: { ...question(SID), requestId: '' } })).toBe(state);
    expect(reduceSessionView(state, { type: 'setPendingQuestion', question: { ...question(SID), questions: [] } })).toBe(state);
    const shown = reduceSessionView(state, { type: 'setPendingQuestion', question: question(SID) });
    expect(reduceSessionView(shown, { type: 'setPendingQuestion', question: question(SID) })).toBe(shown);
    const next = reduceSessionView(shown, { type: 'setPendingQuestion', question: question(SID, 'q-2') });
    expect(next.pendingQuestion?.requestId).toBe('q-2');
  });
});

describe('patchSession', () => {
  it('patches loaded metadata only', () => {
    const empty = initialSessionView(SID);
    expect(reduceSessionView(empty, { type: 'patchSession', patch: { title: 'x' } })).toBe(empty);
    expect(reduceSessionView(makeView(), { type: 'patchSession', patch: { title: 'x' } }).session?.title).toBe('x');
  });
});

// convertMessages caches by message and part identity, so a read that brings
// nothing new must not hand it new objects.
describe('reconcile load — unchanged content', () => {
  // A REST read always parses fresh objects; part data arrives as JSON text.
  const read = (lastText = 'live') => {
    const json = JSON.stringify({
      messages: [makeMessage('m1', 1, { tokens: { input: 1, output: 2 } as Message['data']['tokens'] }), makeMessage('m2', 2)],
      parts: [
        { ...makeTextPart('p1', 'm1', ''), data: JSON.stringify({ type: 'text', text: 'done' }) },
        { ...makeTextPart('p2', 'm2', ''), data: JSON.stringify({ type: 'text', text: lastText }) },
      ],
      session: makeSession(),
    });
    return makeView(JSON.parse(json) as Partial<SessionView>);
  };
  const reconcile = (state: SessionView, view: SessionView) => reduceSessionView(state, { type: 'load', view, mode: 'reconcile' });
  const loaded = () => reconcile(makeView({ _deltaOwnedFields: new Map([['p2', new Set(['text'])]]) }), read());

  it('returns the same state for an identical read', () => {
    const before = reconcile(loaded(), read());
    expect(reconcile(before, read())).toBe(before);
  });

  it('replaces only the part that changed', () => {
    const before = reconcile(loaded(), read());
    const after = reconcile(before, read('live and longer'));
    expect(after).not.toBe(before);
    expect(after.messages).toBe(before.messages);
    expect(after.session).toBe(before.session);
    expect(after.parts[0]).toBe(before.parts[0]);
    expect(decode(after.parts[1]).text).toBe('live and longer');
  });

  it('replaces only the message that changed', () => {
    const before = reconcile(loaded(), read());
    const incoming = read();
    incoming.messages[1] = { ...incoming.messages[1], data: { role: 'assistant', finish: 'stop' } };
    const after = reconcile(before, incoming);
    expect(after.messages[0]).toBe(before.messages[0]);
    expect(after.messages[1].data.finish).toBe('stop');
    expect(after.parts).toBe(before.parts);
  });
});
