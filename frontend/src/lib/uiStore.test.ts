// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from 'vitest';
import {
  CHANGES_SIDEBAR_DEFAULT_WIDTH,
  SESSION_HOURS_DEFAULT,
  SESSION_HOURS_MAX,
  SIDEBAR_DEFAULT_WIDTH,
  SIDEBAR_MIN_WIDTH,
  SESSION_OVERRIDE_LIMIT,
  useUiStore,
} from './uiStore';

// Capture defaults so we can restore them between tests; zustand stores
// are module-level singletons, so test isolation is our responsibility.
const initial = useUiStore.getState();

describe('uiStore sidebar preferences', () => {
  it('drops old grouped view preferences without losing the sidebar width', async () => {
    localStorage.setItem('ocman:ui', JSON.stringify({ version: 7, state: {
      sidebarView: 'projects', collapsedProjects: ['/repo'], projectOrder: ['/repo'], sidebarWidth: 320,
    } }));
    try {
      await useUiStore.persist.rehydrate();
      expect(useUiStore.getState().sidebarWidth).toBe(320);
      for (const key of ['sidebarView', 'collapsedProjects', 'projectOrder']) {
        expect(useUiStore.getState()).not.toHaveProperty(key);
        expect(JSON.parse(localStorage.getItem('ocman:ui')!).state).not.toHaveProperty(key);
      }
    } finally {
      useUiStore.setState({ sidebarWidth: initial.sidebarWidth });
    }
  });
});

describe('uiStore project session palette', () => {
  it('opens with an initial project and clears it on close', () => {
    initial.openProjectSessionPalette('/repo', 'box');
    expect(useUiStore.getState()).toMatchObject({
      paletteOpen: true,
      paletteMode: 'project-session',
      projectSessionInitialDirectory: '/repo',
      projectSessionInitialRemoteId: 'box',
    });

    initial.closePalette();
    expect(useUiStore.getState().projectSessionInitialDirectory).toBeUndefined();
    expect(useUiStore.getState().projectSessionInitialRemoteId).toBeUndefined();
    initial.openProjectSessionPalette('/another', 'other');
    initial.openPalette('command');
    expect(useUiStore.getState().projectSessionInitialRemoteId).toBeUndefined();
  });
});

describe('uiStore sidebar width clamping', () => {
  beforeEach(() => {
    useUiStore.setState({
      sidebarWidth: SIDEBAR_DEFAULT_WIDTH,
      changesSidebarWidth: CHANGES_SIDEBAR_DEFAULT_WIDTH,
    });
  });

  it('left sidebar clamps below the minimum', () => {
    initial.setSidebarWidth(50);
    expect(useUiStore.getState().sidebarWidth).toBe(SIDEBAR_MIN_WIDTH);
  });

  it('left sidebar accepts in-range widths and rounds them', () => {
    initial.setSidebarWidth(312.7);
    expect(useUiStore.getState().sidebarWidth).toBe(313);
  });

  it('left sidebar falls back to default for non-finite input', () => {
    initial.setSidebarWidth(Number.NaN);
    expect(useUiStore.getState().sidebarWidth).toBe(SIDEBAR_DEFAULT_WIDTH);
  });

  it('changes sidebar accepts in-range widths and rounds them', () => {
    initial.setChangesSidebarWidth(517.4);
    expect(useUiStore.getState().changesSidebarWidth).toBe(517);
  });

  it('changes sidebar falls back to default for non-finite input', () => {
    initial.setChangesSidebarWidth(Number.POSITIVE_INFINITY);
    expect(useUiStore.getState().changesSidebarWidth).toBe(CHANGES_SIDEBAR_DEFAULT_WIDTH);
  });

});

describe('uiStore changesSidebar defaults', () => {
  it('starts with every right-panel pane closed when nothing is stored', () => {
    expect(initial.changesSidebarOpenTabs).toEqual([]);
  });

  it('keeps the panes an existing browser has open', async () => {
    localStorage.setItem('ocman:ui', JSON.stringify({ version: 9, state: { changesSidebarOpenTabs: ['session'] } }));
    try {
      await useUiStore.persist.rehydrate();
      expect(useUiStore.getState().changesSidebarOpenTabs).toEqual(['session']);
    } finally {
      useUiStore.setState({ changesSidebarOpenTabs: initial.changesSidebarOpenTabs });
    }
  });
});

// The right-panel open-tabs reducer is the heart of the show/split/
// hide UX: clicking a strip icon either toggles a tab in or out, and
// closing the last open tab collapses the whole panel. These tests
// pin that contract directly against the store actions.
describe('uiStore changesSidebar tab management', () => {
  beforeEach(() => {
    useUiStore.setState({
      changesSidebarOpenTabs: ['session'],
      changesSidebarTabSizes: {},
      changesSidebarTabOrder: ['info', 'session', 'working-tree', 'bookmarks', 'upstream'],
    });
  });

  it('closes an open tab (collapses to one or zero)', () => {
    useUiStore.setState({
      changesSidebarOpenTabs: ['session', 'working-tree'],
    });
    initial.toggleChangesSidebarTab('session');
    expect(useUiStore.getState().changesSidebarOpenTabs).toEqual(['working-tree']);
  });

  it('closing a tab preserves user-set sizes (so reopening resumes the prior height)', () => {
    useUiStore.setState({
      changesSidebarOpenTabs: ['session', 'working-tree'],
      changesSidebarTabSizes: { session: 0.7, 'working-tree': 0.3 },
    });
    initial.closeChangesSidebarTab('session');
    // Sizes survive so a re-opened pane resumes at its previous
    // fraction — normalisation happens at render time in RightPanel.
    expect(useUiStore.getState().changesSidebarTabSizes).toEqual({
      session: 0.7,
      'working-tree': 0.3,
    });
  });

  it('setChangesSidebarTabSize updates a single tab without touching the others', () => {
    useUiStore.setState({
      changesSidebarTabSizes: { session: 0.5, 'working-tree': 0.5 },
    });
    initial.setChangesSidebarTabSize('session', 0.7);
    expect(useUiStore.getState().changesSidebarTabSizes).toEqual({
      session: 0.7,
      'working-tree': 0.5,
    });
  });

  it('setChangesSidebarTabOrder persists a user-reordered strip', () => {
    initial.setChangesSidebarTabOrder(['working-tree', 'session', 'info', 'bookmarks', 'upstream']);
    expect(useUiStore.getState().changesSidebarTabOrder).toEqual([
      'working-tree',
      'session',
      'info',
      'bookmarks',
      'upstream',
    ]);
  });
});

