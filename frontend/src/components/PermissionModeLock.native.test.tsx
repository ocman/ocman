// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { PermissionModeLock } from './PermissionModeLock';

const mocks = vi.hoisted(() => ({
  get: vi.fn(), setRules: vi.fn(), setNative: vi.fn(), changed: undefined as undefined | ((id: string) => void),
}));
vi.mock('../lib/api', () => ({ api: {
  getPermissionRules: mocks.get, setPermissionRules: mocks.setRules, setNativePermissionMode: mocks.setNative,
} }));
vi.mock('../lib/useGlobalEvents', () => ({ onSessionChanged: (cb: (id: string) => void) => { mocks.changed = cb; return () => {}; } }));

beforeEach(() => {
  vi.clearAllMocks();
  mocks.changed = undefined;
  Element.prototype.scrollIntoView = vi.fn();
});

async function nativeAutoIndicator() {
  return (await screen.findByRole('option', { name: /Native Auto/i })).querySelector('[data-active]');
}

it('changes the native engine without replacing ocman restrictions', async () => {
  const rules = [{ permission: 'edit', pattern: '*', action: 'deny' }];
  mocks.get.mockResolvedValueOnce({ rules, nativeMode: { mode: 'default' } }).mockResolvedValue({ rules, nativeMode: { mode: 'auto' } });
  mocks.setNative.mockResolvedValue(undefined);
  render(<PermissionModeLock sessionId="s" />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Custom'));
  expect(await screen.findByText('Ocman modes')).toBeInTheDocument();
  expect(screen.getByText('Platform modes')).toBeInTheDocument();
  expect(await nativeAutoIndicator()).toHaveAttribute('data-active', 'false');
  await userEvent.click(screen.getByRole('option', { name: /Native Auto/i }));
  await waitFor(() => expect(mocks.setNative).toHaveBeenCalledWith('s', 'auto'));
  expect(await screen.findByLabelText('Permission mode: Custom + native Auto')).toBeInTheDocument();
  await userEvent.click(screen.getByLabelText('Permission mode: Custom + native Auto'));
  expect(await nativeAutoIndicator()).toHaveAttribute('data-active', 'true');
  expect(mocks.setRules).not.toHaveBeenCalled();
});

it('can disable native Auto independently of ocman rules', async () => {
  mocks.get.mockResolvedValueOnce({ rules: [], nativeMode: { mode: 'auto' } }).mockResolvedValue({ rules: [], nativeMode: { mode: 'default' } });
  mocks.setNative.mockResolvedValue(undefined);
  render(<PermissionModeLock sessionId="s" />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default + native Auto'));
  expect(await nativeAutoIndicator()).toHaveAttribute('data-active', 'true');
  expect(screen.getByRole('option', { name: /^Default/ }).querySelector('[data-active]')).toHaveAttribute('data-active', 'true');
  await userEvent.click(screen.getByRole('option', { name: /Native Auto/i }));
  expect(await screen.findByLabelText('Permission mode: Default')).toBeInTheDocument();
  expect(mocks.setNative).toHaveBeenCalledWith('s', 'default');
  expect(mocks.setRules).not.toHaveBeenCalled();
  await userEvent.click(screen.getByLabelText('Permission mode: Default'));
  expect(await nativeAutoIndicator()).toHaveAttribute('data-active', 'false');
});

it('keeps the effective mode when the CLI rejects an unsupported model', async () => {
  mocks.get.mockResolvedValue({ rules: [], nativeMode: { mode: 'default' } });
  mocks.setNative.mockRejectedValue(new Error('auto mode unavailable for this model'));
  render(<PermissionModeLock sessionId="s" />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default'));
  await userEvent.click(await screen.findByRole('option', { name: /Native Auto/i }));
  expect(await screen.findByText('auto mode unavailable for this model')).toBeInTheDocument();
  expect(screen.getByLabelText('Permission mode: Default')).toBeInTheDocument();
  await userEvent.click(screen.getByLabelText('Permission mode: Default'));
  expect(await nativeAutoIndicator()).toHaveAttribute('data-active', 'false');
});

it('refreshes the effective mode after a session change broadcast', async () => {
  mocks.get.mockResolvedValueOnce({ rules: [], nativeMode: { mode: 'auto' } }).mockResolvedValue({ rules: [], nativeMode: { mode: 'default' } });
  render(<PermissionModeLock sessionId="s" />);
  await screen.findByLabelText('Permission mode: Default + native Auto');
  mocks.changed?.('other');
  expect(mocks.get).toHaveBeenCalledTimes(1);
  mocks.changed?.('s');
  expect(await screen.findByLabelText('Permission mode: Default')).toBeInTheDocument();
});

it('reads the rules once for a burst of session changes', async () => {
  mocks.get.mockResolvedValueOnce({ rules: [], nativeMode: { mode: 'auto' } }).mockResolvedValue({ rules: [], nativeMode: { mode: 'default' } });
  const { unmount } = render(<PermissionModeLock sessionId="s" />);
  await screen.findByLabelText('Permission mode: Default + native Auto');
  vi.useFakeTimers();
  try {
    for (let i = 0; i < 3; i++) mocks.changed?.('s');
    await act(async () => { await vi.advanceTimersByTimeAsync(500); });
    expect(mocks.get).toHaveBeenCalledTimes(2);
    expect(screen.getByLabelText('Permission mode: Default')).toBeInTheDocument();

    mocks.changed?.('s');
    unmount();
    await vi.advanceTimersByTimeAsync(500);
    expect(mocks.get).toHaveBeenCalledTimes(2);
  } finally {
    vi.useRealTimers();
  }
});

it('marks saved Auto as pending until a child accepts it', async () => {
  mocks.get.mockResolvedValue({ rules: [], nativeMode: { mode: 'auto', pending: true } });
  render(<PermissionModeLock sessionId="s" />);
  expect(await screen.findByLabelText('Permission mode: Default + native Auto (next turn)')).toBeInTheDocument();
  await userEvent.click(screen.getByLabelText('Permission mode: Default + native Auto (next turn)'));
  expect(await nativeAutoIndicator()).toHaveAttribute('data-active', 'true');
  expect(screen.getByText(/Applies on the next turn/)).toBeInTheDocument();
});
