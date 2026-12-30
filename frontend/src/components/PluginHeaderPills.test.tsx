// @vitest-environment jsdom
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import * as Toast from '@radix-ui/react-toast';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { PluginActionRequest } from '../lib/plugins';
import type { PluginUI } from '../lib/pluginUI';
import { useShortcutDispatcher, useShortcutRegistry } from '../lib/shortcutRegistry';
import { renderWithQuery } from '../test/renderWithQuery';
import { PluginHeaderPills } from './PluginHeaderPills';
import { PluginNoticeToasts } from './PluginNoticeToasts';
import { usePluginHost } from '../plugin-ui/context';

const mocks = vi.hoisted(() => ({ popover: vi.fn<(url: string) => Promise<unknown>>(), onHover: vi.fn<(url: string) => Promise<boolean>>() }));
vi.mock('../lib/pluginUIModule', () => ({
  importPluginModule: vi.fn(),
  importPluginPopover: (url: string) => mocks.popover(url),
  pluginPopoverOnHover: (url: string) => mocks.onHover(url),
}));
vi.mock('../lib/settingsQueries', () => ({ useHostCapabilities: () => ({ data: [{ remoteId: 'local', pluginManagement: true }] }) }));

const recorder = 'be.nousefreak.recorder';
const recording = { id: 'recording', tone: 'warning', title: 'Recording meeting', body: 'Audio is being captured.', startedAt: Date.now() - 65_000,
  placement: 'header', actions: [{ actionId: 'stop-recording', label: 'Stop recording', placement: 'global' }] };
let snapshot: Record<string, unknown>;
let invocations: PluginActionRequest[];
let uis: PluginUI[];
const json = (value: unknown) => new Response(JSON.stringify(value), { status: 200, headers: { 'Content-Type': 'application/json' } });

beforeEach(() => {
  snapshot = { local: { [recorder]: { pluginLabel: 'Meeting recorder', notices: [recording] } } };
  invocations = [];
  uis = [];
  mocks.onHover.mockReset().mockResolvedValue(false);
  mocks.popover.mockReset();
  mocks.popover.mockResolvedValue(null);
  vi.stubGlobal('fetch', vi.fn<typeof fetch>(async (input, init) => {
    const url = new URL(String(input), 'http://localhost');
    if (url.pathname === '/api/plugins/ui') return json(uis);
    if (url.pathname === '/api/plugins/notices') return json(snapshot[url.searchParams.get('ownerId')!] ?? {});
    if (url.pathname === '/api/plugins/actions/invoke') {
      invocations.push(JSON.parse(String(init?.body)) as PluginActionRequest);
      return json({ confirmation: { text: 'Stop the recording?', token: 'token-1', expiresAt: Date.now() + 60_000 } });
    }
    throw new Error(`unexpected ${url}`);
  }));
});

afterEach(() => vi.unstubAllGlobals());

it('shows a header notice as a pill that cannot be dismissed, and never as a toast', async () => {
  renderWithQuery(<MemoryRouter>
    <Toast.Provider duration={Infinity}><PluginNoticeToasts /><Toast.Viewport /></Toast.Provider>
    <PluginHeaderPills />
  </MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  expect(pill).toHaveAttribute('data-tone', 'warning');
  expect(pill).toHaveAttribute('aria-expanded', 'false');
  expect(screen.queryByRole('button', { name: /Dismiss/ })).not.toBeInTheDocument();
  expect(screen.queryByText('Audio is being captured.')).not.toBeInTheDocument();
});

it('marks the pill only while its plugin uses the microphone', async () => {
  const show = (microphone?: boolean) => { snapshot = { local: { [recorder]: { pluginLabel: 'Meeting recorder', notices: [{ ...recording, microphone }] } } }; };
  show(true);
  const { client } = renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting.*microphone in use/ });
  expect(pill).toHaveAttribute('data-microphone', 'true');
  expect(pill).toHaveAttribute('title', 'Recording meeting, microphone in use');
  // The dot comes last, and only while the microphone is on.
  expect(pill.lastElementChild).toBe(screen.getByTestId('microphone-dot'));
  show();
  await act(() => client.invalidateQueries({ queryKey: ['plugin-notices'] }));
  await waitFor(() => expect(pill).not.toHaveAttribute('data-microphone'));
  expect(pill).toHaveAttribute('title', 'Recording meeting');
  expect(screen.queryByTestId('microphone-dot')).not.toBeInTheDocument();
});