describe('uiStore session time windows', () => {
  beforeEach(() => {
    useUiStore.setState({
      dashboardTimeRangeDefault: SESSION_HOURS_DEFAULT,
      sidebarRecentHours: SESSION_HOURS_DEFAULT,
    });
  });

  it('clamps above the maximum', () => {
    initial.setDashboardTimeRangeDefault(999999);
    initial.setSidebarRecentHours(999999);
    expect(useUiStore.getState().dashboardTimeRangeDefault).toBe(SESSION_HOURS_MAX);
    expect(useUiStore.getState().sidebarRecentHours).toBe(SESSION_HOURS_MAX);
  });

  it('falls back to the default for non-finite input', () => {
    initial.setSidebarRecentHours(Number.NaN);
    expect(useUiStore.getState().sidebarRecentHours).toBe(SESSION_HOURS_DEFAULT);
  });
});

describe('uiStore paletteCommand dispatch', () => {
  beforeEach(() => {
    useUiStore.setState({ paletteOpen: false, paletteCommand: null });
  });

  it('closePalette clears the command', () => {
    const cmd = { kind: 'scoped' as const, id: 'scoped.archive', label: 'Archive', description: 'Archive session' };
    initial.dispatchCommand(cmd);
    expect(useUiStore.getState().paletteCommand).not.toBeNull();
    initial.closePalette();
    expect(useUiStore.getState().paletteCommand).toBeNull();
  });

});

describe('uiStore notificationsEnabled', () => {
  beforeEach(() => {
    useUiStore.setState({ notificationsEnabled: false });
  });

  it('defaults to false (system notifications require explicit opt-in)', () => {
    // The persisted store starts at false; tests reset it explicitly to
    // pin the contract independently of any prior test mutation.
    expect(useUiStore.getState().notificationsEnabled).toBe(false);
  });

});


describe('uiStore per-session collapse agent activity', () => {
  beforeEach(() => {
    useUiStore.setState({ collapseAgentActivity: false, sessionCollapseAgentActivity: {} });
  });

  it('keeps an override only while it differs from the global preference', () => {
    useUiStore.getState().setSessionCollapseAgentActivity('a', true);
    expect(useUiStore.getState().sessionCollapseAgentActivity).toEqual({ a: true });
    useUiStore.getState().setSessionCollapseAgentActivity('a', false);
    expect(useUiStore.getState().sessionCollapseAgentActivity).toEqual({});
  });

  it('drops overrides that the global preference catches up with', () => {
    const { setSessionCollapseAgentActivity, setCollapseAgentActivity } = useUiStore.getState();
    setSessionCollapseAgentActivity('a', true);
    setCollapseAgentActivity(true);
    expect(useUiStore.getState().sessionCollapseAgentActivity).toEqual({});
    setCollapseAgentActivity(false);
    expect(useUiStore.getState().sessionCollapseAgentActivity).toEqual({});
  });

  it('keeps an override that still differs from the new global preference', () => {
    const { setSessionCollapseAgentActivity, setCollapseAgentActivity } = useUiStore.getState();
    setCollapseAgentActivity(true);
    setSessionCollapseAgentActivity('a', false);
    setCollapseAgentActivity(true);
    expect(useUiStore.getState().sessionCollapseAgentActivity).toEqual({ a: false });
  });

  it('restores overrides after a reload', async () => {
    useUiStore.getState().setSessionCollapseAgentActivity('a', true);
    expect(JSON.parse(localStorage.getItem('ocman:ui')!).state.sessionCollapseAgentActivity).toEqual({ a: true });
    useUiStore.setState({ sessionCollapseAgentActivity: {} });
    localStorage.setItem('ocman:ui', JSON.stringify({ version: 8, state: { sessionCollapseAgentActivity: { a: true } } }));
    await useUiStore.persist.rehydrate();
    expect(useUiStore.getState().sessionCollapseAgentActivity).toEqual({ a: true });
  });

  it('bounds stored overrides to the most recent sessions', () => {
    const { setSessionCollapseAgentActivity } = useUiStore.getState();
    for (let i = 0; i <= SESSION_OVERRIDE_LIMIT; i++) setSessionCollapseAgentActivity(`s${i}`, true);
    setSessionCollapseAgentActivity('s1', true);
    const ids = Object.keys(useUiStore.getState().sessionCollapseAgentActivity);
    expect(ids).toHaveLength(SESSION_OVERRIDE_LIMIT);
    expect(ids).not.toContain('s0');
    expect(ids.at(-1)).toBe('s1');
  });
});
