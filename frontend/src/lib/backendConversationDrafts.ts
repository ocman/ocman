import { SendRefusedError } from './sendRefused';
import { replaceEqualDeep } from '@tanstack/react-query';
import { create } from 'zustand';
import { APIError, fetchJSON, postJSON } from './api.requests';
import type { StartSessionResponse } from './api.types';
import type { DurableStartRequest } from '../pages/session-detail/newConversationSubmission';
import { forgetConversationDraft, getConversationDraft, rememberConversationDraft, selectionsKey, useNewConversationDrafts, type ConversationDraft } from './newConversationDrafts';
import { newSessionPath } from './newSessionPath';
import { discardDraft, getDraft, saveDraft, subscribeDraftTexts } from './composerDraft';
import { publishDraftChange, transact } from './draftDb';
import { pendingDraftHydration } from './draftHydration';
import { remoteLog } from './remoteLog';
import type { StartSteps } from '../pages/session-detail/LaunchSetup';

export interface BackendConversationDraft {
  id: string;
  metadata: ConversationDraft & { text?: string };
  phase: 'draft' | 'accepted' | 'starting' | 'ready' | 'failed' | 'interrupted' | 'discarded' | 'delivering';
  request?: DurableStartRequest;
  result?: StartSessionResponse;
  steps: StartSteps;
  error?: string;
  createdAt: number;
  submittedAt?: number;
  revision?: string;
  archived?: boolean;
  errorVersion?: number;
  errorAcknowledged?: boolean;
  setupRetryable?: boolean;
  /** Session this one was opened from; set at creation and never editable. */
  parentSessionId?: string;
}

export const useBackendConversationDrafts = create<{
  drafts: Record<string, BackendConversationDraft>; saveErrors: Record<string, string>;
  conflicts: Record<string, boolean>; recovered: Record<string, number>;
  recoveryTargets: Record<string, BackendConversationDraft['metadata']>;
}>(() => ({ drafts: {}, saveErrors: {}, conflicts: {}, recovered: {}, recoveryTargets: {} }));
export const isBackendDraft = (id?: string) => !!id && /^ocm_[0-9a-f-]{36}$/.test(id);
let reading: Promise<void> | undefined;
// Completed list reads. An unchanged draft keeps its object, so identity alone
// does not show that a newer list confirmed it.
let listReads = 0;
let syncing = false;
const syncDeferred = new Set<string>();

export function refreshBackendDrafts(): Promise<void> {
  if (reading) return reading;
  const started = useBackendConversationDrafts.getState().drafts;
  const load = () => fetchJSON<BackendConversationDraft[]>('/api/session-drafts');
  // Importing server drafts before the local ones are known would overwrite them.
  return reading = (pendingDraftHydration()?.then(load) ?? load()).then((drafts) => {
    syncing = true;
    try {
      const previous = useBackendConversationDrafts.getState().drafts;
      const next = Object.fromEntries(drafts.map((draft) => [draft.id,
        draft.phase === 'ready' && previous[draft.id]?.phase === 'ready' && previous[draft.id]?.request ? { ...previous[draft.id], archived: draft.archived }
          : draft.phase === 'draft' && previous[draft.id] ? { ...draft, revision: previous[draft.id].revision } : draft]));
      // A list captured before an acknowledgement cannot erase that save.
      for (const [id, draft] of Object.entries(previous)) if (draft !== started[id]) next[id] = draft;
      listReads++;
      // Every read parses new objects. Keep the known ones while nothing changed,
      // so a poll does not make the sidebar derive its rows again.
      useBackendConversationDrafts.setState({ drafts: replaceEqualDeep(previous, next) });
      for (const draft of Object.values(next)) {
        if (draft.phase === 'discarded') { if (getConversationDraft(draft.id)) void forgetConversationDraft(draft.id); continue; }
        if (draft.phase !== 'ready' && !getConversationDraft(draft.id)) {
          rememberConversationDraft({ ...draft.metadata, draftId: draft.id, createdAt: draft.createdAt });
          if (draft.phase === 'draft' && draft.metadata.text && !getDraft(draft.id)) saveDraft(draft.id, draft.metadata.text);
        }
      }
    } finally { syncing = false; }
  }).finally(() => { reading = undefined; const ids = [...syncDeferred]; syncDeferred.clear(); syncDrafts(ids); });
}

const saves = new Map<string, Promise<void>>();
export function persistBackendDraft(id: string): Promise<void> {
  const draft = getConversationDraft(id);
  if (!draft || !isBackendDraft(id)) return Promise.resolve();
  const snapshot = { ...draft, text: getDraft(id) };
  const previous = saves.get(id) ?? Promise.resolve();
  const save = previous.catch(() => {}).then(() => writeBackendDraft(id, snapshot));
  saves.set(id, save);
  void save.finally(() => { if (saves.get(id) === save) saves.delete(id); }).catch(() => {});
  return save;
}