it.each([['the summary', false], ["the plugin's own popover", true]])('says in %s that the microphone is in use, until it is released', async (_, own) => {
  const show = (microphone?: boolean) => { snapshot = { local: { [recorder]: { pluginLabel: 'Meeting recorder', notices: [{ ...recording, microphone }] } } }; };
  show(true);
  if (own) {
    uis = [inAppUI()];
    mocks.popover.mockResolvedValue(() => <p>Custom popover</p>);
  }
  const { client } = renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  fireEvent.click(await screen.findByRole('button', { name: /Recording meeting/ }));
  const popover = screen.getByRole('dialog', { name: 'Recording meeting details' });
  expect(await within(popover).findByText(own ? 'Custom popover' : 'Audio is being captured.')).toBeInTheDocument();
  expect(within(popover).getByText('Microphone in use')).toBeVisible();
  show();
  await act(() => client.invalidateQueries({ queryKey: ['plugin-notices'] }));
  await waitFor(() => expect(within(popover).queryByText('Microphone in use')).not.toBeInTheDocument());
});

it('opens a summary with the notice body and declared actions from the pill', async () => {
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  fireEvent.click(pill);
  expect(pill).toHaveAttribute('aria-expanded', 'true');
  const popover = screen.getByRole('dialog', { name: 'Recording meeting details' });
  expect(within(popover).getByText('Meeting recorder')).toBeInTheDocument();
  expect(within(popover).getByText('Audio is being captured.')).toBeInTheDocument();
  fireEvent.click(within(popover).getByRole('button', { name: 'Stop recording' }));
  await waitFor(() => expect(invocations).toHaveLength(1));
  expect(invocations[0]).toMatchObject({ pluginId: recorder, actionId: 'stop-recording', ownerId: 'local' });
});

