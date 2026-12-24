import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { lazyComponent } from './lazyComponent';
import { ErrorBoundary } from './ErrorBoundary';
import type { TermWindow } from '../lib/api';
import { api } from '../lib/api';
import { remoteLog } from '../lib/remoteLog';
import { withDeadline } from '../lib/coalescedRefresh';
import { readStorage, writeStorage } from '../lib/storage';
import './SessionTerminalDock.css';
import { useIsPhone } from '../lib/useIsPhone';
import { PhoneTerminalAccess } from './PhoneTerminalAccess';

// xterm loads with the first open terminal.
const TerminalPane = lazyComponent(() => import('./TerminalPane').then((m) => m.TerminalPane), 'Loading terminal…');

const MIN_HEIGHT = 120;
const MAX_HEIGHT = 700;
const DEFAULT_HEIGHT = 280;
const HEIGHT_STORAGE_KEY = 'ocman.terminalDock.height';
const TITLE_POLL_MS = 3000;
const sessionsWithOpenDock = new Set<string>();

interface SessionTerminalDockProps {
  /** Ocman session or prepared draft ID for remembering desktop dock visibility. */
  sessionId?: string;
  /** Whether tmux is available on the host. */
  tmuxAvailable: boolean;
  /**
   * The OpenCode session's working directory. All terminal windows for
   * this dock live in the single `ocman` tmux session and are tracked
   * by this directory; the backend owns session/window management.
   */
  directory: string | undefined;
  /**
   * Owning machine id of the session. When set (and not 'local'),
   * terminal windows are created/listed/attached on that remote host.
   */
  remoteId?: string;
}

/** The numeric tab index from a window name (`ocman-<hash>-<n>` -> `n`). */
function tabIndex(window: string): string {
  const m = /-(\d+)$/.exec(window);
  return m ? m[1] : window;
}

/**
 * tabLabel is the display text for a tab: the live title (running
 * command / program-set pane title) when present, otherwise the tab
 * number. Long titles are truncated by CSS, not here.
 */
function tabLabel(win: TermWindow): string {
  return win.title.trim() || tabIndex(win.name);
}

function readStoredHeight(): number {
  const raw = Number(readStorage(HEIGHT_STORAGE_KEY));
  if (!Number.isFinite(raw) || raw <= 0) return DEFAULT_HEIGHT;
  return Math.min(MAX_HEIGHT, Math.max(MIN_HEIGHT, raw));
}

/**
 * SessionTerminalDock renders a horizontal "Terminal" toggle centered
 * below the conversation. Opening it reveals a resizable panel with a
 * tab row — one tab per dedicated tmux terminal window for this
 * session's directory — plus a "+" to add terminals. Each tab attaches
 * an xterm.js terminal to its window; closing a tab kills the window.
 *
 * The desktop dock remembers visibility between visits to a session.
 * Windows are rediscovered from tmux when the dock mounts.
 */
export function SessionTerminalDock(props: SessionTerminalDockProps) {
  const phone = useIsPhone();
  if (!phone) return <TerminalDock {...props} />;
  if (!props.tmuxAvailable || !props.directory) return null;
  return <PhoneTerminalAccess><TerminalDock {...props} fullscreen /></PhoneTerminalAccess>;
}