async function writeBackendDraft(id: string, snapshot: ConversationDraft & { text: string }) {
  const { drafts, recoveryTargets, conflicts } = useBackendConversationDrafts.getState();
  if (drafts[id] && drafts[id].phase !== 'draft') return;
  if (recoveryTargets[id]) throw new Error('Wait for the recovered draft route before saving.');
  if (conflicts[id]) throw new Error('Resolve the draft conflict before saving.');
  try {
    const headers = { 'If-Match': drafts[id]?.revision ?? '' };
    const saved = await postJSON<BackendConversationDraft>(`/api/session-drafts/${encodeURIComponent(id)}`, snapshot, { method: 'PUT', headers });
    useBackendConversationDrafts.setState((state) => {
      if (state.drafts[id] && state.drafts[id].phase !== 'draft') return state;
      const saveErrors = { ...state.saveErrors }; delete saveErrors[id];
      return { drafts: saved ? { ...state.drafts, [id]: saved } : state.drafts,
        saveErrors, conflicts: state.conflicts[id] ? { ...state.conflicts, [id]: false } : state.conflicts };
    });
  } catch (error) {
    useBackendConversationDrafts.setState((state) => {
      const current = state.drafts[id];
      if (current && current.phase !== 'draft') return state;
      return { saveErrors: { ...state.saveErrors, [id]: error instanceof Error ? error.message : String(error) },
        conflicts: { ...state.conflicts, [id]: error instanceof APIError && error.status === 409 } };
    });
    throw error;
  }
}

/** Save an empty draft linked to its parent. The browser imports it when opened. */
export function createChildDraft(target: { directory: string; remoteId: string; platform: string; parentSessionId: string }) {
  return postJSON<BackendConversationDraft>('/api/session-drafts', target);
}

/** Inspect without adopting the peer revision or mutating the local editor. */
export async function loadBackendDraftConflict(id: string, signal?: AbortSignal) {
  await saves.get(id)?.catch(() => {});
  return fetchJSON<BackendConversationDraft>(`/api/session-drafts/${encodeURIComponent(id)}`, signal);
}

/** Restore a link's saved snapshot only when there are no divergent browser edits. */
export async function recoverLinkedDraft(server: BackendConversationDraft): Promise<boolean> {
  const { id, metadata } = server;
  const local = getConversationDraft(id);
  const text = getDraft(id);
  if ((local || text) && text !== (metadata.text ?? '')) return false;
  if (local && !sameDraftSettings(local, { ...metadata, draftId: id })) return false;
  if (local) {
    // The browser already has this snapshot. Adopting its backend revision
    // is a read, not a local discard that invalidates a peer's pending save.
    adoptDraftRevision(id, server);
    return true;
  }
  await resolveBackendDraftConflict(id, server, 'server');
  return true;
}

function adoptDraftRevision(id: string, server: BackendConversationDraft, recoverTarget = false) {
  useBackendConversationDrafts.setState((state) => {
    const saveErrors = { ...state.saveErrors }; delete saveErrors[id];
    return { drafts: { ...state.drafts, [id]: server }, saveErrors, conflicts: { ...state.conflicts, [id]: false },
      recoveryTargets: recoverTarget ? { ...state.recoveryTargets, [id]: { ...server.metadata, draftId: id } } : state.recoveryTargets };
  });
}

function sameDraftSettings(a: ConversationDraft, b: ConversationDraft) {
  return newSessionPath(a) === newSessionPath(b) && selectionsKey(a) === selectionsKey(b)
    && a.clone?.url === b.clone?.url && a.clone?.source.directory === b.clone?.source.directory
    && a.clone?.source.remoteId === b.clone?.source.remoteId;
}

export async function resolveBackendDraftConflict(id: string, server: BackendConversationDraft, choice: 'local' | 'server') {
  await saves.get(id)?.catch(() => {});
  if (server.id !== id || server.phase !== 'draft') throw new Error('This conversation is no longer an editable draft. Reopen it to recover its current state.');
  // Only an explicit choice may advance this editor's base revision.
  syncing = true;
  try {
    adoptDraftRevision(id, server, choice === 'server');
    if (choice === 'server') {
      rememberConversationDraft({ title: undefined, platform: undefined, remoteId: undefined, model: undefined, agent: undefined,
        reasoning: undefined, target: undefined, permissionMode: undefined, clone: undefined, ...server.metadata, draftId: id, createdAt: server.createdAt });
      discardDraft(id);
      saveDraft(id, server.metadata.text ?? '');
      useBackendConversationDrafts.setState((state) => ({ recovered: { ...state.recovered, [id]: (state.recovered[id] ?? 0) + 1 } }));
    } else if (!getConversationDraft(id)) {
      // Text recovered independently of its metadata keeps the saved target.
      rememberConversationDraft({ ...server.metadata, draftId: id, createdAt: server.createdAt });
    }
  } finally { syncing = false; }
  if (choice === 'local') await persistBackendDraft(id);
}

export function applyBackendStartProgress(id: string, step: string, value: string) {
  const record = useBackendConversationDrafts.getState().drafts[id];
  if (!record) return;
  useBackendConversationDrafts.setState((state) => ({ drafts: { ...state.drafts,
    [id]: { ...record, steps: { ...record.steps, [step]: value } } } }));
}

