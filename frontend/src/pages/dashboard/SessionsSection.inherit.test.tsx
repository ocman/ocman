// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { screen, fireEvent, waitFor, act } from '@testing-library/react';
import { renderWithQuery } from '../../test/renderWithQuery';

vi.hoisted(() => {
  const mem = new Map<string, string>();
  Object.defineProperty(globalThis, 'localStorage', {
    configurable: true,
    value: {
      getItem: (key: string) => mem.get(key) ?? null,
      setItem: (key: string, value: string) => void mem.set(key, value),
      removeItem: (key: string) => void mem.delete(key),
    },
  });
});

import { SessionsSection as HistorySection, ConversationSection } from './SettingsSections';
import { WorktreePermissionSettings, ModelFallbackSettings } from './SessionAgentSettings';

function SessionsSection() {
  return <><HistorySection /><ConversationSection /><WorktreePermissionSettings /><ModelFallbackSettings /></>;
}
import { useUiStore } from '../../lib/uiStore';

// Mock the server-backed settings so these rows load and save known values.
vi.mock('../../lib/useCapabilities', async (original) => ({ ...(await original<object>()), useMachinePlatforms: () => [] }));
vi.mock('../../lib/api', () => ({
  fetchJSON: vi.fn().mockResolvedValue({ defaultAgent: 'build' }),
  postJSON: vi.fn(),
  api: {
    getWorktreeInheritPermissions: vi.fn(),
    setWorktreeInheritPermissions: vi.fn(),
    getAutoArchiveSettings: vi.fn(),
    setAutoArchiveSettings: vi.fn(),
    getModelFallthroughSettings: vi.fn(),
    setModelFallthroughSettings: vi.fn(),
    getArchiveResurface: vi.fn().mockResolvedValue({ mode: 'halt' }),
    getDefaultPlatform: vi.fn().mockResolvedValue({ platform: 'opencode' }),
    setArchiveResurface: vi.fn(),
  },
}));
import { api } from '../../lib/api';
const m = api as unknown as Record<string, ReturnType<typeof vi.fn>>;

afterEach(() => {
  vi.clearAllMocks();
  useUiStore.getState().setShowMessageMetadata(false);
});

function mockDefaults() {
  m.getArchiveResurface.mockResolvedValue({ mode: 'halt' });
  m.getWorktreeInheritPermissions.mockResolvedValue({ enabled: true });
  m.getAutoArchiveSettings.mockResolvedValue({ enabled: true, ttlDays: 7 });
  m.getModelFallthroughSettings.mockResolvedValue({ patienceMinutes: 5, fallbackMinutes: 15 });
}

describe('Archived session resurfacing', () => {

  it('loads the default and saves any activity', async () => {
    mockDefaults();
    m.setArchiveResurface.mockResolvedValue({ mode: 'activity' });
    renderWithQuery(<SessionsSection />);
    const select = screen.getByRole('combobox', { name: 'Show archived sessions again' });
    await waitFor(() => expect(select).toBeEnabled());
    expect(select).toHaveTextContent('Session halts (default)');
    fireEvent.click(select);
    fireEvent.click(screen.getByRole('option', { name: 'Any activity' }));
    await waitFor(() => expect(m.setArchiveResurface).toHaveBeenCalledWith('activity'));
    await waitFor(() => expect(select).toHaveTextContent('Any activity'));
  });
});

