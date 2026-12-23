import { useEffect, useMemo, useState } from 'react';
import { useParams } from 'react-router-dom';
import { api, sharedExportMarkdownUrl, type SharedConversation } from '../lib/api';
import { OcmanRuntimeProvider } from '../components/OcmanRuntimeProvider';
import { AssistantThread } from '../components/AssistantThread';
import { ExternalImageConsentContext } from '../lib/externalImageContext';
import { ErrorBoundary } from '../components/ErrorBoundary';
import { Button } from '../components/Control';
import { PrintCollapseContext } from '../lib/printCollapseContext';
import './SharedConversationView.css';
import { mergeRelayChunks, readRelayShare, relayKeyFromFragment, relayPollMs } from '../lib/relayShare';
import type { ArtifactShare } from '../lib/artifactShare';
import { ArtifactShareView } from './ArtifactShareView';
import { withDeadline } from '../lib/coalescedRefresh';
import { ConversationViewContext } from '../lib/conversationView';
import { useIsPrinting } from '../lib/useIsPrinting';

type LoadState =
  | { status: 'loading' }
  | { status: 'error'; message: string }
  | { status: 'ready'; data: SharedConversation }
  | { status: 'artifact'; data: ArtifactShare };

/** Polls a visible relay share into state, returning its cleanup. */
function pollRelayShare(token: string, key: string, signal: AbortSignal, setState: (s: LoadState) => void): () => void {
  let current: SharedConversation | null = null;
  let next = 0;
  let inFlight = false;
  const poll = async () => {
    if (signal.aborted || document.hidden || inFlight) return;
    inFlight = true;
    try {
      const result = await withDeadline(15_000, (readSignal) => readRelayShare(token, key, next, readSignal), signal);
      if (signal.aborted) return;
      if (result.artifact) {
        // Artifact shares are written once; nothing to poll for.
        window.clearInterval(timer);
        document.removeEventListener('visibilitychange', poll);
        setState({ status: 'artifact', data: result.artifact });
        return;
      }
      if (result.chunks.length > 0) {
        current = mergeRelayChunks(current, result.chunks);
        next = result.last + 1;
      }
      if (current) setState({ status: 'ready', data: current });
    } catch (err) {
      if (signal.aborted || err instanceof DOMException && err.name === 'AbortError') return;
      setState({ status: 'error', message: 'Failed to load or decrypt the shared conversation.' });
    } finally {
      inFlight = false;
    }
  };
  const timer = window.setInterval(() => void poll(), relayPollMs);
  document.addEventListener('visibilitychange', poll);
  void poll();
  return () => { window.clearInterval(timer); document.removeEventListener('visibilitychange', poll); };
}

/** Everything the viewer shows before (or instead of) a conversation. */
function SharedStatus({ state }: { state: Exclude<LoadState, { status: 'ready' }> }) {
  if (state.status === 'artifact') return <ArtifactShareView artifact={state.data} />;
  if (state.status === 'loading') {
    return (
      <div className="oc-shared-view" data-testid="shared-loading">
        <div className="oc-shared-loading">Loading shared conversation…</div>
      </div>
    );
  }
  return (
    <div className="oc-shared-view">
      <div className="oc-shared-error" role="alert" data-testid="shared-error">
        {state.message}
      </div>
    </div>
  );
}

function pageTitle(state: LoadState): string {
  if (state.status === 'artifact') return `${state.data.title} · Shared artifact`;
  const title = state.status === 'ready' ? state.data.session?.title?.trim() : '';
  return title ? `${title} · Shared conversation` : 'Shared conversation';
}

function useShareView(state: LoadState, relay: boolean, collapseTools: boolean) {
  const sharedView = relay && state.status === 'ready' ? state.data.view : undefined;
  const isPrinting = useIsPrinting();
  return useMemo(() => {
    const view = { ...sharedView, collapseAgentActivity: true };
    // The reader can include tool output in print without changing the on-screen view.
    if (isPrinting && !collapseTools && sharedView?.showToolDetails === false) {
      return { ...view, showToolDetails: true };
    }
    return view;
  }, [isPrinting, collapseTools, sharedView]);
}

