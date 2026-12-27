import { useContext, useState } from 'react';
import { LaunchPlatformContext } from './launchPlatform';
import { postHandle, UpstreamApiError, type LaunchAction } from '../../lib/upstreamApi';
import { useApiStore } from '../../lib/apiStore';
import { DropdownMenu, DropdownMenuTrigger, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator } from '../DropdownMenu';
import './LaunchSplitButton.css';

interface LaunchSplitButtonProps {
  /** Undefined disables every launch (the active session is unresolved). */
  directory: string | undefined;
  remoteId: string;
  remote: string;
  repository?: { host: string; repo: string };
  type: 'pr' | 'issue';
  number: number;
  crossFork: boolean;
  /** Open or draft; the PR fix actions need it. */
  open?: boolean;
}

type Mode = 'session' | 'worktree';

const PR_FIXES: { action: LaunchAction; label: string }[] = [
  { action: 'feedback', label: 'Address feedback' },
  { action: 'checks', label: 'Fix failing checks' },
  { action: 'conflicts', label: 'Resolve conflicts' },
];

/**
 * LaunchSplitButton renders the launch control of a PR or issue:
 *
 *   [ Handle in new session ▾ ]      issue
 *     └─ Handle in new worktree
 *
 *   [ Review in worktree ▾ ]         PR
 *     ├─ Review in new session
 *     ├─ Address feedback in worktree
 *     ├─ Fix failing checks in worktree
 *     └─ Resolve conflicts in worktree
 *
 * PR work needs the PR's branch, so it defaults to a worktree. The server
 * reuses a checkout that already holds the branch, hence no "new". A closed
 * PR's branch may be gone, so it defaults to a session and offers no fixes.
 *
 * On worktree-mode for a cross-fork PR, the server returns 409
 * `requires_fetch`; we surface a confirmation dialog and re-post
 * with fetchHead=true on Confirm.
 */
export function LaunchSplitButton({
  directory,
  remoteId,
  remote,
  repository,
  type,
  number,
  crossFork,
  open = true,
}: LaunchSplitButtonProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [launched, setLaunched] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [confirmFetch, setConfirmFetch] = useState<null | { fetchTarget: string }>(null);
  const seedNewSession = useApiStore((s) => s.seedNewSession);
  const platform = useContext(LaunchPlatformContext);

  // Track the mode/action to retry with after a cross-fork fetch confirm.
  const [pendingAction, setPendingAction] = useState<LaunchAction>('handle');

  const disabled = busy || !directory;
  const isPR = type === 'pr';
  const mainAction: LaunchAction = isPR ? 'review' : 'handle';
  const mainLabel = isPR ? 'Review' : 'Handle';
  const mainMode: Mode = isPR && open ? 'worktree' : 'session';
  const otherMode: Mode = mainMode === 'session' ? 'worktree' : 'session';
  const where = (mode: Mode) => (isPR && mode === 'worktree' ? 'in worktree' : `in new ${mode}`);
  const fetchHint = (mode: Mode) =>
    crossFork && mode === 'worktree' && <span className="oc-upstream-launch-hint"> (fetches PR ref)</span>;

  const run = async (mode: Mode, action: LaunchAction, fetchHead = false) => {
    if (!directory) return;
    setBusy(true);
    setError(null);
    setLaunched(false);
    setMenuOpen(false);
    setPendingAction(action);
    try {
      const res = await postHandle({
        dir: directory,
        remoteId,
        remote,
        ...(repository ? { repository } : {}),
        type,
        number,
        mode,
        action,
        fetchHead,
        ...(platform ? { platform } : {}),
      });
      // For session mode the user stays put; seed the new session into the
      // sidebar list so it shows up immediately instead of waiting for the
      // next 3 s poll. Worktree launches appear through the existing session UI.
      if (mode === 'session' && res.childSessionId) {
        seedNewSession(res.childSessionId, directory, res.platform, `${type} #${number}`, res.remoteId);
      }
      if (res.promptError) setError(res.promptError);
      // Brief "Launched" confirmation so the user knows the request landed.
      setLaunched(true);
      window.setTimeout(() => setLaunched(false), 2000);
    } catch (err) {
      if (err instanceof UpstreamApiError && err.envelope?.error.code === 'requires_fetch') {
        const ft = err.envelope.error.fetchTarget ?? '';
        setConfirmFetch({ fetchTarget: ft });
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setBusy(false);
    }
  };

  // A PR that closed while the dialog was open no longer takes fixes.
  if (confirmFetch && (open || pendingAction === 'review')) {
    return (
      <div className="oc-upstream-launch oc-upstream-launch-confirm">
        <p>
          This PR is from a fork. Fetch <code>pull/{number}/head</code> into{' '}
          <code>{confirmFetch.fetchTarget}</code> and create a worktree?
        </p>
        <div className="oc-upstream-launch-confirm-buttons">
          <button
            type="button"
            disabled={disabled}
            onClick={() => {
              setConfirmFetch(null);
              void run('worktree', pendingAction, true);
            }}
            data-testid="launch-confirm-fetch"
          >
            Confirm
          </button>
          <button type="button" disabled={busy} onClick={() => setConfirmFetch(null)}>
            Cancel
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="oc-upstream-launch" data-testid="launch-split-button">
      <button
        type="button"
        className="oc-upstream-launch-main"
        disabled={disabled}
        onClick={() => void run(mainMode, mainAction)}
        data-testid="launch-default"
      >
        {busy ? 'Launching…' : launched ? 'Launched ✓' : `${mainLabel} ${where(mainMode)}`}
      </button>
      <DropdownMenu open={menuOpen} onOpenChange={setMenuOpen}>
        <DropdownMenuTrigger
          className="oc-upstream-launch-chevron"
          disabled={disabled}
          title="More launch options"
          aria-label="More launch options"
          data-testid="launch-menu-toggle"
        >
          ▾
        </DropdownMenuTrigger>
        <DropdownMenuContent data-testid="launch-menu">
          <DropdownMenuItem
            disabled={disabled}
            onSelect={() => void run(otherMode, mainAction)}
            data-testid={`launch-${otherMode}`}
          >
            {mainLabel} {where(otherMode)}
            {fetchHint(otherMode)}
          </DropdownMenuItem>
          {isPR && open && (
            <>
              <DropdownMenuSeparator />
              {PR_FIXES.map(({ action, label }) => (
                <DropdownMenuItem
                  key={action}
                  disabled={disabled}
                  onSelect={() => void run(mainMode, action)}
                  data-testid={`launch-${action}`}
                >
                  {label} {where(mainMode)}
                  {fetchHint(mainMode)}
                </DropdownMenuItem>
              ))}
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      {error && (
        <div className="oc-upstream-launch-error" role="alert">
          {error}
        </div>
      )}
    </div>
  );
}
