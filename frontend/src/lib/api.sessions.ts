import { apiFetch, BackendUnavailableError, fetchJSON, postJSON, queryString, raiseForUnauthorized, readJSON } from './api.requests';
import { messageBody, MessageTooLargeError, REFUSED_HEADER, SendRefusedError } from './sendRefused';
import type { AgentInfo, NewSessionTarget, PrepareSessionResponse, StartSessionRequest, StartSessionResponse,
  ResolveTargetsResponse, Session, NotifyEntry, SessionDetail, SessionChanges, SessionInfo, TaskSessionData,
  SessionModelsResponse, PermissionRule, SlashCommand, ShareLink, GlobalShareLink,
  SharedConversation, PermissionRequest, QuestionRequest } from './api.types';
import type { BackgroundTask } from './sessionBackgroundTasks';
import { sessionQueueAPI } from './api.queue';
import { snapshotJSON } from './snapshotJSON';
import type { ConversationView } from './conversationView';

// A send without a usable answer may have been delivered. Repeating the same
// request shortly after reuses its ID, so the server can recognize it.
const UNANSWERED_SEND_MS = 60_000;
const unanswered = new Map<string, { id: string; at: number }>();

function sendAttempt(url: string, body: string) {
  const now = Date.now();
  for (const [key, entry] of unanswered) if (now - entry.at > UNANSWERED_SEND_MS) unanswered.delete(key);
  const key = `${url}\n${body}`;
  // randomUUID needs a secure context, which plain HTTP on a LAN is not.
  const id = unanswered.get(key)?.id ?? Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');
  unanswered.set(key, { id, at: now });
  return { id, settle: () => { unanswered.delete(key); } };
}

