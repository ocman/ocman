// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { DraftPermissionMode } from './PermissionModeLock';

vi.mock('./PermissionModePicker', () => new Promise(() => {}));

it('dismisses the loading picker before Escape can abort a running composer', () => {
  const abort = vi.fn();
  const onEscape = (event: KeyboardEvent) => { if (!event.defaultPrevented && event.key === 'Escape') abort(); };
  window.addEventListener('keydown', onEscape);
  try {
    render(<DraftPermissionMode value="default" onChange={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: 'Permission mode: Default' }));
    expect(screen.getByRole('status')).toHaveTextContent('Loading permission modes');
    fireEvent.keyDown(screen.getByRole('button', { name: 'Permission mode: Default' }), { key: 'Escape' });
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    expect(abort).not.toHaveBeenCalled();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(abort).toHaveBeenCalledOnce();
  } finally {
    window.removeEventListener('keydown', onEscape);
  }
});
