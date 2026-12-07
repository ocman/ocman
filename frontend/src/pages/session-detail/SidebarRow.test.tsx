// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { SidebarRow } from './SidebarRow';

it('opens on Enter and Space, and leaves child controls and other keys alone', () => {
  const open = vi.fn();
  render(<SidebarRow active={false} onClick={open}>Title<button>Action</button></SidebarRow>);
  const row = screen.getByRole('button', { name: 'Title Action' });
  fireEvent.keyDown(row, { key: 'Enter' });
  fireEvent.keyDown(row, { key: ' ' });
  fireEvent.keyDown(row, { key: 'Escape' });
  fireEvent.keyDown(screen.getByRole('button', { name: 'Action' }), { key: 'Enter' });
  expect(open).toHaveBeenCalledTimes(2);
});

