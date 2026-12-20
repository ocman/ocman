// @vitest-environment jsdom

import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useState } from 'react';
import { expect, it } from 'vitest';
import { useSidebarHintFocus } from './useSidebarHintFocus';

function View({ loaded = false, showHint = true }: { loaded?: boolean; showHint?: boolean }) {
  const [open, setOpen] = useState(false);
  const { openFromHint, focusSidebar } = useSidebarHintFocus(open, () => setOpen(true));
  return (
    <>
      {showHint && <button type="button" onClick={openFromHint}>Open sidebar</button>}
      {open && loaded && <button type="button" ref={focusSidebar}>Filter sessions</button>}
      {open && <button type="button" onClick={() => setOpen(false)}>Close sidebar</button>}
    </>
  );
}

it('focuses a lazily mounted control and returns focus to the hint when closed', async () => {
  const { rerender } = render(<View />);
  const opener = screen.getByRole('button', { name: 'Open sidebar' });
  fireEvent.click(opener);
  rerender(<View loaded />);
  expect(screen.getByRole('button', { name: 'Filter sessions' })).toHaveFocus();
  fireEvent.click(screen.getByRole('button', { name: 'Close sidebar' }));
  await waitFor(() => expect(opener).toHaveFocus());
});

it('does not restore focus to a hint removed during navigation', async () => {
  const { rerender } = render(<View loaded />);
  const opener = screen.getByRole('button', { name: 'Open sidebar' });
  fireEvent.click(opener);
  rerender(<View loaded showHint={false} />);
  fireEvent.click(screen.getByRole('button', { name: 'Close sidebar' }));
  await new Promise<void>(resolve => requestAnimationFrame(() => resolve()));
  expect(document.body).toHaveFocus();
});
