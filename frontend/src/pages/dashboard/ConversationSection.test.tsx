// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ConversationSection } from './SettingsSections';
import { useUiStore } from '../../lib/uiStore';
import { api } from '../../lib/api';
import { clearSettingsCache } from '../../lib/projectSettingsCache';
import { searchSettings } from '../../lib/settingsCatalog';

beforeEach(() => { vi.spyOn(api, 'getPromptSuggestions').mockResolvedValue({ enabled: false }); });
afterEach(() => vi.restoreAllMocks());
afterEach(() => useUiStore.setState({ compactToolCalls: false, collapseAgentActivity: false, showLinkPreviewCards: false }));

it('defaults off and persists the compact tool-call preference across hydration', async () => {
  expect(useUiStore.getState().compactToolCalls).toBe(false);
  render(<ConversationSection />);
  const toggle = screen.getByRole('checkbox', { name: 'Compact tool calls' });
  expect(toggle).not.toBeChecked();
  await userEvent.click(toggle);
  expect(useUiStore.getState().compactToolCalls).toBe(true);
  expect(JSON.parse(localStorage.getItem('ocman:ui')!).state.compactToolCalls).toBe(true);
  await useUiStore.persist.rehydrate();
  expect(useUiStore.getState().compactToolCalls).toBe(true);
  await userEvent.click(toggle);
  expect(useUiStore.getState().compactToolCalls).toBe(false);
});

it('saves the opt-in agent activity display preference', async () => {
  render(<ConversationSection />);
  const toggle = screen.getByRole('checkbox', { name: 'Collapse agent activity' });
  expect(toggle).not.toBeChecked();
  await userEvent.click(toggle);
  await useUiStore.persist.rehydrate();
  expect(toggle).toBeChecked();
  expect(searchSettings('agent activity', { sessions: 'Sessions' })).toContainEqual(
    expect.objectContaining({ id: 'collapse-agent-activity' }),
  );
});


it('loads and saves suggested prompts for this machine, and offers a retry', async () => {
  vi.mocked(api.getPromptSuggestions).mockRejectedValueOnce(new Error('offline'));
  const set = vi.spyOn(api, 'setPromptSuggestions').mockImplementation(async (enabled) => {
    vi.mocked(api.getPromptSuggestions).mockResolvedValue({ enabled });
    return { enabled };
  });
  render(<ConversationSection />);
  const toggle = screen.getByRole('checkbox', { name: 'Suggested prompts' });
  expect(toggle).toBeDisabled();
  await userEvent.click(await screen.findByRole('button', { name: /retry/i }));
  await waitFor(() => expect(toggle).toBeEnabled());
  expect(toggle).not.toBeChecked();
  await userEvent.click(toggle);
  expect(set).toHaveBeenCalledWith(true);
  await waitFor(() => expect(toggle).toBeChecked());
});

it('follows a change made by another client, ignoring a read from before a local save', async () => {
  render(<ConversationSection />);
  const toggle = screen.getByRole('checkbox', { name: 'Suggested prompts' });
  await waitFor(() => expect(toggle).toBeEnabled());
  vi.mocked(api.getPromptSuggestions).mockResolvedValue({ enabled: true });
  act(() => clearSettingsCache());
  await waitFor(() => expect(toggle).toBeChecked());

  let answerOldRead!: (setting: { enabled: boolean }) => void;
  vi.mocked(api.getPromptSuggestions).mockReturnValueOnce(new Promise((resolve) => { answerOldRead = resolve; }));
  act(() => clearSettingsCache());
  const set = vi.spyOn(api, 'setPromptSuggestions').mockResolvedValue({ enabled: false });
  vi.mocked(api.getPromptSuggestions).mockResolvedValue({ enabled: false });
  await userEvent.click(toggle);
  expect(set).toHaveBeenCalledWith(false);
  await act(async () => answerOldRead({ enabled: true }));
  await waitFor(() => expect(toggle).toBeEnabled());
  expect(toggle).not.toBeChecked();
});

it('keeps the saved value when the refresh after a save fails', async () => {
  render(<ConversationSection />);
  const toggle = screen.getByRole('checkbox', { name: 'Suggested prompts' });
  await waitFor(() => expect(toggle).toBeEnabled());
  vi.spyOn(api, 'setPromptSuggestions').mockResolvedValue({ enabled: true });
  vi.mocked(api.getPromptSuggestions).mockRejectedValue(new Error('offline'));
  await userEvent.click(toggle);
  expect(await screen.findByRole('button', { name: /retry/i })).toBeVisible();
  expect(toggle).toBeChecked();
  expect(toggle).toBeEnabled();
});
