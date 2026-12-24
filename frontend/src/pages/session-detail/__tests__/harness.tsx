// @vitest-environment jsdom
//
// Test harness for SessionDetail integration tests. Renders the page
// inside a MemoryRouter, replaces useApiStore's actions with vi
// spies, stubs api.* module-level functions, replaces EventSource,
// and short-circuits the hooks that talk to the network outside the
// store (useCapabilities, useTmux, useGitInfo). The harness keeps a
// reference to the most recently constructed FakeEventSource so
// tests can dispatch SSE events.
//
// Module mocks are installed once at module-load via `vi.mock`
// (auto-hoisted by vitest). Each test then mutates the shared
// `mockState` to control the per-test return values; this avoids
// the cost of `vi.resetModules()` + re-importing the entire React
// tree before every test, which on CI ran each mount past the
// async-util timeout.

import { vi } from 'vitest';
vi.mock('../../../lib/draftStartClaims', () => ({ readDraftStart: async () => undefined }));
import { useEffect } from 'react';
import { render, type RenderResult } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ConfirmProvider } from '../../../components/ConfirmDialog';
import { MemoryRouter, Route, Routes, useNavigate, useParams } from 'react-router-dom';
import type {
  Session,
  SessionDetail as SessionDetailPayload,
  AgentInfo,
  PlatformCapabilities,
  SessionInfo,
  SessionChanges,
} from '../../../lib/api';
import type { OceEvent } from '../../../lib/conversation/events';
import { oceEnvelope, streamSessionId } from '../../../test/oce';

/**
 * Minimal FakeEventSource that records every constructed instance so
 * tests can drive `addEventListener` callbacks. Only the bits the
 * page actually uses are implemented.
 */
export class FakeEventSource {
  static OPEN = 1 as const;
  static CONNECTING = 0 as const;
  static CLOSED = 2 as const;
  static instances: FakeEventSource[] = [];

  url: string;
  readyState: number = FakeEventSource.CONNECTING;
  withCredentials = false;
  onopen: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;

  private listeners = new Map<string, Set<(ev: MessageEvent) => unknown>>();
  closed = false;

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(type: string, listener: (ev: MessageEvent) => unknown) {
    if (!this.listeners.has(type)) this.listeners.set(type, new Set());
    this.listeners.get(type)!.add(listener);
  }

  removeEventListener(type: string, listener: (ev: MessageEvent) => unknown) {
    this.listeners.get(type)?.delete(listener);
  }

  /** Simulate the upstream opening the stream. */
  open() {
    this.readyState = FakeEventSource.OPEN;
    this.onopen?.(new Event('open'));
  }

  /** Dispatch a typed SSE event (matches addEventListener('foo', …)). */
  emit(type: string, data: unknown) {
    const payload = typeof data === 'string' ? data : JSON.stringify(data);
    const ev = new MessageEvent(type, { data: payload });
    this.listeners.get(type)?.forEach((l) => l(ev));
  }

  /** Dispatch one conversation event envelope for this stream's session. */
  emitOce(event: OceEvent, opts?: { sessionId?: string; epoch?: string; seq?: number }) {
    this.emit('oce', oceEnvelope(opts?.sessionId ?? streamSessionId(this.url), event, opts));
  }

  /** Dispatch a generic onmessage event. */
  emitMessage(data: unknown) {
    const payload = typeof data === 'string' ? data : JSON.stringify(data);
    const ev = new MessageEvent('message', { data: payload });
    this.onmessage?.(ev);
  }

  close() {
    this.closed = true;
    this.readyState = FakeEventSource.CLOSED;
  }

  static latest(): FakeEventSource | undefined {
    return FakeEventSource.instances[FakeEventSource.instances.length - 1];
  }

  static reset() {
    FakeEventSource.instances.length = 0;
  }
}