it('renders the plugin-defined HeaderPopover when its in-app UI is available', async () => {
  uis = [{ ownerId: 'local', pluginId: recorder, pluginLabel: 'Meeting recorder', compatible: true,
    index: { url: '/bundle', sha256: 'digest' }, sdk: '^1.5.0', hostSdk: '1.5.0', actions: [] }];
  mocks.popover.mockResolvedValue(({ noticeId, onClose }: { noticeId: string; onClose(): void }) =>
    <div><p>Custom popover for {noticeId}</p><button type="button" onClick={onClose}>Close popover</button></div>);
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  fireEvent.click(await screen.findByRole('button', { name: /Recording meeting/ }));
  expect(await screen.findByText('Custom popover for recording')).toBeInTheDocument();
  expect(mocks.popover).toHaveBeenCalledWith('/bundle');
  fireEvent.click(screen.getByRole('button', { name: 'Close popover' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
});

it('keeps the summary when the plugin exports no HeaderPopover', async () => {
  uis = [{ ownerId: 'local', pluginId: recorder, pluginLabel: 'Meeting recorder', compatible: true,
    index: { url: '/bundle', sha256: 'digest' }, sdk: '^1.5.0', hostSdk: '1.5.0', actions: [] }];
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  fireEvent.click(await screen.findByRole('button', { name: /Recording meeting/ }));
  await act(async () => { await Promise.resolve(); });
  expect(await screen.findByText('Audio is being captured.')).toBeInTheDocument();
});

const stopAction = [{ id: 'stop-recording', label: 'Stop recording', placement: 'global' }] as PluginUI['actions'];
const inAppUI = (): PluginUI => ({ ownerId: 'local', pluginId: recorder, pluginLabel: 'Meeting recorder', compatible: true,
  index: { url: '/bundle', sha256: 'digest' }, sdk: '^1.5.0', hostSdk: '1.5.0', actions: stopAction });

it('keeps a plugin action dialog open after its popover closes on start', async () => {
  uis = [inAppUI()];
  mocks.popover.mockResolvedValue(({ onClose }: { onClose(): void }) => {
    const host = usePluginHost();
    return <div><p>Custom popover</p><button type="button" onClick={() => void host.runAction('stop-recording').catch(() => undefined)}>Stop from popover</button>
      <button type="button" onClick={onClose}>Close popover</button></div>;
  });
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  fireEvent.click(await screen.findByRole('button', { name: /Recording meeting/ }));
  fireEvent.click(await screen.findByRole('button', { name: 'Stop from popover' }));
  await waitFor(() => expect(invocations).toHaveLength(1));
  expect(invocations[0]).toMatchObject({ pluginId: recorder, actionId: 'stop-recording', ownerId: 'local' });
  // The popover closes so Escape and focus reach the dialog, and the dialog outlives the popover's unmount.
  expect(screen.queryByText('Custom popover')).not.toBeInTheDocument();
  expect(screen.getByRole('dialog', { name: 'Stop recording' })).toBeInTheDocument();
});

it('keeps the stock summary when a plugin popover fails to render', async () => {
  uis = [inAppUI()];
  mocks.popover.mockResolvedValue((): never => { throw new Error('broken popover'); });
  vi.spyOn(console, 'error').mockImplementation(() => undefined);
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  fireEvent.click(await screen.findByRole('button', { name: /Recording meeting/ }));
  const popover = await screen.findByRole('dialog', { name: 'Recording meeting details' });
  expect(await within(popover).findByText('Audio is being captured.')).toBeInTheDocument();
  expect(within(popover).getByRole('button', { name: 'Stop recording' })).toBeInTheDocument();
});

it('keeps a pending plugin action dialog through Escape until its action completes', async () => {
  uis = [inAppUI()];
  mocks.popover.mockResolvedValue(({ onClose }: { onClose(): void }) => {
    const host = usePluginHost();
    return <div><p>Custom popover</p><button type="button" onClick={() => void host.runAction('stop-recording').catch(() => undefined)}>Stop from popover</button>
      <button type="button" onClick={onClose}>Close popover</button></div>;
  });
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  vi.stubGlobal('fetch', vi.fn<typeof fetch>(async (input, init) => {
    const url = new URL(String(input), 'http://localhost');
    if (url.pathname === '/api/plugins/ui') return json(uis);
    if (url.pathname === '/api/plugins/notices') return json(snapshot.local);
    if (url.pathname === '/api/plugins/actions/invoke') {
      invocations.push(JSON.parse(String(init?.body)) as PluginActionRequest);
      await gate;
      return json({ results: [{ kind: 'notice', text: 'Recording stopped.' }] });
    }
    throw new Error(`unexpected ${url}`);
  }));
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  fireEvent.click(await screen.findByRole('button', { name: /Recording meeting/ }));
  fireEvent.click(await screen.findByRole('button', { name: 'Stop from popover' }));
  const dialog = await screen.findByRole('dialog', { name: 'Stop recording' });
  await waitFor(() => expect(invocations).toHaveLength(1));
  // Escape during the pending handoff must not drop the dialog or its response.
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' });
  expect(screen.getByRole('dialog', { name: 'Stop recording' })).toBe(dialog);
  await act(async () => { release(); });
  expect(await within(dialog).findByText('Recording stopped.')).toBeInTheDocument();
  // Once complete, Escape dismisses the dialog.
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' });
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Stop recording' })).not.toBeInTheDocument());
  vi.unstubAllGlobals();
});

function Shortcuts() {
  useShortcutDispatcher();
  return <><PluginHeaderPills /><button type="button" data-shortcut-recorder="">Record</button></>;
}

it('opens a pill with its declared shortcut, except while a new one is recorded', async () => {
  snapshot = { local: { [recorder]: { pluginLabel: 'Meeting recorder', notices: [{ ...recording, shortcut: 'Alt+Shift+KeyH' }] } } };
  const { unmount } = renderWithQuery(<MemoryRouter><Shortcuts /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  expect(pill.title).toMatch(/^Recording meeting \(.+H\)$/);
  const press = (init: object) => fireEvent.keyDown(document.activeElement ?? document.body, { code: 'KeyH', altKey: true, ...init });
  press({});
  expect(pill).toHaveAttribute('aria-expanded', 'false');
  act(() => screen.getByRole('button', { name: 'Record' }).focus());
  press({ shiftKey: true });
  expect(pill).toHaveAttribute('aria-expanded', 'false');
  act(() => screen.getByRole('button', { name: 'Record' }).blur());
  press({ shiftKey: true });
  expect(pill).toHaveAttribute('aria-expanded', 'true');
  unmount();
  expect(useShortcutRegistry.getState().shortcuts.size).toBe(0);
});

it('leaves keys that ocman uses to ocman', async () => {
  snapshot = { local: { [recorder]: { pluginLabel: 'Meeting recorder', notices: [{ ...recording, shortcut: 'Alt+KeyJ' }] } } };
  const own = vi.fn();
  useShortcutRegistry.getState().register({ id: 'site.own', scope: 'site', keys: { code: 'KeyJ', alt: true }, description: 'Own', handler: own });
  renderWithQuery(<MemoryRouter><Shortcuts /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  fireEvent.keyDown(document.body, { code: 'KeyJ', altKey: true });
  expect(own).toHaveBeenCalledTimes(1);
  expect(pill).toHaveAttribute('aria-expanded', 'false');
  act(() => useShortcutRegistry.getState().unregister('site.own'));
});

const TriggerPopover = ({ trigger, onClose }: { trigger: string; onClose(): void }) =>
  <div><p>Opened by {trigger}</p><button type="button" onClick={onClose}>Close popover</button></div>;

const uisLoaded = async () => {
  await waitFor(() => expect(vi.mocked(fetch).mock.calls.some(([input]) => String(input).includes('/api/plugins/ui'))).toBe(true));
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 0)); });
};

it('opens a summary while the pointer rests on the pill or the popover', async () => {
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  fireEvent.mouseEnter(pill);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  const popover = await screen.findByRole('dialog');
  expect(popover).not.toHaveFocus();
  // Crossing to the popover keeps it open.
  fireEvent.mouseOut(pill, { relatedTarget: document.body });
  fireEvent.mouseOver(popover, { relatedTarget: document.body });
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 200)); });
  expect(popover).toBeInTheDocument();
  fireEvent.mouseOut(popover, { relatedTarget: document.body });
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
});

