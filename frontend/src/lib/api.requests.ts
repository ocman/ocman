import { record as recordPerf, templatePath } from './perfRing';
import { isBackendDown, isBackendMonitored, markBackendReachable, markBackendUnreachable, onOutageEnd, probeBackend, reportNetworkFailure } from './backendStatus';
import { outsideDeadline } from './coalescedRefresh';
import { reportConnectionDrop } from './pageResume';
import { messageBody, MessageTooLargeError } from './sendRefused';

export class AuthError extends Error {
  constructor(message = 'unauthorized') {
    super(message);
    this.name = 'AuthError';
  }
}

type AuthErrorHandler = (err: AuthError) => void;
let onAuthError: AuthErrorHandler = () => {};

export function registerAuthErrorHandler(handler: AuthErrorHandler): AuthErrorHandler {
  const previous = onAuthError;
  onAuthError = handler;
  return previous;
}

export class BackendUnavailableError extends Error {
  constructor(message = 'Backend is not responding. Check that ocman is running, then reload the page.', cause?: unknown) {
    super(message, { cause });
    this.name = 'BackendUnavailableError';
  }
}

export class APIError extends Error {
  readonly status: number;
  readonly conversationError?: string;
  /** Finds this failure in the server log. */
  readonly requestId?: string;
  constructor(message: string, status: number, conversationError?: string, requestId?: string) {
    super(message);
    this.name = 'APIError';
    this.status = status;
    this.conversationError = conversationError;
    this.requestId = requestId;
  }
}

export function isHistorySyncing(err: unknown): boolean {
  // Older hubs sent the same condition as an untyped 503.
  return err instanceof APIError && err.status === 503 && (err.conversationError === 'history-syncing' ||
    err.message.trim() === 'platforms: conversation history unavailable: history is still syncing; retry to load this conversation');
}

function toBackendError(err: unknown, stage: 'connect' | 'response'): unknown {
  // Cancellation is control flow, not a connection failure.
  if (err instanceof DOMException && err.name === 'AbortError') return err;
  if (err instanceof TypeError || err instanceof SyntaxError ||
      (err instanceof DOMException && ['SyntaxError', 'NetworkError'].includes(err.name))) {
    return new BackendUnavailableError(stage === 'connect'
      ? 'Could not connect to ocman. Check your connection and that ocman is running, then retry.'
      : 'Received an invalid response from ocman. The request could not be confirmed. Reload the page; if this continues, check ocman and any reverse proxy.', err);
  }
  return err;
}

/** Runs until `start`'s callback is called, or rejects like fetch does on cancellation. `start` returns its cleanup. */
function cancellable(signal: AbortSignal | null | undefined, start: (done: () => void) => () => void): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) return reject(signal.reason as Error);
    const finish = () => {
      signal?.removeEventListener('abort', abort);
      stop();
    };
    const abort = () => { finish(); reject(signal!.reason as Error); };
    const stop = start(() => { finish(); resolve(); });
    signal?.addEventListener('abort', abort, { once: true });
  });
}

/** Waits for the current outage to end, if there is one. */
async function outageEnd(signal?: AbortSignal | null): Promise<void> {
  if (isBackendDown()) await outsideDeadline(signal, () => cancellable(signal, onOutageEnd));
}

/**
 * Called when a request failed in a way an outage could explain. Returns true
 * once a read should be repeated because the backend was down and is back.
 * Writes never wait: the user must see at once that an action did not happen.
 */
async function waitOutOutage(isRead: boolean, signal?: AbortSignal | null): Promise<boolean> {
  if (!isBackendMonitored()) return false;
  const alive = probeBackend();
  if (!isRead) return false;
  // Cancelling the read does not stop the probe, which others share.
  await cancellable(signal, (done) => {
    void alive.then(done);
    return () => {};
  });
  if (await alive) return false;
  await outageEnd(signal);
  return true;
}

