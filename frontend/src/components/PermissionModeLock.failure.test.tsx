// @vitest-environment jsdom
import { fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { DraftPermissionMode } from './PermissionModeLock';

vi.mock('../lib/remoteLog', () => ({ remoteLog: { error: vi.fn() } }));
vi.mock('./PermissionModePicker', () => ({
  default: () => { throw new Error('Failed to fetch dynamically imported module: /assets/PermissionModePicker.js'); },
}));

afterEach(() => vi.restoreAllMocks());

it('reports a picker that cannot load in a dialog instead of inside the composer toolbar', async () => {
  vi.spyOn(console, 'error').mockImplementation(() => {});
  const abort = vi.fn();
  const onEscape = (event: KeyboardEvent) => { if (!event.defaultPrevented) abort(); };
  window.addEventListener('keydown', onEscape);
  try {
    render(<div data-testid="toolbar"><DraftPermissionMode value="default" onChange={vi.fn()} /></div>);
    fireEvent.click(screen.getByRole('button', { name: 'Permission mode: Default' }));
    const dialog = await screen.findByRole('dialog', { name: 'Permission mode' });
    expect(within(dialog).getByRole('alert', { name: "Couldn't load this view" })).toBeVisible();
    expect(within(dialog).getByRole('button', { name: 'Refresh page' })).toBeVisible();
    expect(within(screen.getByTestId('toolbar')).queryByRole('alert')).not.toBeInTheDocument();
    fireEvent.keyDown(dialog, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(abort).not.toHaveBeenCalled();
  } finally {
    window.removeEventListener('keydown', onEscape);
  }
});
