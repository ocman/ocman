// @vitest-environment jsdom
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { createMemoryRouter, MemoryRouter, Route, RouterProvider, Routes, useLocation, useNavigate } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { PhoneNavigation } from './PhoneNavigation';
import { useBetaFeatures } from '../lib/betaFeatures';
import { fetchJSON } from '../lib/api';
import { renderWithQuery } from '../test/renderWithQuery';

const plugins = vi.hoisted(() => ({ pages: [] as { ownerId: string; pluginId: string; navBadge?: boolean; page: { id: string; label: string } }[] }));
vi.mock('../lib/pluginUI', async (original) => ({ ...await original<typeof import('../lib/pluginUI')>(), usePluginUIs: () => ({ uis: [], loading: false, error: false }) }));
vi.mock('../lib/pluginPages', async (original) => ({ ...await original<typeof import('../lib/pluginPages')>(), usePluginPages: () => ({ pages: plugins.pages }) }));
vi.mock('../lib/api', async (original) => ({ ...await original<typeof import('../lib/api')>(), fetchJSON: vi.fn() }));

let phone: boolean;
let listeners: Set<() => void>;
const removeEventListener = vi.fn();

beforeEach(() => {
  useBetaFeatures.setState({ factory: false });
  plugins.pages = [];
  phone = true;
  listeners = new Set();
  vi.stubGlobal('matchMedia', vi.fn(() => ({
    matches: phone,
    addEventListener: (_: string, listener: () => void) => { listeners.add(listener); },
    removeEventListener: (_: string, listener: () => void) => { listeners.delete(listener); removeEventListener(); },
  })));
});
afterEach(() => vi.unstubAllGlobals());

function mount(path = '/sessions', unreadTotal = 0, state?: object, unreadSessions = 0) {
  return render(<MemoryRouter initialEntries={[state ? { pathname: path, state } : path]}>
    <PhoneNavigation unreadTotal={unreadTotal} unreadSessions={unreadSessions} />
    <Routes><Route path="*" element={<div>Current page</div>} /></Routes>
  </MemoryRouter>);
}

describe('phone navigation', () => {
  it('replaces More with a plugin destination and returns directly to the previous page', async () => {
    plugins.pages = [{ ownerId: 'machine', pluginId: 'org.example.pentest', page: { id: 'pentest', label: 'Pentest' } }];
    function History() {
      const location = useLocation();
      const navigate = useNavigate();
      return <><output>{location.pathname + location.search}</output><button onClick={() => navigate(-1)}>Back</button><button onClick={() => navigate(1)}>Forward</button></>;
    }
    const router = createMemoryRouter([{ path: '*', element: <><PhoneNavigation /><History /></> }], { initialEntries: ['/projects', '/sessions'] });
    const navigations: string[] = [];
    router.subscribe(state => navigations.push(state.historyAction));
    render(<RouterProvider router={router} />);
    const user = userEvent.setup();
    await user.click(screen.getByRole('button', { name: 'More' }));
    navigations.length = 0;
    await user.click(screen.getByRole('link', { name: 'Pentest' }));
    expect(navigations).toEqual(['REPLACE']);
    expect(screen.getByRole('status')).toHaveTextContent('/plugins/org.example.pentest/pentest?ownerId=machine');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Back' }));
    expect(screen.getByRole('status')).toHaveTextContent('/sessions');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Forward' }));
    expect(screen.getByRole('status')).toHaveTextContent('/plugins/org.example.pentest/pentest?ownerId=machine');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('shows a backend badge on the plugin link in More', async () => {
    plugins.pages = [{ ownerId: 'machine', pluginId: 'org.example.pentest', navBadge: true, page: { id: 'pentest', label: 'Pentest' } }];
    vi.mocked(fetchJSON).mockResolvedValueOnce({ 'org.example.pentest': { kind: 'count', count: 3 } });
    renderWithQuery(<MemoryRouter initialEntries={['/sessions']}><PhoneNavigation /></MemoryRouter>);
    await userEvent.setup().click(screen.getByRole('button', { name: 'More' }));
    expect(await screen.findByRole('link', { name: 'Pentest, 3 notifications' })).toHaveTextContent('3');
    expect(fetchJSON).toHaveBeenCalledWith('/api/plugins/nav-badges?ownerId=machine', expect.any(AbortSignal));
  });

  it.each([1, 12, 120])('shows the count for %i unread Inbox items', (count) => {
    mount('/inbox', count);
    expect(screen.getByRole('link', { name: `Inbox, ${count} unread messages` })).toHaveTextContent(count > 99 ? '99+' : String(count));
  });

  it.each([0, 1, 12, 120])('shows %i unread sessions on Home in More destinations', async (count) => {
    mount('/sessions', 7, undefined, count);
    await userEvent.setup().click(screen.getByRole('button', { name: 'More' }));
    const home = screen.getByRole('link', { name: count ? `Home, ${count} unread sessions` : 'Home' });
    expect(home).toHaveTextContent(count ? (count > 99 ? '99+' : String(count)) : /^Home$/);
    expect(home).toHaveAttribute('href', '/');
    expect(screen.getByRole('link', { name: 'Inbox, 7 unread messages' })).toHaveTextContent('7');
  });

  it.each([
    { name: 'conversation-panel', value: 'details', scope: '/session/ses-1' },
    { name: 'conversation-panel', value: 'sidebar', scope: '/session/other' },
  ])('keeps conversation navigation hidden for %j', phoneOverlay => {
    mount('/session/ses-1', 0, { phoneOverlay });
    expect(screen.queryByRole('navigation')).not.toBeInTheDocument();
  });

  it('opens the shared modal, closes with Escape, and restores focus', async () => {
    const user = userEvent.setup();
    mount();
    const more = screen.getByRole('button', { name: 'More' });
    await user.click(more);
    const dialog = screen.getByRole('dialog', { name: 'More destinations' });
    for (const label of ['Routines', 'Artifacts', 'Analytics', 'Provider usage', 'Settings', 'Home']) {
      expect(within(dialog).getByRole('link', { name: label })).toBeInTheDocument();
    }
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(more).toHaveFocus();
  });

  it('closes after secondary navigation and highlights More', async () => {
    const user = userEvent.setup();
    mount();
    await user.click(screen.getByRole('button', { name: 'More' }));
    await user.click(screen.getByRole('link', { name: 'Settings' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'More' })).toHaveClass('active');
    await user.click(screen.getByRole('button', { name: 'More' }));
    await user.click(screen.getByRole('button', { name: 'Close more destinations' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

});