// Install fake EventSource + ResizeObserver on globalThis so the
// module mocks below (and the real component code) see them when
// the page first imports. These globals are set in module scope so
// they're in place before any vi.mock factory runs.
(globalThis as unknown as { EventSource: typeof FakeEventSource }).EventSource = FakeEventSource;
if (typeof (globalThis as unknown as { ResizeObserver?: unknown }).ResizeObserver === 'undefined') {
  class StubResizeObserver {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  (globalThis as unknown as { ResizeObserver: typeof StubResizeObserver }).ResizeObserver = StubResizeObserver;
}

/** Default capabilities — full live OpenCode adapter. */
export function fullCaps(): PlatformCapabilities {
  return {
    composer: true,
    handoff: { supported: true, queueSwitch: true, interruptRestart: false, deltaHistory: true, maxHistoryBytes: 64000 },
    respondPermission: true,
    respondQuestion: true,
    abort: true,
    compact: true,
    fork: true,
    move: true,
    events: true,
    agentCatalog: true,
    modelCatalog: true,
    slashCommands: true,
    shellExec: true,
    fileChanges: true,
    sessionInfo: true,
    liveConnectionHint: '',
    autoApprove: true,
    permissionRules: true,
  };
}

/**
 * Per-test mutable state read by the module-scoped mocks. Tests
 * adjust these via `renderSessionPage(opts)`; the mock factories
 * read them at call time so behaviour can change between tests
 * without re-importing the page.
 */
const mockState: {
  caps: PlatformCapabilities;
  apiStub: ReturnType<typeof makeApiStub>;
  assistantThreadCrashMessage: string | null;
  assistantThreadCrashCount: number;
  sessionInfo: SessionInfo | null;
  sessionChanges?: SessionChanges;
  tmuxAvailable: boolean;
  realAssistantThread: boolean;
  platforms?: { id: string; displayName: string }[];
} = {
  caps: fullCaps(),
  apiStub: makeApiStub(),
  assistantThreadCrashMessage: null,
  assistantThreadCrashCount: 0,
  sessionInfo: null,
  tmuxAvailable: false,
  realAssistantThread: false,
};

/**
 * Stub the entire `api` module surface used by SessionDetail. Tests
 * can override individual fields by spreading their own implementations
 * over the result.
 */
export function makeApiStub() {
  return {
    capabilities: vi.fn().mockResolvedValue({ platforms: [] }),
    projects: vi.fn().mockResolvedValue([]),
    sessions: vi.fn().mockResolvedValue([]),
    // `session` is the raw module-level fetch used by the new
    // useSession hook. Tests override the resolved value per-test
    // via `apiOverrides.session = ...`; the default is set in
    // renderSessionPage from the per-test `detail` fixture.
    session: vi.fn().mockResolvedValue(null),
    sessionModels: vi.fn().mockResolvedValue({
      sessionDefault: undefined,
      providerDefaults: {},
      hasProviders: false,
      models: [],
    }),
    agents: vi.fn().mockResolvedValue([] as AgentInfo[]),
    addFavorite: vi.fn().mockResolvedValue(undefined),
    removeFavorite: vi.fn().mockResolvedValue(undefined),
    compactSession: vi.fn().mockResolvedValue(undefined),
    renameSession: vi.fn().mockResolvedValue(undefined),
    executeCommand: vi.fn().mockResolvedValue(undefined),
    runShell: vi.fn().mockResolvedValue(undefined),
    calcCost: vi.fn().mockResolvedValue({ cost: 0, known: false }),
    listPermissions: vi.fn().mockResolvedValue([]),
    refreshPermissions: vi.fn().mockResolvedValue([]),
    listQuestions: vi.fn().mockResolvedValue([]),
    queuedMessages: vi.fn().mockResolvedValue([]),
    deleteQueuedMessage: vi.fn().mockResolvedValue(undefined),
    moveQueuedMessage: vi.fn().mockResolvedValue(undefined),
  };
}

// ---------------------------------------------------------------------------
// Module mocks. Vitest auto-hoists `vi.mock` calls to the top of the
// module, so these run before any of our imports — including the
// imports inside the SUT — even though they appear here textually.
// Each factory reads from `mockState` at call time so per-test
// changes take effect without re-importing.
// ---------------------------------------------------------------------------

vi.mock('../../../lib/api', async () => {
  const real = await vi.importActual<typeof import('../../../lib/api')>('../../../lib/api');
  return {
    ...real,
    api: new Proxy({} as typeof real.api, {
      get(_target, prop: string) {
        const stub = mockState.apiStub as unknown as Record<string, unknown>;
        if (prop in stub) return stub[prop];
        return (real.api as unknown as Record<string, unknown>)[prop];
      },
    }),
  };
});

function platformEntries() {
  return (mockState.platforms ?? [{ id: 'opencode', displayName: 'OpenCode' }])
    .map(platform => ({ ...platform, available: true, capabilities: mockState.caps }));
}

vi.mock('../../../lib/useCapabilities', () => ({
  useCapabilities: () => ({ platforms: platformEntries() }),
  useMachinePlatforms: () => platformEntries(),
  usePlatformCapabilities: () => mockState.caps,
  usePlatformName: () => 'OpenCode',
  useMultiPlatform: () => false,
  useMultiHost: () => false,
  useWorktreeLaunch: () => false,
}));

vi.mock('../../../lib/useTmux', () => ({
  useTmux: () => ({
    available: mockState.tmuxAvailable,
    isLocal: false,
    sessions: [],
    clients: [],
    switchSession: vi.fn().mockResolvedValue(undefined),
    findSession: () => undefined,
    launchOpencode: vi.fn().mockResolvedValue({ session: '' }),
  }),
}));

vi.mock('../../../lib/asides', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../../lib/asides')>();
  return { ...actual, asidesAPI: { ...actual.asidesAPI, list: async () => [] } };
});

