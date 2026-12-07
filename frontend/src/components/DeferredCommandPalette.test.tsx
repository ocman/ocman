// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { useUiStore } from '../lib/uiStore';
import { DeferredCommandPalette } from './DeferredCommandPalette';

vi.mock('./CommandPalette', () => { throw new Error('Failed to fetch dynamically imported module'); });
vi.mock('../lib/remoteLog', () => ({ remoteLog: { error: vi.fn() } }));

it('dismisses the rejected palette without discarding the active workspace', async () => {
  const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {});
  try {
    render(<><textarea aria-label="Draft" defaultValue="Unsent draft" /><DeferredCommandPalette /></>);
    const composer = screen.getByRole('textbox', { name: 'Draft' });
    composer.focus();
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    act(() => useUiStore.getState().openCommandPalette());
    expect(await screen.findByRole('dialog', { name: 'Command palette unavailable' })).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: 'Close command palette' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(composer).toHaveFocus();
    expect(composer).toHaveValue('Unsent draft');
  } finally {
    consoleError.mockRestore();
  }
});