/**
 * SharedConversationView is the public, read-only rendering of a shared
 * conversation. It is mounted OUTSIDE the auth gate and the app chrome,
 * so it works for visitors who aren't logged into ocman — the share
 * token in the URL is the only credential.
 *
 * It reuses the same OcmanRuntimeProvider + AssistantThread rendering
 * pipeline as the authenticated session view, but with no composer and
 * no live updates: `canSend` is false and there's no SSE stream. A
 * print stylesheet (SharedConversationView.css) hides the toolbar so
 * the browser's "Save as PDF" produces a clean document.
 */
export function SharedConversationView({ relay = false }: { relay?: boolean }) {
  const { token } = useParams<{ token: string }>();
  const [state, setState] = useState<LoadState>(
    token ? { status: 'loading' } : { status: 'error', message: 'Missing share token.' },
  );
  // Default to collapsed tool outputs so the printed PDF stays compact;
  // the reader can expand everything via the toolbar checkbox.
  const [collapseTools, setCollapseTools] = useState(true);
  const view = useShareView(state, relay, collapseTools);

  useEffect(() => {
    if (!token) return;
    const controller = new AbortController();
    if (relay) {
      const key = relayKeyFromFragment();
      if (!key) {
        queueMicrotask(() => setState({ status: 'error', message: 'Missing share decryption key.' }));
        return;
      }
      const stopPolling = pollRelayShare(token, key, controller.signal, setState);
      return () => {
        stopPolling();
        controller.abort();
      };
    }
    // setState calls below run inside async callbacks (not synchronously
    // in the effect body), which is the supported pattern for
    // synchronizing with an external data source.
    api
      .sharedConversation(token, controller.signal)
      .then((data) => setState({ status: 'ready', data }))
      .catch((err) => {
        if (err instanceof DOMException && err.name === 'AbortError') return;
        const message =
          err instanceof Error && /404|not found/i.test(err.message)
            ? 'This share link is no longer available. It may have been revoked or expired.'
            : 'Failed to load the shared conversation.';
        setState({ status: 'error', message });
      });
    return () => controller.abort();
  }, [relay, token]);

  useEffect(() => {
    document.title = pageTitle(state);
  }, [state]);

  if (state.status !== 'ready') return <SharedStatus state={state} />;

  const { session, messages, parts } = state.data;
  const title = session?.title?.trim() || 'Shared conversation';

  return (
    <div
      className={`oc-shared-view${collapseTools ? ' oc-collapse-tools' : ''}`}
      data-testid="shared-conversation"
    >
      <header className="oc-shared-header">
        <div className="oc-shared-title-block">
          <h1 className="oc-shared-title">{title}</h1>
          <span className="oc-shared-badge">read-only</span>
        </div>
        <div className="oc-shared-toolbar">
          <label className="oc-shared-toggle" data-testid="shared-collapse-tools">
            <input
              type="checkbox"
              checked={collapseTools}
              onChange={(e) => setCollapseTools(e.target.checked)}
            />
            Collapse tool outputs
          </label>
          {!relay && <a
            className="oc-button oc-button--default oc-button--normal"
            href={token ? sharedExportMarkdownUrl(token) : '#'}
            download
            data-testid="shared-download-md"
          >
            Download Markdown
          </a>}
          {relay && (
            <a
              className="oc-button oc-button--default oc-button--normal"
              href={`http://127.0.0.1:8228/import-share?url=${encodeURIComponent(window.location.href)}`}
              data-testid="shared-fork-local"
            >
              Fork in local ocman
            </a>
          )}
          <Button
            type="button"
            onClick={() => window.print()}
            data-testid="shared-print-pdf"
          >
            Print / Save as PDF
          </Button>
        </div>
      </header>

      <main className="oc-shared-thread">
        <ErrorBoundary name="shared:thread" inline resetKey={session?.id ?? token ?? ''}>
          <ConversationViewContext.Provider value={view}>
            <PrintCollapseContext.Provider value={collapseTools}>
              <OcmanRuntimeProvider
                key={session?.id ?? token}
                messages={messages}
                parts={parts}
                sessionId={session?.id ?? ''}
                canSend={false}
                projectDirectory={session?.directory}
              >
                <ExternalImageConsentContext.Provider value={false}><AssistantThread /></ExternalImageConsentContext.Provider>
              </OcmanRuntimeProvider>
            </PrintCollapseContext.Provider>
          </ConversationViewContext.Provider>
        </ErrorBoundary>
      </main>
    </div>
  );
}