vi.mock('../../../lib/useGitInfo', () => ({
  useGitInfo: () => ({ infos: {}, loading: false, error: null }),
  useCheckoutGitInfos: () => ({}),
}));

vi.mock('../../../lib/useSessionChanges', () => ({
  useSessionChanges: () => ({
    data: mockState.sessionChanges ?? { sessionId: '', supported: false, totalAdditions: 0, totalDeletions: 0, filesChanged: 0, files: [] },
    loading: false,
    error: null,
    refresh: vi.fn(),
  }),
}));

vi.mock('../../../lib/useSessionInfo', () => ({
  useSessionInfo: () => ({
    data: mockState.sessionInfo,
    loading: false,
    error: null,
    refresh: vi.fn(),
  }),
}));

vi.mock('../../../lib/useWorkingTreeDiff', () => ({
  useWorkingTreeDiff: () => ({
    data: { repo: '', branch: '', ahead: 0, behind: 0, files: [], truncated: false },
    loading: false,
    error: null,
    notRepo: false,
    refresh: vi.fn(),
  }),
}));

vi.mock('../../../lib/useNotifyData', () => ({
  useNotifySnapshot: vi.fn(() => undefined),
  recheckNotifyData: vi.fn(),
}));

vi.mock('../../../lib/useToastNotify', () => ({
  notifyPromptDismissed: vi.fn(),
}));

vi.mock('../../../components/AssistantThread', async () => {
  const real = await vi.importActual<typeof import('../../../components/AssistantThread')>('../../../components/AssistantThread');
  return {
    ImageDisplay: real.ImageDisplay,
    AssistantThread: (props: React.ComponentProps<typeof real.AssistantThread>) => {
      if (mockState.realAssistantThread) return <real.AssistantThread {...props} />;
      const { actionBar, composer, footer, hasMore, scrollToMessageId, scrollToMessageTick, scrollToToolCall } = props;
      if (mockState.assistantThreadCrashCount > 0) {
        mockState.assistantThreadCrashCount -= 1;
        throw new Error(mockState.assistantThreadCrashMessage ?? 'mock AssistantThread crash');
      }

      return (
        <div data-testid="assistant-thread">
          {actionBar}
          <div data-testid="assistant-thread-has-more">{String(hasMore)}</div>
          <div data-testid="assistant-thread-scroll-target">{scrollToMessageId || ''}</div>
          <div data-testid="assistant-thread-scroll-tick">{scrollToMessageTick || 0}</div>
          <div data-testid="assistant-thread-tool-target">{scrollToToolCall ? `${scrollToToolCall.messageId}:${scrollToToolCall.toolCallId}:${scrollToToolCall.tick}` : ''}</div>
          <div data-testid="assistant-thread-composer">{composer}</div>
          <div data-testid="assistant-thread-footer">{footer}</div>
        </div>
      );
    },
  };
});

// Eagerly import the page + apiStore once. Subsequent test calls
// reuse the cached modules instead of paying re-import cost.
import { SessionDetail } from '../SessionDetail';
import { useApiStore } from '../../../lib/apiStore';
import { queryClient as sessionsQueryClient } from '../../../lib/queryClient';
import { SIDEBAR_SESSIONS_KEY } from '../../../lib/sessionsCache';

/**
 * Adapter that reads the URL :id and forwards it as a prop to the
 * inner SessionDetail. Mirrors the production wrapper in
 * `../index.tsx` so tests exercise the inner component the same way
 * the app does. The eslint disable is for `react-refresh/only-export-
 * components`, which doesn't apply to test harness files anyway —
 * Vite's HMR never touches __tests__/.
 */
// eslint-disable-next-line react-refresh/only-export-components
function SessionDetailRouteAdapter() {
  const { id } = useParams<{ id: string }>();
  return <SessionDetail id={id} />;
}

