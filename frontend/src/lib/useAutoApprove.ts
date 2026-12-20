import { useEffect, useRef, useState } from 'react';
import { api } from './api';
import { useSettingsRevision } from './projectSettingsCache';

export interface UseAutoApproveOptions {
  sessionId: string;
  /** Whether the platform supports auto-approve at all. */
  capable: boolean;
}

export interface UseAutoApproveResult {
  /** Whether auto-approve is currently enabled for this session. */
  enabled: boolean;
  readable: boolean;
  ready: boolean;
  loadError: boolean;
  readOnlyReason?: string;
  retry: () => void;
  /** Error message from enabling/disabling, if any. */
  toggleError: string | null;
  /** Enable or disable auto-approve for this session. */
  setEnabled: (on: boolean) => Promise<void>;
}

/**
 * Manages per-session auto-approve enabled/disabled state.
 *
 * The hook fetches the current state from the server on mount and
 * persists changes. The actual judge logic, "checking" indicator, and
 * approval notices are all driven server-side and reflected through
 * the session reducer via `ocman.permission.checking` and
 * `ocman.permission.auto-approved` SSE events.
 */
export function useAutoApprove({
  sessionId,
  capable,
}: UseAutoApproveOptions): UseAutoApproveResult {
  const { getAutoApprove, setAutoApprove: setAutoApproveApi } = api;

  const revision = useSettingsRevision();
  const [attempt, setAttempt] = useState(0);
  const key = JSON.stringify([sessionId, revision, attempt]);
  const [value, setValue] = useState<{ sessionId: string; key?: string; state: Awaited<ReturnType<typeof getAutoApprove>> }>();
  const [failedRead, setFailedRead] = useState<string>();
  const current = capable && value?.sessionId === sessionId ? value : undefined;
  const ready = current?.key === key && !current.state.readOnlyReason;
  const loadError = capable && failedRead === key;
  const [failure, setFailure] = useState<{ sessionId: string; message: string }>();
  const lifecycle = useRef<object | null>(null);
  const activeSession = useRef<object | null>(null);
  const pending = useRef(new Set<string>());
  const retry = () => setAttempt((n) => n + 1);

  useEffect(() => {
    activeSession.current = {};
    return () => { activeSession.current = null; };
  }, [sessionId, capable]);

  // The owner resolves the default. Only an explicit user action creates an override.
  useEffect(() => {
    if (!capable || !sessionId) return;
    const token = {};
    lifecycle.current = token;
    getAutoApprove(sessionId).then((res) => {
      if (lifecycle.current === token) {
        setFailedRead(undefined);
        setValue({ sessionId, key, state: res });
      }
    }).catch(() => {
      if (lifecycle.current === token) setFailedRead(key);
    });
    return () => { lifecycle.current = null; };
  }, [sessionId, capable, getAutoApprove, key]);

  const setEnabled = async (on: boolean) => {
    if (!ready || !current || pending.current.has(sessionId)) return;
    const token = activeSession.current;
    pending.current.add(sessionId);
    setFailure(undefined);
    try {
      await setAutoApproveApi(sessionId, on, current.state);
      if (activeSession.current === token) {
        lifecycle.current = null;
        setValue({ sessionId, state: { enabled: on, overridden: true } });
        retry();
      }
    } catch (e) {
      if (activeSession.current === token) {
        setFailure({ sessionId, message: e instanceof Error ? e.message : 'Failed to update auto-approve setting' });
        retry();
      }
    } finally {
      pending.current.delete(sessionId);
    }
  };

  return { enabled: !!current?.state.enabled, readable: !!current, ready, loadError, readOnlyReason: current?.state.readOnlyReason, retry, toggleError: failure?.sessionId === sessionId ? failure.message : null, setEnabled };
}
