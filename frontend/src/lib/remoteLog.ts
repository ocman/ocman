// Remote logging helper.
//
// Mirrors console output to the backend via POST /api/debug/log. Designed
// for environments where the browser devtools aren't reachable (iPad,
// embedded webviews, etc.). Logs still appear in the console as usual —
// the remote copy is additive.
//
// Also installs one-time global handlers for `window.onerror` and
// `unhandledrejection` so React render errors, fetch failures, etc. show
// up in the server log without any extra call sites.

import { api } from './api';
import { templatePath } from './perfRing';

// Tells a page that is older than the server apart from a current one.
const build = typeof __OCMAN_BUILD_HASH__ === 'string' ? __OCMAN_BUILD_HASH__ : '';

type Level = 'debug' | 'info' | 'warn' | 'error';

// Serialise arbitrary values into something JSON.stringify can handle.
// Errors get flattened to { name, message, stack } so we keep the stack, plus
// the status and request ID of a failed API call.
function toSerializable(value: unknown): unknown {
  if (value instanceof Error) {
    const { status, requestId } = value as { status?: unknown; requestId?: unknown };
    return { name: value.name, message: value.message, stack: value.stack, status, requestId };
  }
  if (Array.isArray(value)) return value.map(toSerializable);
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      out[k] = toSerializable(v);
    }
    return out;
  }
  return value;
}

// A plugin chooses the rest of its path, which can hold a name of any length.
function pageTemplate(path: string): string {
  return templatePath(path.replace(/^(\/plugins\/[^/]+\/).+$/, '$1*'));
}

function send(level: Level, message: string, data?: unknown) {
  const serialisable = data === undefined ? undefined : toSerializable(data);
  // Fire-and-forget; api.debugLog already swallows fetch errors.
  void api.debugLog(level, message, serialisable, { build, page: pageTemplate(window.location.pathname) });
}

// Cancellation (an aborted fetch, Safari dropping requests when the tab is
// backgrounded) is control flow, and an unreachable backend during a
// restart is expected; neither should be reported as an error.
function errorName(data: unknown): string | undefined {
  const value = data && typeof data === 'object' && 'reason' in data ? (data as { reason: unknown }).reason : data;
  return value && typeof value === 'object' && 'name' in value ? String((value as { name: unknown }).name) : undefined;
}

export const remoteLog = {
  debug(message: string, data?: unknown) {
    console.debug(message, data);
    send('debug', message, data);
  },
  info(message: string, data?: unknown) {
    console.info(message, data);
    send('info', message, data);
  },
  warn(message: string, data?: unknown) {
    console.warn(message, data);
    send('warn', message, data);
  },
  error(message: string, data?: unknown) {
    const name = errorName(data);
    if (name === 'AbortError') {
      console.debug(message, data);
      return;
    }
    if (name === 'BackendUnavailableError') {
      remoteLog.warn(message, data);
      return;
    }
    console.error(message, data);
    send('error', message, data);
  },
};

let installed = false;

// Spec-mandated browser warning when a ResizeObserver callback mutates layout
// in the same frame; remaining notifications are delivered on the next frame.
const RESIZE_OBSERVER_LOOP_ERROR = /^ResizeObserver loop (?:completed with undelivered notifications\.|limit exceeded)$/;

// Install global error handlers. Safe to call more than once — subsequent
// calls are ignored. Call from main.tsx so it runs before the app boots.
export function installRemoteLogHandlers(): void {
  if (installed) return;
  installed = true;

  window.addEventListener('error', (event) => {
    if (event.error == null && RESIZE_OBSERVER_LOOP_ERROR.test(event.message)) {
      return;
    }
    remoteLog.error('window.onerror', {
      message: event.message,
      filename: event.filename,
      lineno: event.lineno,
      colno: event.colno,
      error: event.error,
    });
  });

  window.addEventListener('unhandledrejection', (event) => {
    remoteLog.error('unhandledrejection', {
      reason: event.reason,
    });
  });
}
