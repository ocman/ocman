// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { HeaderValueContext, type HeaderInfo } from '../lib/headerContext';
import { AppHeader } from './AppHeader';

const inventory = vi.hoisted(() => ({ projects: [] as { directory: string; remoteId?: string; remoteName?: string }[] }));
const plugins = vi.hoisted(() => ({ pages: [] as { ownerId: string; pluginId: string; page: { id: string; label: string } }[] }));
vi.mock('../lib/pluginUI', async (original) => ({ ...await original<typeof import('../lib/pluginUI')>(), usePluginUIs: () => ({ uis: [], loading: false, error: false }) }));
vi.mock('../lib/pluginPages', async (original) => ({ ...await original<typeof import('../lib/pluginPages')>(), usePluginPages: () => ({ pages: plugins.pages }) }));
vi.mock('../lib/queries', () => ({ useProjects: () => ({ data: inventory.projects }) }));
vi.mock('./SetupPrompt', () => ({ SetupStatus: () => null }));
vi.mock('../lib/pluginNotices', async (original) => ({ ...await original<typeof import('../lib/pluginNotices')>(), usePluginNotices: () => ({ notices: [] }) }));
vi.mock('../lib/useCapabilities', () => ({ useMultiPlatform: () => true, useMultiHost: () => false }));
beforeEach(() => { inventory.projects = []; plugins.pages = []; });

it('copies the canonical session ID from beside the title', async () => {
  const id = 'ocm_00000000-0000-4000-8000-000000000001';
  const user = userEvent.setup();
  render(<MemoryRouter initialEntries={[`/session/${id}?platform=remote`]}>
    <HeaderValueContext.Provider value={{ sessionId: id, sessionTitle: 'Working session' }}>
      <AppHeader onOpenNav={vi.fn()} />
    </HeaderValueContext.Provider>
  </MemoryRouter>);
  await user.click(within(screen.getByTestId('header-breadcrumb')).getByRole('button', { name: 'Copy session ID' }));
  expect(await navigator.clipboard.readText()).toBe(id);
});

it('uses the plugin-declared title for the matching owner and page', () => {
  plugins.pages = [
    { ownerId: 'local', pluginId: 'org.example.pentest', page: { id: 'targets', label: 'Local targets' } },
    { ownerId: 'machine', pluginId: 'org.example.pentest', page: { id: 'targets', label: 'Pentest targets' } },
  ];
  render(<MemoryRouter initialEntries={['/plugins/org.example.pentest/targets?ownerId=machine&projectId=project-a']}><AppHeader onOpenNav={vi.fn()} /></MemoryRouter>);
  expect(screen.getByTestId('header-breadcrumb')).toHaveTextContent('Pentest targets');
});

it.each([
  ['/plugins/org.example.pentest/targets', 'Pentest'],
  ['/plugins/org.example.pentest/other', 'Plugin workspace'],
  ['/plugins/org.example.other/targets', 'Plugin workspace'],
  ['/plugins/org.example.pentest/targets?ownerId=offline', 'Plugin workspace'],
])('resolves the plugin header for %s without borrowing another page title', (path, title) => {
  plugins.pages = [{ ownerId: 'local', pluginId: 'org.example.pentest', page: { id: 'targets', label: 'Pentest' } }];
  render(<MemoryRouter initialEntries={[path]}><AppHeader onOpenNav={vi.fn()} /></MemoryRouter>);
  expect(screen.getByTestId('header-breadcrumb')).toHaveTextContent(title);
});

it('uses the configured owner name rather than its ID or an identical-path local project', () => {
  inventory.projects = [
    { directory: '/repo', remoteId: 'local', remoteName: 'Wrong machine' },
    { directory: '/repo', remoteId: 'B', remoteName: 'Build machine' },
  ];
  render(<MemoryRouter initialEntries={['/project/%2Frepo?remoteId=B']}><AppHeader onOpenNav={vi.fn()} /></MemoryRouter>);
  expect(within(screen.getByRole('banner')).getByLabelText('Build machine')).toHaveAttribute('title', 'Build machine');
  expect(screen.queryByLabelText('Wrong machine')).not.toBeInTheDocument();
});

it.each(['local', 'B'])('shows the %s project owner as a header pill', (owner) => {
  render(<MemoryRouter initialEntries={[`/project/%2Frepo/settings?remoteId=${owner}`]}><AppHeader onOpenNav={vi.fn()} /></MemoryRouter>);
  const label = owner === 'local' ? 'Local' : owner;
  expect(within(screen.getByRole('banner')).getByLabelText(label)).toHaveClass('header-machine-pill');
  expect(screen.getByTitle('/repo')).toHaveTextContent('repo');
});

it.each([
  ['/sessions', { sessionId: 'old', sessionTitle: 'Old title', sessionProject: 'old-project' }, 'Sessions'],
  ['/session/new', { sessionId: 'old', sessionTitle: 'Old title', sessionProject: 'old-project' }, 'New session'],
  ['/session/current', { sessionId: 'old', sessionTitle: 'Old title', sessionProject: 'old-project' }, 'Session'],
] as const)('uses the route title without stale session metadata on %s', async (path, info, title) => {
  const onOpenNav = vi.fn();
  render(
    <MemoryRouter initialEntries={[path]}>
      <HeaderValueContext.Provider value={info}>
        <AppHeader onOpenNav={onOpenNav} />
      </HeaderValueContext.Provider>
    </MemoryRouter>,
  );
  expect(screen.getByRole('banner')).toHaveClass('app-header');
  expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(title);
  expect(screen.queryByText('old-project')).not.toBeInTheDocument();
  await userEvent.click(screen.getByRole('button', { name: 'Open navigation' }));
  expect(onOpenNav).toHaveBeenCalledOnce();
});

it.each([false, true])('shows matching session metadata, with optional platform and full path: %s', (withDetails) => {
  const info: HeaderInfo = {
    sessionId: 'session one', sessionTitle: 'Working session', sessionProject: 'my-project',
    ...(withDetails ? { sessionPlatform: 'opencode', sessionProjectFull: '/repos/my-project' } : {}),
  };
  const { container } = render(
    <MemoryRouter initialEntries={['/session/session%20one']}>
      <HeaderValueContext.Provider value={info}>
        <AppHeader onOpenNav={vi.fn()} />
      </HeaderValueContext.Provider>
    </MemoryRouter>,
  );
  expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Working session');
  if (withDetails) {
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(/^Working session ·$/);
    expect(screen.getByLabelText('OpenCode').querySelector('img')).toHaveAttribute('src', '/platform-opencode.svg');
  }
  expect(screen.getByText('my-project')).toHaveAttribute('title', withDetails ? '/repos/my-project' : 'my-project');
  // Portal consumers depend on these IDs surviving the component extraction.
  expect(container.querySelector('#header-navigation-slot')).toBeInTheDocument();
  expect(container.querySelector('#header-mobile-title-slot')).toBeInTheDocument();
  expect(container.querySelector('#header-actions-slot')).toBeInTheDocument();
});

it.each([
  ['/project/%2Frepos%2Focman', 'repos/ocman'],
  ['/project/%2Frepos%2Focman/worktrees', 'repos/ocman / Worktrees'],
])('labels project route %s with the project label', (path, title) => {
  render(
    <MemoryRouter initialEntries={[path]}>
      <AppHeader onOpenNav={vi.fn()} />
    </MemoryRouter>,
  );
  expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(title);
  expect(screen.getByText('repos/ocman')).toHaveAttribute('title', '/repos/ocman');
});