// Captures the router's navigate() so tests can drive an in-app
// navigation (the page is deliberately NOT remounted on id change,
// see ../index.tsx — so a real navigation is the only way to
// exercise the "old session's state is still mounted" window).
const navigateRef: { current: ((to: string) => void) | null } = { current: null };

// eslint-disable-next-line react-refresh/only-export-components
function NavCapture() {
  const navigate = useNavigate();
  useEffect(() => {
    navigateRef.current = navigate;
  }, [navigate]);
  return null;
}

/** Build a Session fixture with sensible defaults. */
export function makeSession(overrides: Partial<Session> = {}): Session {
  const now = Date.now();
  return {
    id: 'sess_1',
    platform: 'opencode',
    projectId: 'proj_1',
    title: 'Test session',
    directory: '/tmp/proj',
    timeCreated: now - 60_000,
    timeUpdated: now,
    summaryAdditions: 0,
    summaryDeletions: 0,
    summaryFiles: 0,
    shareUrl: null,
    messageCount: 0,
    durationMs: 0,
    activeDurationMs: 0,
    totalInputTokens: 0,
    totalOutputTokens: 0,
    totalCost: 0,
    status: 'done',
    liveConnection: true,
    pendingPermission: false,
    pendingQuestion: false,
    archived: false,
    seen: true,
    pinned: false,
    pinnedAt: 0,
    seenTimeUpdated: 0,
    unreadCount: 0,
    ...overrides,
  };
}

/** Build a SessionDetail fixture. */
export function makeSessionDetail(
  sess: Session,
  overrides: Partial<SessionDetailPayload> = {},
): SessionDetailPayload {
  return {
    session: sess,
    sessionTree: [sess],
    messages: [],
    parts: [],
    totalMessages: 0,
    contextTokenCount: 0,
    defaultAgent: 'build',
    defaultModel: 'anthropic/claude-opus-4',
    ...overrides,
  };
}

export interface RenderOptions {
  sessionId?: string;
  detail?: SessionDetailPayload;
  sessions?: Session[];
  caps?: PlatformCapabilities;
  assistantThreadCrashMessage?: string;
  assistantThreadCrashCount?: number;
  sessionInfo?: SessionInfo | null;
  sessionChanges?: SessionChanges;
  /** Report tmux as available so the real terminal dock renders. */
  tmuxAvailable?: boolean;
  realAssistantThread?: boolean;
  /** Platforms the capabilities report; defaults to OpenCode alone. */
  platforms?: { id: string; displayName: string }[];
  /** Override apiStore actions individually. */
  storeOverrides?: Record<string, unknown>;
  /** Override module-level api.* functions (e.g. `session`). The
   *  new SSE pipeline calls api.session directly instead of going
   *  through the store. */
  apiOverrides?: Record<string, unknown>;
}

export interface RenderHandle {
  result: RenderResult;
  store: {
    getSession: ReturnType<typeof vi.fn>;
    getSessions: ReturnType<typeof vi.fn>;
    sendMessage: ReturnType<typeof vi.fn>;
    listPermissions: ReturnType<typeof vi.fn>;
    respondPermission: ReturnType<typeof vi.fn>;
    listQuestions: ReturnType<typeof vi.fn>;
    respondQuestion: ReturnType<typeof vi.fn>;
    rejectQuestion: ReturnType<typeof vi.fn>;
    abortSession: ReturnType<typeof vi.fn>;
    archiveSession: ReturnType<typeof vi.fn>;
    pinSession: ReturnType<typeof vi.fn>;
    markSessionSeen: ReturnType<typeof vi.fn>;
    setCachedSession: ReturnType<typeof vi.fn>;
    getCachedSession: ReturnType<typeof vi.fn>;
    updateCachedSession: ReturnType<typeof vi.fn>;
  };
  api: ReturnType<typeof makeApiStub>;
  /** Populated after the page mounts — undefined if SSE never started. */
  sse: () => FakeEventSource | undefined;
  /** Navigate to another session without remounting the page. */
  navigate: (to: string) => void;
}

/**
 * Render the page with all dependencies stubbed. Cheap to call —
 * the SUT is imported once at module load and reused across tests;
 * per-test customisation flows through `mockState` and the
 * `useApiStore.setState` patch.
 */