it('does not open when the pointer only passes over the pill', async () => {
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  fireEvent.mouseEnter(pill);
  fireEvent.mouseLeave(pill);
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 400)); });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});

it('opens a plugin popover on hover only if the plugin opted in', async () => {
  uis = [inAppUI()];
  mocks.popover.mockResolvedValue(TriggerPopover);
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  await uisLoaded();
  fireEvent.mouseEnter(pill);
  await waitFor(() => expect(mocks.onHover).toHaveBeenCalledWith('/bundle'));
  await act(async () => { await Promise.resolve(); });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  fireEvent.mouseLeave(pill);

  mocks.onHover.mockResolvedValue(true);
  fireEvent.mouseEnter(pill);
  expect(await screen.findByText('Opened by hover')).toBeInTheDocument();
  // A click keeps the hovered popover open after the pointer leaves; the next click closes it.
  fireEvent.click(pill);
  expect(screen.getByText('Opened by click')).toBeInTheDocument();
  fireEvent.mouseLeave(pill);
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 200)); });
  expect(screen.getByText('Opened by click')).toBeInTheDocument();
  fireEvent.click(pill);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});

it('tells a plugin popover that the shortcut opened it', async () => {
  uis = [inAppUI()];
  mocks.popover.mockResolvedValue(TriggerPopover);
  snapshot = { local: { [recorder]: { pluginLabel: 'Meeting recorder', notices: [{ ...recording, shortcut: 'Alt+KeyH' }] } } };
  renderWithQuery(<MemoryRouter><Shortcuts /></MemoryRouter>);
  await screen.findByRole('button', { name: /Recording meeting/ });
  fireEvent.keyDown(document.body, { code: 'KeyH', altKey: true });
  expect(await screen.findByText('Opened by shortcut')).toBeInTheDocument();
});

