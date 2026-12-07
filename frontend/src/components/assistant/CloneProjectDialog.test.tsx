// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { postJSON } from '../../lib/api';
import { CloneProjectDialog } from './CloneProjectDialog';

vi.mock('../../lib/api', () => ({ postJSON: vi.fn() }));
const machine = { remoteId: 'box', remoteName: 'Build box', platform: 'r-box:opencode', dir: '' };
beforeEach(() => { vi.mocked(postJSON).mockReset(); });

it('locks confirmation and closing while validating and keeps selection failures retryable', async () => {
  let finish!: (value: unknown) => void;
  vi.mocked(postJSON).mockImplementation(() => new Promise((resolve) => { finish = resolve; }));
  const onSelect = vi.fn().mockRejectedValue(new Error('Draft storage is full'));
  const onClose = vi.fn();
  render(<CloneProjectDialog machine={machine} onSelect={onSelect} onClose={onClose} />);
  fireEvent.change(screen.getByLabelText('Repository URL'), { target: { value: 'https://example.com/repo' } });
  fireEvent.click(screen.getByRole('button', { name: 'Use machine and clone on submit' }));
  expect(screen.getByRole('button', { name: 'Checking destination…' })).toBeDisabled();
  expect(screen.getByRole('button', { name: /^Cancel$/ })).toBeDisabled();
  fireEvent.keyDown(window, { key: 'Escape' });
  expect(onClose).not.toHaveBeenCalled();
  await act(async () => finish({ url: 'https://example.com/repo', directory: '/repo' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('Draft storage is full');
  expect(screen.getByRole('button', { name: 'Use machine and clone on submit' })).not.toBeDisabled();
});

