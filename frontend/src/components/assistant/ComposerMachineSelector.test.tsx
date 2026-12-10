// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { api, postJSON } from '../../lib/api';
import { ComposerMachineSelector } from './ComposerMachineSelector';
import { useShortcut, useShortcutDispatcher } from '../../lib/shortcutRegistry';

function Shortcuts({ onHistory = vi.fn() }: { onHistory?: () => void }) {
  useShortcutDispatcher();
  useShortcut({ id: 'session.prev-user-message', scope: 'session', description: 'Previous message', handler: onHistory });
  return <textarea aria-label="Draft prompt" />;
}

vi.mock('../../lib/api', () => ({ api: { resolveTargets: vi.fn() }, postJSON: vi.fn() }));
vi.mock('../../lib/useCapabilities', () => ({ useMultiHost: () => false }));
const local = { remoteId: 'local', remoteName: 'This machine', platform: 'opencode', dir: '/local/repo' };
const remote = { remoteId: 'box', remoteName: 'Build box', platform: 'r-box:opencode', dir: '/remote/checkout' };
const unmatched = { remoteId: 'other', remoteName: 'Other box', platform: 'r-other:opencode', dir: '' };
function pick(combobox: HTMLElement, name: string | RegExp) {
  fireEvent.click(combobox);
  fireEvent.click(screen.getByRole('option', { name }));
}
beforeEach(() => {
  vi.mocked(api.resolveTargets).mockReset();
  vi.mocked(postJSON).mockReset();
  vi.mocked(api.resolveTargets).mockResolvedValue({ candidates: [local, remote], remotes: [remote, unmatched] });
});

it('does not open the host picker while controls are locked', async () => {
  const { rerender } = render(<><Shortcuts /><ComposerMachineSelector directory="/local/repo" disabled onSelect={vi.fn()} /></>);
  await screen.findByRole('combobox');
  fireEvent.keyDown(window, { code: 'KeyH', altKey: true });
  expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
  rerender(<><Shortcuts /><ComposerMachineSelector directory="/local/repo" onSelect={vi.fn()} /></>);
  fireEvent.keyDown(window, { code: 'KeyH', altKey: true });
  expect(screen.getByRole('listbox')).toBeInTheDocument();
});

it('does not open a clone dialog or plan a clone for an unmatched machine', async () => {
  const onSelect = vi.fn();
  vi.mocked(api.resolveTargets).mockResolvedValue({ candidates: [local], remotes: [unmatched], cloneUrl: 'https://example.com/repo.git' });
  vi.mocked(postJSON).mockRejectedValue(new Error('clone destination already exists'));
  render(<ComposerMachineSelector directory="/local/repo" onSelect={onSelect} />);
  const select = await screen.findByRole('combobox');
  pick(select, /Other box/);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  expect(screen.getByRole('option', { name: /Other box/ })).toBeDisabled();
  expect(postJSON).not.toHaveBeenCalled();
  expect(onSelect).not.toHaveBeenCalled();
});

it('uses the existing checkout directly when a machine matches', async () => {
  const onSelect = vi.fn().mockResolvedValue(undefined);
  render(<ComposerMachineSelector directory="/local/repo" onSelect={onSelect} />);
  const select = await screen.findByRole('combobox');
  pick(select, 'This machine');
  expect(onSelect).not.toHaveBeenCalled();
  pick(select, 'Build box');
  expect(onSelect).toHaveBeenCalledWith(remote);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  expect(postJSON).not.toHaveBeenCalled();
});

it('reports resolution and launch failures, and can retry on focus', async () => {
  vi.mocked(api.resolveTargets).mockRejectedValueOnce(new Error('offline'));
  const onSelect = vi.fn().mockRejectedValue(new Error('launch failed'));
  render(<ComposerMachineSelector directory="/local/repo" onSelect={onSelect} />);
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not load machines');
  expect(screen.getByRole('combobox')).toBeDisabled();
  fireEvent.focus(window);
  await waitFor(() => expect(screen.getByRole('combobox')).not.toBeDisabled());
  pick(screen.getByRole('combobox'), 'Build box');
  expect(await screen.findByText('Could not start a session on that machine')).toBeInTheDocument();
});

it('keeps a disconnected current owner visible and respects the busy lock', async () => {
  render(<ComposerMachineSelector directory="/remote/repo" remoteId="gone" disabled onSelect={vi.fn()} />);
  const select = await screen.findByRole('combobox');
  expect(select).toHaveTextContent('Current machine');
  expect(select).toBeDisabled();
});
