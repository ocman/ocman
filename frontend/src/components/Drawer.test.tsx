// @vitest-environment jsdom
import { expect, it, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { Drawer } from './Drawer';

it('blocks close controls and backdrop dismissal while busy', () => {
  const onClose = vi.fn();
  render(<Drawer title="Edit remote" canClose={false} onClose={onClose}>Saving</Drawer>);
  const dialog = screen.getByRole('dialog');
  expect(screen.getByRole('button', { name: 'Close Edit remote' })).toBeDisabled();
  fireEvent.keyDown(window, { key: 'Escape' });
  fireEvent.click(dialog.parentElement!);
  expect(onClose).not.toHaveBeenCalled();
});