export async function fetchBackendDraft(id: string) {
  if (!isBackendDraft(id)) return;
  const previous = useBackendConversationDrafts.getState().drafts[id];
  const startedAt = listReads;
  const draft = await fetchJSON<BackendConversationDraft>(`/api/session-drafts/${encodeURIComponent(id)}`);
  useBackendConversationDrafts.setState((state) => {
    // A save or another read completed while this request was in flight.
    // Ready list reads omit the request, result and steps, so a newer list
    // record of the same finished setup takes them from this read and keeps the rest.
    const current = state.drafts[id];
    if (current !== previous || current && listReads !== startedAt) {
      if (draft.phase !== 'ready' || current?.phase !== 'ready' || current.result || !draft.result) return state;
      return { drafts: { ...state.drafts, [id]: { ...current, request: draft.request, result: draft.result, steps: { ...draft.steps, ...current.steps } } } };
    }
    return { drafts: { ...state.drafts, [id]: draft.phase === 'draft' && previous ? { ...draft, revision: previous.revision } : draft } };
  });
}

export async function discardBackendDraft(id: string, afterCommit?: () => void) {
  if (isBackendDraft(id)) await postJSON<void>(`/api/session-drafts/${encodeURIComponent(id)}`, undefined, { method: 'DELETE', parseJSON: false });
  await forgetConversationDraft(id, afterCommit);
}

export async function archiveBackendDraft(id: string) {
  const before = useBackendConversationDrafts.getState().drafts[id];
  await postJSON<void>(`/api/session-drafts/${encodeURIComponent(id)}/archive`, undefined, { parseJSON: false });
  useBackendConversationDrafts.setState((state) => {
    const current = state.drafts[id];
    return { drafts: { ...state.drafts, [id]: { ...current, archived: true,
      errorAcknowledged: current.errorVersion === before.errorVersion && current.error === before.error } } };
  });
}

export function shouldArchiveBackendDraft(record?: BackendConversationDraft) {
  return !!record && record.phase !== 'draft' && !(['failed', 'interrupted'].includes(record.phase) && record.result?.sessionId !== record.id);
}

export async function acceptBackendDraft(id: string, request: DurableStartRequest) {
  // Admission stores the complete payload independently of draft autosaves.
  const draft = await postJSON<BackendConversationDraft>(`/api/session-drafts/${encodeURIComponent(id)}/start`, request, { message: true });
  useBackendConversationDrafts.setState((state) => {
    const saveErrors = { ...state.saveErrors }; delete saveErrors[id];
    const conflicts = { ...state.conflicts }; delete conflicts[id];
    return { drafts: { ...state.drafts, [id]: draft }, saveErrors, conflicts };
  });
}

export async function queueBackendDraft(id: string, request: NonNullable<DurableStartRequest['send']>) {
  // An uncertain queue acknowledgement must not enter Composer's automatic retry loop.
  try { await postJSON<void>(`/api/session-drafts/${encodeURIComponent(id)}/messages`, request, { message: true, parseJSON: false }); }
  catch (error) {
    if (error instanceof SendRefusedError) throw error; // definitely not queued
    throw new Error(error instanceof Error ? error.message : String(error), { cause: error });
  }
}

/** Retire only pre-launch metadata. The same identity keeps its next composer text. */
export async function retireBackendDraft(id: string) {
  await transact(['drafts'], 'readwrite', (tx) => tx.put('drafts', id, { draftId: id, directory: '', deleted: true, launched: true }));
  useNewConversationDrafts.setState((state) => ({ drafts: state.drafts.filter((draft) => draft.draftId !== id) }));
  publishDraftChange({ drafts: [id] });
}

// IndexedDB remains the offline composer cache. Server drafts own the lifecycle.
function syncDrafts(ids: string[]) {
  if (syncing) return;
  if (reading) { ids.forEach((id) => syncDeferred.add(id)); return; }
  for (const id of ids) {
    const phase = useBackendConversationDrafts.getState().drafts[id]?.phase;
    if (isBackendDraft(id) && (!phase || phase === 'draft') && !useBackendConversationDrafts.getState().saveErrors[id] && !useBackendConversationDrafts.getState().recoveryTargets[id]) void persistBackendDraft(id).catch((error) => remoteLog.error('Could not save backend draft', error));
  }
}
export function subscribeBackendDraftSync() {
  const snapshots = () => new Map(useNewConversationDrafts.getState().drafts.map((draft) =>
    [draft.draftId, JSON.stringify({ ...draft, text: getDraft(draft.draftId) })]));
  let previous = snapshots();
  const changed = () => {
    const current = snapshots();
    const ids = [...current].filter(([id, snapshot]) => snapshot !== previous.get(id)).map(([id]) => id);
    previous = current;
    syncDrafts(ids);
  };
  const metadata = useNewConversationDrafts.subscribe((state, previous) => { if (state.drafts !== previous.drafts) changed(); });
  const texts = subscribeDraftTexts(changed);
  return () => { metadata(); texts(); };
}
