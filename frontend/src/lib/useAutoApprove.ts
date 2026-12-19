import { useEffect, useState } from 'react';
import { api } from './api';
import { useUiStore } from './uiStore';

export interface UseAutoApproveOptions {
  sessionId: string;
  /** Whether the platform supports auto-approve at all. */
  capable: boolean;
}

export interface UseAutoApproveResult {
  /** Whether auto-approve is currently enabled for this session. */
  enabled: boolean;
  ready: boolean;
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

  // Global default from settings — applied when no per-session override exists.
  const autoApproveDefault = useUiStore((s) => s.autoApproveDefault);

  const [value, setValue] = useState<{ sessionId: string; enabled: boolean }>();
  const ready = capable && value?.sessionId === sessionId;
  const [toggleError, setToggleError] = useState<string | null>(null);

  // The owner resolves the default. Only an explicit user action creates an override.
  useEffect(() => {
    if (!capable || !sessionId) return;
    let cancelled = false;
    getAutoApprove(sessionId).then((res) => {
      if (!cancelled) setValue({ sessionId, enabled: res.enabled });
    }).catch(() => { /* best-effort */ });
    return () => { cancelled = true; };
  }, [sessionId, capable, getAutoApprove, autoApproveDefault]);

  const setEnabled = async (on: boolean) => {
    setToggleError(null);
    try {
      await setAutoApproveApi(sessionId, on);
      setValue({ sessionId, enabled: on });
    } catch (e) {
      setToggleError(e instanceof Error ? e.message : 'Failed to update auto-approve setting');
    }
  };

  return { enabled: ready && value.enabled, ready, toggleError, setEnabled };
}