function TerminalDock({ sessionId, tmuxAvailable, directory, remoteId, fullscreen = false }: SessionTerminalDockProps & { fullscreen?: boolean }) {
  const [openMode, setOpenMode] = useState<'closed' | 'open' | 'restoring'>(() => {
    if (fullscreen) return 'open';
    return sessionId && sessionsWithOpenDock.has(sessionId) ? 'restoring' : 'closed';
  });
  const open = openMode === 'open';
  const keepDiscovering = openMode !== 'closed';
  useEffect(() => {
    if (!sessionId || fullscreen) return;
    if (keepDiscovering) sessionsWithOpenDock.add(sessionId);
    else sessionsWithOpenDock.delete(sessionId);
  }, [fullscreen, keepDiscovering, sessionId]);

  const [height, setHeight] = useState(readStoredHeight);
  const dragRef = useRef<{ startY: number; startHeight: number } | null>(null);

  const [windows, setWindows] = useState<TermWindow[]>([]);
  const [discoveredGeneration, setDiscoveredGeneration] = useState<number | null>(null);
  const discoveryGeneration = useRef(0);
  const [active, setActive] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // A terminal can be mounted whenever tmux is available and we have a
  // directory to scope windows to. The backend owns the ocman session.
  const canOpen = useMemo(
    () => tmuxAvailable && !!directory,
    [tmuxAvailable, directory],
  );

  // Rediscover live terminal windows whenever a directory is available
  // so the strip shows tabs even while collapsed. While the panel is
  // open we also poll on an interval so tab titles track the running
  // command / program-set pane title. Does NOT auto-create — the first
  // window is created when the user opens the panel or clicks a tab/"+".
  useEffect(() => {
    // Without tmux the dock renders nothing, so there is nothing to list.
    if (!directory || !tmuxAvailable) {
      // eslint-disable-next-line react-hooks/set-state-in-effect -- drops tabs of a terminal source that went away; the dock renders nothing meanwhile
      setWindows([]);
      setActive(null);
      return;
    }
    const generation = ++discoveryGeneration.current;
    let cancelled = false;
    let request = 0;
    let controller: AbortController | undefined;
    const refresh = async () => {
      if (document.hidden || controller && !controller.signal.aborted) return;
      const current = ++request;
      const readController = new AbortController();
      controller = readController;
      try {
        const { windows: live } = await withDeadline(15_000, (signal) => api.term.listWindows(directory, remoteId, signal), readController.signal);
        if (cancelled || current !== request || document.hidden) return;
        setOpenMode((mode) => {
          if (mode !== 'restoring') return mode;
          return live.length > 0 ? 'open' : 'closed';
        });
        setWindows((previous) => {
          if (previous.length > 0 && live.length === 0) setOpenMode('closed');
          return live;
        });
        setDiscoveredGeneration(generation);
        setActive((prev) =>
          prev && live.some((w) => w.name === prev) ? prev : live[0]?.name ?? null,
        );
      } catch (e) {
        if (!cancelled && current === request) remoteLog.error('terminal: listing windows failed', e);
      } finally {
        if (controller === readController) controller = undefined;
      }
    };
    void refresh();
    // Retry a pending restore and keep titles current for an open panel.
    const id = keepDiscovering ? window.setInterval(refresh, TITLE_POLL_MS) : undefined;
    const onVisibility = () => {
      if (document.hidden) { request += 1; controller?.abort(); setDiscoveredGeneration(null); }
      else void refresh();
    };
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      document.removeEventListener('visibilitychange', onVisibility);
      cancelled = true;
      controller?.abort();
      discoveryGeneration.current += 1;
      if (id !== undefined) window.clearInterval(id);
    };
  }, [directory, keepDiscovering, remoteId, tmuxAvailable]);

  // Opening the panel with no terminals yet creates the first one. The
  // in-flight guard is a ref, not `busy`: depending on `busy` re-ran this
  // effect as soon as it set it, cancelling its own request and leaving
  // the panel stuck on "Loading…".
  const creatingRef = useRef(false);
  useEffect(() => {
    if (openMode !== 'open' || document.hidden || !directory || !tmuxAvailable || discoveredGeneration !== discoveryGeneration.current || windows.length > 0 || creatingRef.current) return;
    let cancelled = false;
    (async () => {
      creatingRef.current = true;
      setBusy(true);
      try {
        const { window } = await api.term.createWindow(directory, remoteId);
        if (cancelled) return;
        setWindows([{ name: window, title: '' }]);
        setActive(window);
      } catch (e) {
        if (!cancelled) remoteLog.error('terminal: create window failed', e);
      } finally {
        creatingRef.current = false;
        setBusy(false);
      }
    })();
    return () => { cancelled = true; };
  }, [openMode, directory, windows.length, remoteId, tmuxAvailable, discoveredGeneration]);

  const handleAdd = useCallback(async () => {
    if (!directory || busy) return;
    setBusy(true);
    try {
      const { window } = await api.term.createWindow(directory, remoteId);
      setWindows((prev) =>
        prev.some((w) => w.name === window) ? prev : [...prev, { name: window, title: '' }],
      );
      setActive(window);
      setOpenMode('open');
    } catch (e) {
      remoteLog.error('terminal: create window failed', e);
    } finally {
      setBusy(false);
    }
  }, [directory, busy, remoteId]);

  // Clicking a tab selects it and ensures the panel is open.
  const handleSelect = useCallback((window: string) => {
    setActive(window);
    setOpenMode('open');
  }, []);

  const handleClose = useCallback(async (window: string) => {
    if (!directory) return;
    // Optimistically drop the tab; restore on failure.
    setWindows((prev) => {
      const next = prev.filter((w) => w.name !== window);
      if (next.length === 0) setOpenMode('closed');
      setActive((cur) => (cur === window ? next[next.length - 1]?.name ?? null : cur));
      return next;
    });
    try {
      await api.term.killWindow(directory, window, remoteId);
    } catch (e) {
      remoteLog.error('terminal: kill window failed', e);
      // Re-fetch to resync with reality.
      try {
        const { windows: live } = await api.term.listWindows(directory, remoteId);
        setWindows(live);
        setActive((cur) =>
          cur && live.some((w) => w.name === cur) ? cur : live[0]?.name ?? null,
        );
      } catch { /* leave optimistic state */ }
    }
  }, [directory, remoteId]);

  const onResizeStart = useCallback(
    (e: React.PointerEvent) => {
      e.preventDefault();
      (e.target as HTMLElement).setPointerCapture(e.pointerId);
      dragRef.current = { startY: e.clientY, startHeight: height };
    },
    [height],
  );

  const onResizeMove = useCallback((e: React.PointerEvent) => {
    const drag = dragRef.current;
    if (!drag) return;
    // Dragging up (smaller clientY) grows the panel.
    const next = Math.min(
      MAX_HEIGHT,
      Math.max(MIN_HEIGHT, drag.startHeight + (drag.startY - e.clientY)),
    );
    setHeight(next);
  }, []);

  const onResizeEnd = useCallback((e: React.PointerEvent) => {
    if (!dragRef.current) return;
    dragRef.current = null;
    (e.target as HTMLElement).releasePointerCapture(e.pointerId);
    // If storage is unavailable the height just won't persist.
    writeStorage(HEIGHT_STORAGE_KEY, String(height));
  }, [height]);

  if (!canOpen) return null;

  return (
    <div className="oc-term-dock" data-testid="terminal-dock">
      {open && !fullscreen && (
        <div
          className="oc-term-dock-resizer"
          role="separator"
          aria-orientation="horizontal"
          aria-label="Resize terminal"
          onPointerDown={onResizeStart}
          onPointerMove={onResizeMove}
          onPointerUp={onResizeEnd}
        />
      )}
      {/* Tab strip: Terminal | {tab} x | {tab} x | +
          Sits above the terminal pane when open; collapses to just this
          row when closed. */}
      <div className="oc-term-dock-strip" role="tablist" aria-label="Terminals">
        {!fullscreen && <button
          type="button"
          className={`oc-term-dock-tab${open ? ' active' : ''}`}
          onClick={() => setOpenMode(open ? 'closed' : 'open')}
          title={open ? 'Hide terminal' : 'Show terminal'}
          aria-expanded={open}
        >
          <i className="bi bi-terminal" aria-hidden="true" />
          <span>Terminal</span>
        </button>}
        {windows.map((win) => (
          <div
            key={win.name}
            className={`oc-term-dock-tabitem${open && win.name === active ? ' active' : ''}`}
          >
            <button
              type="button"
              role="tab"
              aria-selected={open && win.name === active}
              className="oc-term-dock-tabbtn"
              onClick={() => handleSelect(win.name)}
              title={win.title || win.name}
            >
              <i className="bi bi-terminal-fill oc-term-dock-tabicon" aria-hidden="true" />
              <span className="oc-term-dock-tablabel">{tabLabel(win)}</span>
            </button>
            <button
              type="button"
              className="oc-term-dock-tabclose"
              onClick={() => { void handleClose(win.name); }}
              title={`Close terminal ${tabLabel(win)}`}
              aria-label={`Close terminal ${tabLabel(win)}`}
            >
              <i className="bi bi-x" aria-hidden="true" />
            </button>
          </div>
        ))}
        <button
          type="button"
          className="oc-term-dock-tabadd"
          onClick={() => { void handleAdd(); }}
          disabled={busy}
          title="New terminal"
          aria-label="New terminal"
        >
          <i className="bi bi-plus" aria-hidden="true" />
        </button>
      </div>
      {(open || fullscreen) && (
        <div className="oc-term-dock-panel" style={fullscreen ? undefined : { height }}>
          {active && directory ? (
            <ErrorBoundary
              name="terminal:pane"
              inline
              resetKey={`${directory}:${active}`}
            >
              <TerminalPane
                key={`${directory}:${active}`}
                dir={directory}
                window={active}
                remoteId={remoteId}
              />
            </ErrorBoundary>
          ) : (
            <div className="oc-term-dock-empty">
              {busy ? 'Loading…' : 'No terminals'}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
