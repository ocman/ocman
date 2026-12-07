// @vitest-environment jsdom
import { afterEach, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { ConversationSection } from './SettingsSections';
import { useUiStore } from '../../lib/uiStore';
import { searchSettings } from '../../lib/settingsCatalog';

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

