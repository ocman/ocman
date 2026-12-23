// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { refreshBackendDrafts, useBackendConversationDrafts } from './backendConversationDrafts';
import { getDraft, resetDraftTextsForTests, saveDraft } from './composerDraft';
import { pendingDraftHydration, trackDraftHydration, useDraftHydration } from './draftHydration';
import { getConversationDraft, hydrateDrafts, rememberConversationDraft, useNewConversationDrafts } from './newConversationDrafts';
import { migrateSessionBrowserState, resetSessionIdentityStateForTests } from './sessionIdentityState';
import { transact } from './draftDb';

function forgetMemory() {
  resetDraftTextsForTests();
  useNewConversationDrafts.setState({ drafts: [], starts: {}, saveErrors: {} });
}
const stored = () => transact(['texts', 'drafts'], 'readonly', () => true);

beforeEach(() => { localStorage.clear(); forgetMemory(); resetSessionIdentityStateForTests(); });
afterEach(() => { vi.unstubAllGlobals(); useBackendConversationDrafts.setState({ drafts: {} }); });

/** Hydration that starts only when released, as after a WebKit hang. */
function holdHydration() {
  let release = () => {};
  const settled = trackDraftHydration(new Promise<void>((resolve) => { release = resolve; }).then(hydrateDrafts));
  return () => { release(); return settled; };
}

it('settles after success and after failure', async () => {
  expect(pendingDraftHydration()).toBeUndefined();
  const failed = trackDraftHydration(Promise.reject(new Error('no database')));
  expect(useDraftHydration.getState().pending).toBe(true);
  expect(pendingDraftHydration()).toBe(failed);
  await failed;
  expect(pendingDraftHydration()).toBeUndefined();
});

it('does not import a server draft over a local one it has not read yet', async () => {
  const id = 'ocm_00000000-0000-4000-8000-000000000001';
  rememberConversationDraft({ draftId: id, directory: '/repo', model: 'local/model' });
  saveDraft(id, 'Local text');
  await stored();
  forgetMemory();
  vi.stubGlobal('fetch', vi.fn(async () => Response.json([{ id, phase: 'draft', steps: {}, createdAt: 1,
    metadata: { draftId: id, directory: '/repo', model: 'server/model', text: 'Server text' } }])));
  const release = holdHydration();
  const refreshed = refreshBackendDrafts();
  await release();
  await refreshed;
  expect(getConversationDraft(id)?.model).toBe('local/model');
  expect(getDraft(id)).toBe('Local text');
});

it('migrates legacy text that loads late', async () => {
  saveDraft('native-1', 'Legacy text');
  await stored();
  forgetMemory();
  const release = holdHydration();
  const migrated = migrateSessionBrowserState({ id: 'ocm_1', nativeId: 'native-1', platform: 'opencode', ownerId: 'local' } as Parameters<typeof migrateSessionBrowserState>[0]);
  await release();
  await migrated;
  expect(getDraft('ocm_1')).toBe('Legacy text');
});