export function renderSessionPage(opts: RenderOptions = {}): RenderHandle {
  // Reset any FakeEventSource instances from the previous test so
  // `sse()` only returns this run's stream.
  FakeEventSource.reset();

  // Refresh the per-test mock state. The caps object is read
  // lazily by usePlatformCapabilities; the api stub is read via the
  // proxy installed in vi.mock('../../../lib/api') above.
  mockState.caps = opts.caps ?? fullCaps();
  mockState.apiStub = makeApiStub();
  mockState.assistantThreadCrashMessage = opts.assistantThreadCrashMessage ?? null;
  mockState.assistantThreadCrashCount = opts.assistantThreadCrashCount ?? 0;
  mockState.sessionInfo = opts.sessionInfo ?? null;
  mockState.sessionChanges = opts.sessionChanges;
  mockState.tmuxAvailable = opts.tmuxAvailable ?? false;
  mockState.realAssistantThread = opts.realAssistantThread ?? false;
  mockState.platforms = opts.platforms;

  const detail =
    opts.detail ?? makeSessionDetail(makeSession({ id: opts.sessionId ?? 'sess_1' }));
  // Wire the api.session module-level call (used by useSession) to
  // return the per-test detail fixture. Tests that need different
  // behaviour can override via `apiOverrides.session = ...`.
  mockState.apiStub.session = vi.fn().mockResolvedValue(detail);
  mockState.apiStub.sessions = vi.fn().mockResolvedValue(opts.sessions ?? [detail.session]);
  if (opts.apiOverrides) {
    Object.assign(mockState.apiStub, opts.apiOverrides);
  }
  const storeSpies: RenderHandle['store'] = {
    getSession: vi.fn().mockResolvedValue(detail),
    getSessions: vi.fn().mockResolvedValue(opts.sessions ?? [detail.session]),
    sendMessage: vi.fn().mockResolvedValue(undefined),
    listPermissions: vi.fn().mockResolvedValue([]),
    respondPermission: vi.fn().mockResolvedValue(undefined),
    listQuestions: vi.fn().mockResolvedValue([]),
    respondQuestion: vi.fn().mockResolvedValue(undefined),
    rejectQuestion: vi.fn().mockResolvedValue(undefined),
    abortSession: vi.fn().mockResolvedValue(undefined),
    archiveSession: vi.fn().mockResolvedValue({ ok: true }),
    pinSession: vi.fn().mockResolvedValue({ ok: true }),
    markSessionSeen: vi.fn().mockResolvedValue({ ok: true }),
    setCachedSession: vi.fn(),
    getCachedSession: vi.fn().mockReturnValue(null),
    // updateCachedSession is the cache mirror in SessionDetail's
    // mirror effect: it merges live messages/parts into a cached
    // detail entry. Tests can read its calls to verify the merge.
    updateCachedSession: vi.fn(),
  };

  // Apply spies to the real store. Zustand merges the patch onto
  // the existing slice so untouched selectors keep working.
  const { recentSessions, ...storeOverrides } = (opts.storeOverrides ?? {}) as { recentSessions?: Session[] };
  const actions = { ...storeSpies, ...storeOverrides };
  Object.assign(mockState.apiStub, {
    session: actions.getSession,
    sessions: actions.getSessions,
    listPermissions: actions.listPermissions,
    respondPermission: actions.respondPermission,
    listQuestions: actions.listQuestions,
    respondQuestion: actions.respondQuestion,
    rejectQuestion: actions.rejectQuestion,
    abortSession: actions.abortSession,
    archiveSession: actions.archiveSession,
    pinSession: actions.pinSession,
  }, opts.apiOverrides);
  useApiStore.setState({
    ...storeSpies,
    ...storeOverrides,
  } as unknown as Parameters<typeof useApiStore.setState>[0]);
  if (recentSessions) sessionsQueryClient.setQueryData(SIDEBAR_SESSIONS_KEY, recentSessions);

  const sessionId = opts.sessionId ?? detail.session.id;
  // Mirror what `pages/session-detail/index.tsx` does in production:
  // read the :id from useParams and pass it to the inner component
  // as a prop. Tests target the inner component directly so they
  // exercise its behaviour without the param-propagation indirection.
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const result = render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[`/session/${sessionId}`]}>
        <NavCapture />
        <Routes>
          <Route path="/session/:id" element={<SessionDetailRouteAdapter />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
    { wrapper: ConfirmProvider },
  );

  return {
    result,
    store: storeSpies,
    api: mockState.apiStub,
    sse: () => FakeEventSource.latest(),
    navigate: (to: string) => navigateRef.current?.(to),
  };
}

/** Convenience: yield to the microtask queue so promises settle. */
export async function flushPromises(times = 4) {
  for (let i = 0; i < times; i++) await Promise.resolve();
}
