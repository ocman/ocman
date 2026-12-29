// @vitest-environment jsdom
import { fireEvent, render, screen, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { PhoneSettings, type PhoneSettingsProps } from './PhoneSettings';
import { DraftPermissionMode } from '../PermissionModeLock';
import { SessionAutoApproveToggle } from '../../pages/session-detail/SessionAutoApproveToggle';

function setup(props: Partial<PhoneSettingsProps> = {}) {
  const actions = { openAgentPicker: vi.fn(), openModelPicker: vi.fn(), openReasoningPicker: vi.fn(), launch: vi.fn() };
  render(<div onClick={actions.launch}><PhoneSettings disabled={false} agentSelection effectiveAgent="build" hasModels modelUnavailable={false}
    modelLabel="Opus" effectiveModel="anthropic/opus" hasReasoning selectedReasoning="high" {...actions} {...props} /></div>);
  const summary = screen.getByRole('button', { name: /^Session settings/ });
  fireEvent.click(summary);
  return { ...actions, summary, sheet: screen.getByRole('dialog', { name: 'Session settings' }) };
}

it.each([
  ['Model: Opus', 'openModelPicker'], ['Reasoning: high', 'openReasoningPicker'], ['Agent: build', 'openAgentPicker'],
] as const)('%s closes the sheet and opens its picker', (name, action) => {
  const view = setup();
  expect(view.summary).toHaveAccessibleName('Session settings: Opus, high');
  fireEvent.click(within(view.sheet).getByRole('button', { name }));
  expect(view[action]).toHaveBeenCalledOnce();
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  // A click anywhere in a disconnected composer launches the session.
  expect(view.launch).not.toHaveBeenCalled();
});

it('names the owning machine and an unavailable model, and blocks changes while disabled', () => {
  const { summary, sheet } = setup({ disabled: true, modelUnavailable: true, machineName: 'Build box (offline)', hasReasoning: false, agentSelection: false });
  expect(summary).toHaveAccessibleName('Session settings: Opus (provider not connected)');
  expect(within(sheet).getByText('Build box (offline)')).toBeVisible();
  expect(within(sheet).getByText('Its provider is not connected on this machine')).toBeVisible();
  expect(within(sheet).getByRole('button', { name: 'Model: Opus' })).toBeDisabled();
  expect(within(sheet).queryByText('Agent')).not.toBeInTheDocument();
});

it.each([[true, 'Session settings: build'], [false, 'Session settings']])('has a name without a model (agents: %s)', (agentSelection, name) => {
  expect(setup({ hasModels: false, agentSelection }).summary).toHaveAccessibleName(name);
});

it('only flags a permission mode that is not the default', () => {
  const { sheet } = setup({ permissionControl: <DraftPermissionMode value="plan" onChange={vi.fn()} /> });
  expect(within(sheet).getByRole('button', { name: 'Permission mode: Plan only' })).toBeVisible();
  expect(screen.getByTestId('permission-mode-lock')).toBeInTheDocument();
});

it('keeps the default permission mode out of the toolbar', () => {
  const { sheet } = setup({ permissionControl: <DraftPermissionMode value="default" onChange={vi.fn()} /> });
  expect(within(sheet).getByRole('button', { name: 'Permission mode: Default' })).toBeVisible();
  expect(screen.queryByTestId('permission-mode-lock')).not.toBeInTheDocument();
});

it('explains auto-approve and reports its problems in the sheet', () => {
  const setEnabled = vi.fn().mockResolvedValue(undefined);
  const { sheet } = setup({ permissionControl: <SessionAutoApproveToggle autoApprove={{
    enabled: false, readable: true, ready: true, loadError: false, retry: vi.fn(), toggleError: 'Could not save', setEnabled }} /> });
  expect(within(sheet).getByRole('alert')).toHaveTextContent('Could not save');
  fireEvent.click(within(sheet).getByRole('checkbox', { name: 'Auto-approve' }));
  expect(setEnabled).toHaveBeenCalledWith(true);
});