// Forge endpoints can return their own 502/504 envelopes. Share connection
// error handling without interpreting those statuses as an ocman outage.
export async function fetchResponse(input: string, init?: RequestInit, reportGatewayStatus = false): Promise<Response> {
  const isRead = ['GET', 'HEAD'].includes(init?.method ?? 'GET');
  for (;;) {
    // Without an outage, send in the same tick: callers rely on it.
    if (isRead && isBackendDown()) await outageEnd(init?.signal);
    let resp: Response;
    try {
      resp = await fetch(input, init);
    } catch (err) {
      const mapped = toBackendError(err, 'connect');
      if (mapped instanceof BackendUnavailableError) {
        if (!isBackendMonitored()) reportNetworkFailure(mapped.message);
        reportConnectionDrop();
        if (await waitOutOutage(isRead, init?.signal)) continue;
      }
      throw mapped;
    }
    if (isBackendMonitored() && resp.status >= 500) {
      // The endpoint itself may have failed; only the probe can tell.
      if (await waitOutOutage(isRead, init?.signal)) continue;
    } else if (reportGatewayStatus && (resp.status === 502 || resp.status === 504)) markBackendUnreachable(statusLine(resp));
    else markBackendReachable();
    return resp;
  }
}

export function apiFetch(input: string, init?: RequestInit): Promise<Response> {
  return fetchResponse(input, init, true);
}

export async function readJSON<T>(resp: Response): Promise<T> {
  try {
    return await resp.json() as T;
  } catch (err) {
    throw toBackendError(err, 'response');
  }
}

function statusLine(resp: Response): string {
  return `HTTP ${resp.status} ${resp.statusText}`.trim();
}

export function raiseAuthError(message = 'unauthorized'): AuthError {
  const err = new AuthError(message);
  onAuthError(err);
  return err;
}

export async function raiseForUnauthorized(resp: Response): Promise<void> {
  if (resp.status !== 401) return;
  throw raiseAuthError((await resp.text().catch(() => '')) || undefined);
}

export async function throwForStatus(resp: Response): Promise<never> {
  const body = await resp.text().catch(() => '');
  if (resp.status === 401) throw raiseAuthError(body || 'unauthorized');
  const requestId = resp.headers.get('X-Ocman-Request-Id') ?? undefined;
  let message = envelopeMessage(body) ?? (body || statusLine(resp));
  // The server hides the cause here, so give the user something to quote.
  if (requestId && message.trim() === 'internal server error') message = `internal server error (reference ${requestId})`;
  throw new APIError(message, resp.status, resp.headers.get('X-Ocman-Conversation-Error') ?? undefined, requestId);
}

function envelopeMessage(body: string): string | undefined {
  try {
    const parsed = JSON.parse(body) as { error?: { message?: unknown } };
    const msg = parsed?.error?.message;
    return typeof msg === 'string' && msg !== '' ? msg : undefined;
  } catch {
    return undefined;
  }
}

export async function fetchJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  const startedAt = performance.now();
  let status = 0;
  try {
    const resp = await apiFetch(url, signal ? { signal } : undefined);
    status = resp.status;
    if (!resp.ok) await throwForStatus(resp);
    return await readJSON<T>(resp);
  } finally {
    recordPerf({ pathTemplate: templatePath(url), method: 'GET', status,
      durationMs: performance.now() - startedAt, startedAt });
  }
}

export async function postJSON<TResp, TReq = unknown>(
  url: string, body: TReq,
  // message: the body carries a message with inline images, which has a size limit.
  opts?: { message?: boolean; signal?: AbortSignal; parseJSON?: boolean; method?: 'POST' | 'PATCH' | 'PUT' | 'DELETE'; headers?: Record<string, string>; acceptStatus?: number; responseError?: (response: Response) => Promise<Error> },
): Promise<TResp> {
  const method = opts?.method ?? 'POST';
  const startedAt = performance.now();
  let status = 0;
  try {
    const hasBody = body !== undefined;
    const serialize = opts?.message ? messageBody : JSON.stringify;
    const resp = await apiFetch(url, {
      method, headers: { ...(hasBody ? { 'Content-Type': 'application/json' } : {}), ...opts?.headers },
      body: hasBody ? serialize(body) : undefined, signal: opts?.signal,
    });
    status = resp.status;
    if (!resp.ok && resp.status !== opts?.acceptStatus) {
      if (resp.status === 413 && opts?.message) throw new MessageTooLargeError();
      if (resp.status !== 401 && opts?.responseError) throw await opts.responseError(resp);
      await throwForStatus(resp);
    }
    if (opts?.parseJSON === false || resp.status === 204) return undefined as unknown as TResp;
    return await readJSON<TResp>(resp);
  } finally {
    recordPerf({ pathTemplate: templatePath(url), method, status,
      durationMs: performance.now() - startedAt, startedAt });
  }
}

export function queryString(params?: Record<string, string | number | undefined | null>): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params ?? {})) {
    if (v == null || v === '') continue;
    q.set(k, String(v));
  }
  const qs = q.toString();
  return qs ? '?' + qs : '';
}