it('stays closed when a notice returns after it went away with its popover open', async () => {
  const shown = snapshot;
  const { client } = renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  fireEvent.click(await screen.findByRole('button', { name: /Recording meeting/ }));
  snapshot = {};
  await act(() => client.invalidateQueries());
  await waitFor(() => expect(screen.queryByRole('button', { name: /Recording meeting/ })).not.toBeInTheDocument());
  snapshot = shown;
  await act(() => client.invalidateQueries());
  expect(await screen.findByRole('button', { name: /Recording meeting/ })).toHaveAttribute('aria-expanded', 'false');
});

it('keeps the summary when the plugin UI arrives while the pill is hovered', async () => {
  mocks.popover.mockResolvedValue(TriggerPopover);
  const { client } = renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  await uisLoaded();
  fireEvent.mouseEnter(pill);
  expect(await screen.findByText('Audio is being captured.')).toBeInTheDocument();
  uis = [inAppUI()];
  await act(() => client.invalidateQueries());
  await act(async () => { await new Promise((resolve) => setTimeout(resolve, 100)); });
  expect(mocks.popover).not.toHaveBeenCalled();
  expect(screen.getByText('Audio is being captured.')).toBeInTheDocument();
  fireEvent.click(pill);
  expect(await screen.findByText('Opened by click')).toBeInTheDocument();
});

it('leaves Escape to the focused control while a popover is only hovered', async () => {
  const onKeyDown = vi.fn();
  renderWithQuery(<MemoryRouter><PluginHeaderPills /><textarea aria-label="Message" onKeyDown={onKeyDown} /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  const composer = screen.getByRole('textbox', { name: 'Message' });
  act(() => composer.focus());
  fireEvent.mouseEnter(pill);
  await screen.findByRole('dialog');
  // A timer opened it, so its key listener may attach only after it rendered.
  await act(async () => {});
  fireEvent.keyDown(composer, { key: 'Escape' });
  expect(onKeyDown).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  expect(composer).toHaveFocus();
  // A popover opened on purpose has the focus and keeps Escape to itself.
  fireEvent.click(pill);
  fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  expect(onKeyDown).toHaveBeenCalledTimes(1);
});

it('stays closed when a slow hover check finishes after the user closed the popover', async () => {
  uis = [inAppUI()];
  mocks.popover.mockResolvedValue(TriggerPopover);
  let allow!: (allowed: boolean) => void;
  mocks.onHover.mockReturnValue(new Promise((resolve) => { allow = resolve; }));
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  const pill = await screen.findByRole('button', { name: /Recording meeting/ });
  await uisLoaded();
  fireEvent.mouseEnter(pill);
  await waitFor(() => expect(mocks.onHover).toHaveBeenCalled());
  fireEvent.click(pill);
  expect(await screen.findByText('Opened by click')).toBeInTheDocument();
  fireEvent.click(pill);
  await act(async () => { allow(true); await Promise.resolve(); });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});