export const sessionApi = {
  sessionBackgroundTasks: (sessionId: string, platform: string, signal?: AbortSignal) =>
    fetchJSON<{ count: number; tasks: BackgroundTask[] }>(`/api/session/${encodeURIComponent(sessionId)}/background${queryString({ platform })}`, signal),
  setBackgroundLifecycle: (sessionId: string, taskId: string, platform: string, lifecycle: 'task' | 'service') =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/background/${encodeURIComponent(taskId)}/lifecycle${queryString({ platform })}`, { lifecycle }, { method: 'PUT', parseJSON: false }),
  stopBackgroundTask: (sessionId: string, taskId: string, platform: string) =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/background/${encodeURIComponent(taskId)}/stop${queryString({ platform })}`, undefined, { parseJSON: false }),
  runningSessionCount: (signal?: AbortSignal) =>
    fetchJSON<{ count: number }>('/api/sessions?view=running-count', signal),
  sessions: (params?: { dir?: string; since?: number; sinceHours?: number; limit?: number; sticky?: 1; view?: 'sidebar'; origin?: string; originId?: string; offset?: number; excludePluginSessions?: 1 }, signal?: AbortSignal) =>
    (params?.view === 'sidebar' ? snapshotJSON<Session[]> : fetchJSON<Session[]>)(`/api/sessions${queryString(params)}`, signal),
  sessionsNotify: (params?: { since?: number; sinceHours?: number; limit?: number; includeDone?: 1 }, signal?: AbortSignal) =>
    snapshotJSON<NotifyEntry[]>(`/api/sessions/notify${queryString(params)}`, signal),
  // Reads preserve archives; only a navigation fetch explicitly opens a session.
  session: (id: string, limit = 50, offset = 0, signal?: AbortSignal, platform?: string, peek = true) => {
    const query = new URLSearchParams({ limit: String(limit), offset: String(offset) });
    if (platform) query.set('platform', platform);
    if (peek) query.set('peek', '1');
    return fetchJSON<SessionDetail>(`/api/session/${id}?${query.toString()}`, signal);
  },
  listShareLinks: (id: string, signal?: AbortSignal) =>
    fetchJSON<ShareLink[]>(`/api/session/${encodeURIComponent(id)}/shares`, signal),
  createShareLink: (id: string, view?: ConversationView) =>
    postJSON<ShareLink>(`/api/session/${encodeURIComponent(id)}/share`, view ? { view } : undefined),
  revokeShareLink: (id: string, token: string) =>
    postJSON<void>(`/api/session/${encodeURIComponent(id)}/share/${encodeURIComponent(token)}`, undefined, { method: 'DELETE', parseJSON: false }),
  listAllShares: (signal?: AbortSignal) => fetchJSON<GlobalShareLink[]>('/api/shares', signal),
  sharedConversation: (token: string, signal?: AbortSignal) =>
    fetchJSON<SharedConversation>(`/api/share/${encodeURIComponent(token)}`, signal),
  sessionChanges: (id: string, signal?: AbortSignal) =>
    fetchJSON<SessionChanges>(`/api/session/${encodeURIComponent(id)}/changes`, signal),
  sessionInfo: (id: string, signal?: AbortSignal, platform?: string) =>
    fetchJSON<SessionInfo>(`/api/session/${encodeURIComponent(id)}/info${queryString({ platform })}`, signal),
  sessionTasks: (sessionId: string, taskIds: string[], signal?: AbortSignal) =>
    fetchJSON<{ tasks: Record<string, TaskSessionData> }>(`/api/session/${encodeURIComponent(sessionId)}/tasks?ids=${taskIds.map(encodeURIComponent).join(',')}`, signal),
  archiveSession: (platform: string, sessionId: string, timeUpdated: number, archived = true) =>
    postJSON<{ ok: boolean }>('/api/session/archive', { platform, sessionId, timeUpdated, archived }),
  snoozeSession: (platform: string, sessionId: string, until: number) =>
    postJSON<{ ok: boolean }>('/api/session/snooze', { platform, sessionId, until }),
  markSessionSeen: (platform: string, sessionId: string, timeUpdated: number, interrupted?: boolean) =>
    postJSON<{ ok: boolean }>('/api/session/seen', { platform, sessionId, timeUpdated, ...(interrupted ? { interrupted } : {}) }),
  pinSession: (platform: string, sessionId: string, pinned: boolean) =>
    postJSON<{ ok: boolean }>('/api/session/pin', { platform, sessionId, pinned }),
  /** `refresh` skips the backend's cached list and reads the platform now. */
  sessionModels: (sessionId: string, platform?: string, refresh?: boolean) =>
    fetchJSON<SessionModelsResponse>(`/api/session/${encodeURIComponent(sessionId)}/models${queryString({ platform, refresh: refresh ? 1 : undefined })}`),
  resolveTargets: (dir: string, remoteId?: string) =>
    postJSON<ResolveTargetsResponse>('/api/sessions/resolve-targets', { dir, ...(remoteId ? { remoteId } : {}) }),
  prepareSession: (target: NewSessionTarget & { selectedOnly?: boolean; pendingClone?: boolean }, signal?: AbortSignal) =>
    postJSON<PrepareSessionResponse>('/api/sessions/prepare', target, { signal }),
  startSession: (req: StartSessionRequest) => postJSON<StartSessionResponse>('/api/sessions/start', req, { message: true }),
  createSession: async (directory: string, platform?: string, title?: string) => {
    const resp = await apiFetch('/api/sessions', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ directory, ...(platform ? { platform } : {}), ...(title ? { title } : {}) }),
    });
    if (!resp.ok) {
      await raiseForUnauthorized(resp);
      const body = (await resp.text()).trim();
      // 503 tags the auto-launch path for a directory without a live instance.
      if (resp.status === 503) {
        const err = new Error(body || 'No running platform instance for this directory.');
        (err as Error & { code?: string }).code = 'unreachable';
        throw err;
      }
      throw new Error(body || `HTTP ${resp.status}`);
    }
    return readJSON<{ id: string }>(resp);
  },
  sendMessage: async (
    sessionId: string, message: string, images?: { url: string; mime: string }[], model?: string,
    agent?: string, reasoning?: string, platform?: string,
    // Queueing is an explicit Ctrl/Cmd+Enter gesture, never inferred from status.
    queue?: boolean,
    // The user typed @btw-N references and was told they are shared.
    shareAsides?: boolean,
  ) => {
    const query = platform ? `?platform=${encodeURIComponent(platform)}` : '';
    const url = `/api/session/${encodeURIComponent(sessionId)}/message${query}`;
    const body = messageBody({ message, images, model, agent, reasoning, queue, shareAsides });
    const attempt = sendAttempt(url, body);
    const resp = await apiFetch(url, {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'Idempotency-Key': attempt.id }, body,
    });
    if (![500, 502, 503, 504].includes(resp.status)) attempt.settle();
    if (resp.status === 204) return;
    if (resp.status === 413) throw new MessageTooLargeError();
    // Before the status: a refusal is final, so it must not be retried as an outage.
    if (resp.headers.has(REFUSED_HEADER)) throw new SendRefusedError((await resp.text()).trim() || `HTTP ${resp.status}`);
    if (resp.ok || [500, 502, 503, 504].includes(resp.status)) throw new BackendUnavailableError();
    if (!resp.ok) {
      await raiseForUnauthorized(resp);
      const body = (await resp.text()).trim();
      if (resp.status === 409) {
        const err = new Error(body || 'The session is still responding to a previous prompt. Try again in a moment.');
        (err as Error & { code?: string }).code = 'busy';
        throw err;
      }
      if (resp.status === 422 && /rate.limit|would exceed your account/i.test(body)) {
        const err = new Error(body);
        (err as Error & { code?: string }).code = 'rate_limit';
        throw err;
      }
      throw new Error(body || `HTTP ${resp.status}`);
    }
  },
  ...sessionQueueAPI,
  uploadComposerAttachment: async (sessionId: string, file: File, platform?: string) => {
    const form = new FormData();
    form.append('file', file);
    const resp = await apiFetch(`/api/session/${encodeURIComponent(sessionId)}/attachment${queryString({ platform })}`, { method: 'POST', body: form });
    if (!resp.ok) {
      await raiseForUnauthorized(resp);
      const body = (await resp.text()).trim();
      throw new Error(body || `HTTP ${resp.status}`);
    }
    return readJSON<{ path: string; name: string; mime: string; size: number }>(resp);
  },
  listPermissions: (sessionId: string, platform?: string) => fetchJSON<PermissionRequest[]>(`/api/session/${encodeURIComponent(sessionId)}/permissions${queryString({ platform })}`),
  // Owner-pinned live read; absence means resolved.
  refreshPermissions: (sessionId: string, platform: string) =>
    fetchJSON<PermissionRequest[]>(`/api/session/${encodeURIComponent(sessionId)}/permissions${queryString({ refresh: 1, platform })}`),
  respondPermission: (sessionId: string, permissionId: string, reply: 'once' | 'always' | 'reject', platform?: string) =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/permissions/${encodeURIComponent(permissionId)}${queryString({ platform })}`, { reply }, { parseJSON: false }),
  getPermissionRules: (sessionId: string) => fetchJSON<{ rules: PermissionRule[]; nativeMode?: { mode: string; pending?: boolean } }>(`/api/session/${encodeURIComponent(sessionId)}/permission-rules`),
  setPermissionRules: (sessionId: string, rules: PermissionRule[]) =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/permission-rules`, { rules }, { method: 'PUT', parseJSON: false }),
  setNativePermissionMode: (sessionId: string, nativeMode: 'default' | 'auto') =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/native-permission-mode`, { mode: nativeMode }, { method: 'PUT', parseJSON: false }),
  listQuestions: (sessionId: string, platform?: string) => fetchJSON<QuestionRequest[]>(`/api/session/${encodeURIComponent(sessionId)}/questions${queryString({ platform })}`),
  respondQuestion: (sessionId: string, requestId: string, answers: string[][]) =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/questions/${encodeURIComponent(requestId)}`, { answers }, { parseJSON: false }),
  rejectQuestion: (sessionId: string, requestId: string) =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/questions/${encodeURIComponent(requestId)}/reject`, undefined, { parseJSON: false }),
  abortSession: (sessionId: string) => postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/abort`, undefined, { parseJSON: false }),
  revertSession: (sessionId: string, messageID: string) => postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/revert`, { messageID }, { parseJSON: false }),
  unrevertSession: (sessionId: string) => postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/unrevert`, undefined, { parseJSON: false }),
  compactSession: (sessionId: string, providerID: string, modelID: string) =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/compact`, { providerID, modelID }, { parseJSON: false }),
  forkSession: (sessionId: string, messageID?: string) => postJSON<{ id: string }>(`/api/session/${encodeURIComponent(sessionId)}/fork`, { messageID: messageID ?? '' }),
  moveSession: (sessionId: string, directory: string) => postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/move`, { directory }, { parseJSON: false }),
  commands: (sessionId: string, signal?: AbortSignal, platform?: string) =>
    fetchJSON<SlashCommand[]>(`/api/session/${encodeURIComponent(sessionId)}/commands${queryString({ platform })}`, signal),
  agents: (sessionId: string, signal?: AbortSignal, platform?: string) =>
    fetchJSON<AgentInfo[]>(`/api/session/${encodeURIComponent(sessionId)}/agents${queryString({ platform })}`, signal),
  executeCommand: (sessionId: string, command: string, args: string, model?: string, agent?: string) =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/command`, { command, arguments: args, model, agent }, { parseJSON: false }),
  restartOpencode: (sessionId: string, options: { all?: boolean; force?: boolean; confirmed?: boolean } = {}): Promise<{ restarted?: number; confirmationRequired?: boolean; busySessions?: string[] }> => {
    const query = new URLSearchParams();
    if (options.all) query.set('all', 'true');
    if (options.force) query.set('force', 'true');
    if (options.confirmed) query.set('confirmed', 'true');
    const suffix = query.size ? `?${query}` : '';
    return postJSON(`/api/session/${encodeURIComponent(sessionId)}/restart-opencode${suffix}`, undefined);
  },
  reloadOpencode: (sessionId: string, platform: string): Promise<void> =>
    postJSON(`/api/session/${encodeURIComponent(sessionId)}/reload-opencode${queryString({ platform })}`, undefined),
  runShell: (sessionId: string, command: string, agent?: string) =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/shell`, { command, agent }, { parseJSON: false }),
  renameSession: (sessionId: string, title: string) =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}`, { title }, { method: 'PATCH', parseJSON: false }),
  getAutoApprove: (sessionId: string) => fetchJSON<{ enabled: boolean; overridden: boolean; readOnlyReason?: string }>(`/api/session/${encodeURIComponent(sessionId)}/auto-approve`),
  setAutoApprove: (sessionId: string, enabled: boolean, expected?: { enabled: boolean; overridden: boolean }): Promise<void> =>
    postJSON<void>(`/api/session/${encodeURIComponent(sessionId)}/auto-approve`, { enabled, ...(expected && { expected }) }, { parseJSON: false }),
};
