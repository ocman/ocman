// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { postJSON } from '../../lib/api';
import { PlatformSwitch } from './PlatformSwitch';

vi.mock('../../lib/api', () => ({ postJSON: vi.fn() }));
vi.mock('../../lib/useCapabilities', () => ({ useCapabilities: () => ({
  platforms: ['codex', 'future', 'remote', 'disabled'].map(id => ({ id, displayName: id,
    remoteId: id === 'remote' ? 'peer' : undefined, available: id !== 'disabled', capabilities: { composer: true } })),
}) }));

it('keeps the original selection on failure and switches only after acknowledgement', async () => {
  const changed = vi.fn();
  vi.mocked(postJSON).mockRejectedValueOnce(new Error('Busy')).mockResolvedValueOnce({});
  render(<PlatformSwitch sessionId="ocm_example" platform="codex" onSwitch={changed} />);
  const picker = screen.getByRole('combobox', { name: 'Switch platform' });
  expect(screen.getAllByRole('option')).toHaveLength(2);
  fireEvent.change(picker, { target: { value: 'future' } });
  await screen.findByText('Busy');
  expect(changed).not.toHaveBeenCalled();
  expect(picker).toHaveValue('codex');
  fireEvent.change(picker, { target: { value: 'future' } });
  await waitFor(() => expect(changed).toHaveBeenCalledWith('future'));
  expect(postJSON).toHaveBeenCalledWith('/api/session/ocm_example/switch-platform?platform=codex', { platform: 'future' });
});
