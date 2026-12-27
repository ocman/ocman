import type { Page } from '@playwright/test';
import type { BackendConversationDraft } from '../src/lib/backendConversationDrafts';
import type { StartSessionRequest, StartSessionResponse } from '../src/lib/api.types';

/** Read composer text or its draft identity's tombstone from the database. */
export function storedText(page: Page, id: string, store: 'texts' | 'drafts' = 'texts') {
  return page.evaluate(({ key, store }) => new Promise<{ text: string; revision: number; deleted?: boolean } | undefined>((resolve, reject) => {
    const open = indexedDB.open('ocman.drafts.v1');
    open.onerror = () => reject(open.error);
    open.onsuccess = () => {
      const db = open.result;
      const request = db.transaction(store).objectStore(store).get(key);
      request.onsuccess = () => { db.close(); resolve(request.result); };
      request.onerror = () => { db.close(); reject(request.error); };
    };
  }), { key: id, store });
}

/** Stateful draft persistence shared by browser specs; never launches an agent. */
export async function mockDraftRoutes(page: Page,
  start?: (request: StartSessionRequest, id: string) => StartSessionResponse | { setupError: string },
  retrySetup?: (request: StartSessionRequest, id: string) => StartSessionResponse,
  initialDrafts: BackendConversationDraft[] = [],
) {
  const drafts = new Map(initialDrafts.map((draft) => [draft.id, draft]));
  await page.route('**/api/session-drafts**', async (route) => {
    const request = route.request();
    const [, id, action] = new URL(request.url()).pathname.split('/').slice(2);
    if (!id) return route.fulfill({ json: [...drafts.values()] });
    const previous = drafts.get(id);
    if (request.method() === 'PUT') {
      if (!previous || previous.phase === 'draft') drafts.set(id, {
        id, metadata: request.postDataJSON(), phase: 'draft', steps: {}, createdAt: previous?.createdAt ?? Date.now(),
      });
      return route.fulfill({ status: 204 });
    }
    if (!previous) return route.fulfill({ status: 404 });
    if (request.method() === 'DELETE') {
      if (!['draft', 'discarded', 'failed', 'interrupted'].includes(previous.phase) || previous.result?.sessionId === id) return route.fulfill({ status: 409 });
      drafts.set(id, { ...previous, phase: 'discarded', metadata: { draftId: id, directory: '' }, request: undefined, result: undefined, steps: {}, error: undefined });
      return route.fulfill({ status: 204 });
    }
    if (action === 'retry-setup' && retrySetup) {
      if (!previous.setupRetryable || !previous.request) return route.fulfill({ status: 409 });
      const result = retrySetup(previous.request, id);
      drafts.set(id, { ...previous, phase: 'ready', setupRetryable: false, error: undefined, steps: { prompt: 'done' }, result });
      return route.fulfill({ status: 202 });
    }
    if (action === 'start') {
      const submitted = request.postDataJSON() as StartSessionRequest;
      try {
        const result = start?.(submitted, id);
        if (result && 'setupError' in result) {
          const accepted: BackendConversationDraft = { ...previous, request: submitted, submittedAt: Date.now(), phase: 'accepted', steps: {} };
          drafts.set(id, { ...accepted, phase: 'failed', setupRetryable: true, steps: { clone: 'error' }, error: result.setupError });
          return route.fulfill({ status: 202, json: accepted });
        }
        const accepted: BackendConversationDraft = { ...previous, request: submitted, submittedAt: Date.now(),
          phase: result ? 'ready' : 'accepted', steps: result ? { prompt: 'done' } : {}, result };
        drafts.set(id, accepted);
        return route.fulfill({ status: 202, json: accepted });
      } catch (error) {
        return route.fulfill({ status: 502, body: String(error) });
      }
    }
    return route.fulfill({ json: previous });
  });
}