describe('SessionsSection worktree inherit toggle (#101)', () => {

  it('persists the toggle when switched off', async () => {
    mockDefaults();
    m.getWorktreeInheritPermissions.mockResolvedValue({ enabled: true });
    m.setWorktreeInheritPermissions.mockResolvedValue({ enabled: false });
    renderWithQuery(<SessionsSection />);
    const toggle = await screen.findByTestId('worktree-inherit-toggle');
    await waitFor(() => expect((toggle as HTMLInputElement).checked).toBe(true));

    await act(async () => {
      fireEvent.click(toggle);
    });
    await waitFor(() => expect(m.setWorktreeInheritPermissions).toHaveBeenCalledWith(false));
  });

  it('reverts the toggle when the save fails', async () => {
    mockDefaults();
    m.getWorktreeInheritPermissions.mockResolvedValue({ enabled: true });
    m.setWorktreeInheritPermissions.mockRejectedValue(new Error('boom'));
    renderWithQuery(<SessionsSection />);
    const toggle = await screen.findByTestId('worktree-inherit-toggle');
    await waitFor(() => expect((toggle as HTMLInputElement).checked).toBe(true));

    await act(async () => {
      fireEvent.click(toggle);
    });
    await waitFor(() => expect((toggle as HTMLInputElement).checked).toBe(true));
  });
});

describe('SessionsSection auto-archive settings', () => {

  it('can disable auto-archive and hides the TTL', async () => {
    mockDefaults();
    m.setAutoArchiveSettings.mockResolvedValue({ enabled: false, ttlDays: 7 });
    renderWithQuery(<SessionsSection />);

    const toggle = await screen.findByRole('checkbox', { name: 'Automatically archive inactive sessions and projects' });
    // A click on the still-disabled toggle (settings not loaded yet) is ignored.
    await waitFor(() => expect(toggle).toBeEnabled());
    fireEvent.click(toggle);

    await waitFor(() => expect(m.setAutoArchiveSettings).toHaveBeenCalledWith({ enabled: false, ttlDays: 7 }));
    expect(screen.queryByRole('spinbutton', { name: 'Archive inactive sessions and projects after days' })).not.toBeInTheDocument();
  });

  it('prevents overlapping saves', async () => {
    mockDefaults();
    let resolveSave!: (value: { enabled: boolean; ttlDays: number }) => void;
    m.setAutoArchiveSettings.mockReturnValue(new Promise((resolve) => { resolveSave = resolve; }));
    renderWithQuery(<SessionsSection />);

    const input = await screen.findByRole('spinbutton', { name: 'Archive inactive sessions and projects after days' });
    fireEvent.change(input, { target: { value: '14' } });
    const toggle = screen.getByRole('checkbox', { name: 'Automatically archive inactive sessions and projects' });
    await waitFor(() => expect(toggle).toBeDisabled());

    expect(m.setAutoArchiveSettings).toHaveBeenCalledTimes(1);
    await act(async () => resolveSave({ enabled: true, ttlDays: 14 }));
  });
});

describe('SessionsSection model fallthrough thresholds', () => {
  it('loads and saves both thresholds', async () => {
    mockDefaults();
    m.setModelFallthroughSettings.mockResolvedValue({ patienceMinutes: 2, fallbackMinutes: 15 });
    renderWithQuery(<SessionsSection />);

    const patience = await screen.findByRole('spinbutton', { name: 'Model fallthrough patience in minutes' });
    expect(patience).toHaveValue(5);
    expect(screen.getByRole('spinbutton', { name: 'Model fallthrough cooldown in minutes' })).toHaveValue(15);

    fireEvent.change(patience, { target: { value: '2' } });
    await waitFor(() => expect(m.setModelFallthroughSettings).toHaveBeenCalledWith({ patienceMinutes: 2, fallbackMinutes: 15 }));
  });

  it('reverts when the save fails', async () => {
    mockDefaults();
    m.setModelFallthroughSettings.mockRejectedValue(new Error('boom'));
    renderWithQuery(<SessionsSection />);

    const cooldown = await screen.findByRole('spinbutton', { name: 'Model fallthrough cooldown in minutes' });
    fireEvent.change(cooldown, { target: { value: '30' } });
    await waitFor(() => expect(m.setModelFallthroughSettings).toHaveBeenCalled());
    await waitFor(() => expect(cooldown).toHaveValue(15));
  });
});
