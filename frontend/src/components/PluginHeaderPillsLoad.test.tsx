// @vitest-environment jsdom
import { fireEvent, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, expect, it, vi } from 'vitest';
import type { PluginUI } from '../lib/pluginUI';
import { renderWithQuery } from '../test/renderWithQuery';
import { PluginHeaderPills } from './PluginHeaderPills';

// Simulates a plugin host chunk that cannot be fetched or evaluated.
vi.mock('./PluginUIHost', () => { throw new Error('Failed to fetch dynamically imported module'); });
vi.mock('../lib/pluginUIModule', () => ({ importPluginModule: vi.fn(), importPluginPopover: vi.fn() }));
vi.mock('../lib/settingsQueries', () => ({ useHostCapabilities: () => ({ data: [{ remoteId: 'local', pluginManagement: true }] }) }));

const recorder = 'be.nousefreak.recorder';
const json = (value: unknown) => new Response(JSON.stringify(value), { status: 200, headers: { 'Content-Type': 'application/json' } });

beforeEach(() => {
  const notice = { id: 'recording', tone: 'warning', title: 'Recording meeting', body: 'Audio is being captured.', placement: 'header', actions: [] };
  const uis: PluginUI[] = [{ ownerId: 'local', pluginId: recorder, pluginLabel: 'Meeting recorder', compatible: true,
    index: { url: '/bundle', sha256: 'digest' }, sdk: '^1.5.0', hostSdk: '1.5.0', actions: [] }];
  vi.stubGlobal('fetch', vi.fn<typeof fetch>(async (input) => {
    const url = new URL(String(input), 'http://localhost');
    if (url.pathname === '/api/plugins/ui') return json(uis);
    if (url.pathname === '/api/plugins/notices') return json({ [recorder]: { pluginLabel: 'Meeting recorder', notices: [notice] } });
    throw new Error(`unexpected ${url}`);
  }));
});

it('keeps the stock summary when the plugin host chunk fails to load', async () => {
  const errors = vi.spyOn(console, 'error').mockImplementation(() => undefined);
  renderWithQuery(<MemoryRouter><PluginHeaderPills /></MemoryRouter>);
  fireEvent.click(await screen.findByRole('button', { name: /Recording meeting/ }));
  const popover = await screen.findByRole('dialog', { name: 'Recording meeting details' });
  expect(await within(popover).findByText('Audio is being captured.')).toBeInTheDocument();
  errors.mockRestore();
  vi.unstubAllGlobals();
});
